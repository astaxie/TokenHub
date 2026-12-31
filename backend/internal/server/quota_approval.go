package server

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"gorm.io/gorm"
)

// ApproveQuotaRequest keeps the reviewed policy, key mutations and decision in
// one transaction. A failed decision must leave the original snapshot retryable.
func (s *GormStore) ApproveQuotaRequest(request ApprovalRequest, actorID, reason string, apply func(Store) (any, error)) (ApprovalRequest, any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var item ApprovalRequest
	var result any
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// Nested store methods use the same transaction, including critical reads.
		// Their local mutex avoids re-entering the parent store's write lock.
		scoped := *s
		scoped.db, scoped.readDB, scoped.analyticsDB = tx, tx, tx
		scoped.mu = &sync.Mutex{}
		var err error
		item, err = scoped.UpdateApprovalRequestStatus(request.ID, "approved", actorID, reason)
		if err != nil {
			return err
		}
		if request.ResourceType == "quota-policies" && request.ResourceID != "" {
			if err := checkReviewedQuota(tx, request); err != nil {
				return err
			}
		}
		result, err = apply(&scoped)
		return err
	})
	return item, result, err
}

func checkReviewedQuota(tx *gorm.DB, request ApprovalRequest) error {
	var review struct {
		UpdatedAt *time.Time     `json:"policy_updated_at"`
		Fields    map[string]any `json:"fields"`
	}
	if err := json.Unmarshal([]byte(request.Payload), &review); err != nil {
		return NewHTTPError(http.StatusBadRequest, "invalid_approval_payload", "Approval payload is invalid")
	}
	current, err := lockAdminResourceForMutation(tx, "quota-policies", request.ResourceID)
	if err != nil {
		return err
	}
	// Pending requests from older consoles may have lost their target.
	// Never promote an incomplete scoped edit to a wider policy on approval.
	if !globalQuotaTarget(current) {
		scope := firstStringField(review.Fields, "scope", "scope_type")
		if scope == "" || (stringField(current.Fields, "scope_id") != "" && stringField(review.Fields, "scope_id") == "") {
			return quotaPolicyChanged()
		}
	}
	// Older pending requests predate explicit revision tracking.
	stale := current.UpdatedAt.After(request.CreatedAt)
	if review.UpdatedAt != nil {
		stale = !current.UpdatedAt.Equal(*review.UpdatedAt)
	}
	if stale {
		return quotaPolicyChanged()
	}
	return nil
}

func quotaPolicyChanged() error {
	return NewHTTPError(http.StatusConflict, "quota_policy_changed", "Quota policy changed. Reload the current policy and retry.")
}
