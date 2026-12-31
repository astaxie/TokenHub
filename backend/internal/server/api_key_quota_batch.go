package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"

	"gorm.io/gorm"
)

const quotaBatchResource = "api_key_quota_reset"

type KeyQuotaSnapshot struct {
	Limits        QuotaLimits `json:"limits"`
	RateLimitRPM  *int64      `json:"rate_limit_rpm,omitempty"`
	TokenLimitTPM *int64      `json:"token_limit_tpm,omitempty"`
}

type keyQuotaBatch struct {
	Keys map[string]KeyQuotaSnapshot `json:"keys"`
}

func (s *Server) handleKeyQuotaBatch(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r, "api_key", http.MethodPatch)
	if !ok {
		return
	}
	if !isPlatformAdminRole(user.Role) {
		writeError(w, r, quotaBatchForbidden())
		return
	}
	var batch keyQuotaBatch
	if err := s.decodeJSON(w, r, &batch); err != nil {
		writeError(w, r, err)
		return
	}
	if len(batch.Keys) == 0 {
		writeError(w, r, NewHTTPError(400, "empty_key_batch", "Select API keys to update"))
		return
	}
	for id, expected := range batch.Keys {
		if strings.TrimSpace(id) == "" || (expected.Limits == (QuotaLimits{}) && expected.RateLimitRPM == nil && expected.TokenLimitTPM == nil) {
			writeError(w, r, NewHTTPError(400, "invalid_key_batch", "Each API key requires an ID and current limits"))
			return
		}
	}
	batchID := NewID("quota_batch")
	if approval, required, approvalErr := s.approvalRequiredChecked(user, "quota_increase", quotaBatchResource, batchID, batch); approvalErr != nil {
		writeError(w, r, approvalErr)
		return
	} else if required {
		s.recordAdminAudit(r, user, "request_approval", quotaBatchResource, approval.ID, "", approval)
		writeJSON(w, http.StatusAccepted, map[string]any{"approval_required": true, "approval_id": approval.ID})
		return
	}
	result, err := s.applyKeyQuotaBatch(batch)
	if err != nil {
		writeError(w, r, err)
		return
	}
	s.recordAdminAudit(r, user, "update", quotaBatchResource, batchID, batch, result)
	writeJSON(w, http.StatusOK, result)
}

func quotaBatchForbidden() error {
	return NewHTTPError(403, "quota_batch_forbidden", "Only platform administrators can reset API key quotas in bulk")
}

func (s *Server) applyKeyQuotaBatch(batch keyQuotaBatch) (any, error) {
	if err := s.store.ResetAPIKeyQuotas(batch.Keys); err != nil {
		return nil, err
	}
	return map[string]int{"updated": len(batch.Keys)}, nil
}

func (s *Server) applyApprovedKeyQuotaBatch(request ApprovalRequest) (any, error) {
	var batch keyQuotaBatch
	if err := json.Unmarshal([]byte(request.Payload), &batch); err != nil || len(batch.Keys) == 0 {
		return nil, NewHTTPError(400, "invalid_approval_payload", "Invalid API key quota batch")
	}
	return s.applyKeyQuotaBatch(batch)
}

func quotaBatchConflict() error {
	return NewHTTPError(http.StatusConflict, "key_quota_changed", "API key limits or status changed. Refresh and review the batch again.")
}

func sameMinuteLimit(current, expected *int64) bool {
	return current == expected || (current != nil && expected != nil && *current == *expected)
}

func (s *GormStore) ResetAPIKeyQuotas(expected map[string]KeyQuotaSnapshot) error {
	ids := slices.Sorted(maps.Keys(expected))
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Transaction(func(tx *gorm.DB) error {
		// Keep bind parameters bounded while committing the whole selection atomically.
		for chunk := range slices.Chunk(ids, 500) {
			for _, id := range chunk {
				if err := s.lockScopeForUpdate(tx, "api_key", id); err != nil {
					return err
				}
			}
			var keys []APIKey
			if err := tx.Where("id IN ? AND status = ?", chunk, StatusActive).Find(&keys).Error; err != nil {
				return err
			}
			if len(keys) != len(chunk) {
				return quotaBatchConflict()
			}
			for _, key := range keys {
				before := expected[key.ID]
				if key.Limits != before.Limits || !sameMinuteLimit(key.RateLimitRPM, before.RateLimitRPM) || !sameMinuteLimit(key.TokenLimitTPM, before.TokenLimitTPM) {
					return quotaBatchConflict()
				}
			}
			result := tx.Model(&APIKey{}).Where("id IN ?", chunk).Updates(map[string]any{
				"rate_limit_rpm": nil, "token_limit_tpm": nil,
				"limit_rate_limit_rpm": 0, "limit_token_limit_tpm": 0,
				"limit_daily_requests": 0, "limit_monthly_requests": 0,
				"limit_daily_tokens": 0, "limit_monthly_tokens": 0,
				"limit_daily_cost_usd": 0, "limit_monthly_cost_usd": 0, "limit_max_concurrency": 0,
			})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != int64(len(chunk)) {
				return quotaBatchConflict()
			}
		}
		return nil
	})
}
