package server

import (
	"context"
	"net/http"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type providerResourceKeyFailure struct {
	ID                 string
	ProviderResourceID string
	APIKeyID           string
	FailureCount       int
	CooldownUntil      *time.Time
	ActiveForResource  bool
	UpdatedAt          time.Time
}

type attemptAPIKey struct{}
type keyHalfOpenClaim struct{}

func withAttemptAPIKey(ctx context.Context, apiKeyID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, attemptAPIKey{}, apiKeyID)
}

func attemptAPIKeyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(attemptAPIKey{}).(string)
	return id
}

func withKeyHalfOpenClaim(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, keyHalfOpenClaim{}, true)
}

func hasKeyHalfOpenClaim(ctx context.Context) bool {
	return ctx != nil && ctx.Value(keyHalfOpenClaim{}) == true
}

func (s *GormStore) keyCooldownWindow(failures int) time.Duration {
	return s.cooldownWindowFor(failures, s.keyFailureThreshold)
}

func (s *GormStore) keyFailureCountCeiling() int {
	return s.failureCountCeilingFor(s.keyFailureThreshold)
}

func keyFailures(tx *gorm.DB, resourceID, keyID string) *gorm.DB {
	return tx.Where("provider_resource_id = ? AND api_key_id = ?", resourceID, keyID)
}

func (s *GormStore) claimKeyTrial(tx *gorm.DB, resourceID, keyID string, now time.Time) (bool, error) {
	if keyID == "" {
		return false, nil
	}
	var row providerResourceKeyFailure
	if err := keyFailures(tx, resourceID, keyID).Find(&row).Error; err != nil || row.CooldownUntil == nil {
		return false, err
	}
	if !now.Before(*row.CooldownUntil) {
		claim := tx.Model(&row).Where("cooldown_until = ?", row.CooldownUntil).
			Updates(map[string]any{"cooldown_until": now.Add(s.keyCooldownWindow(row.FailureCount)), "updated_at": now})
		if claim.Error != nil {
			return false, claim.Error
		}
		if claim.RowsAffected == 1 {
			return true, nil
		}
	}
	return false, NewHTTPError(http.StatusTooManyRequests, "api_key_resource_cooling_down", "API key is cooling down for this provider resource")
}

// The parent resource is locked throughout the read, increment and streak count.
func (s *GormStore) recordResourceFailure(tx *gorm.DB, resource ProviderResource, keyID string, now time.Time) (int, bool, error) {
	next := s.nextFailureCount(resource.FailureCount)
	if keyID == "" {
		return next, next >= s.failureThreshold, nil
	}
	var row providerResourceKeyFailure
	if err := keyFailures(tx, resource.ID, keyID).Find(&row).Error; err != nil {
		return 0, false, err
	}
	if row.ID == "" {
		row = providerResourceKeyFailure{ID: NewID("rkf"), ProviderResourceID: resource.ID, APIKeyID: keyID}
	}
	if ceiling := s.keyFailureCountCeiling(); row.FailureCount < ceiling {
		row.FailureCount++
	} else {
		row.FailureCount = ceiling
	}
	row.ActiveForResource = true
	row.UpdatedAt = now
	if row.FailureCount >= s.keyFailureThreshold {
		until := now.Add(s.keyCooldownWindow(row.FailureCount))
		row.CooldownUntil = &until
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "provider_resource_id"}, {Name: "api_key_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"failure_count", "cooldown_until", "active_for_resource", "updated_at"}),
	}).Create(&row).Error; err != nil {
		return 0, false, err
	}
	if !resource.Healthy {
		return next, true, nil
	}
	// Only failed recovery trials escalate the resource backoff. A single
	// noisy key may already have saturated the counter before another fails.
	next = min(next, s.failureThreshold)
	if next < s.failureThreshold {
		return next, false, nil
	}
	var distinct int64
	err := tx.Model(&providerResourceKeyFailure{}).
		Where("provider_resource_id = ? AND active_for_resource = ?", resource.ID, true).Count(&distinct).Error
	return next, distinct >= int64(s.distinctKeyFailureThreshold), err
}

func recordKeySuccess(ctx context.Context, tx *gorm.DB, resource ProviderResource, now time.Time) error {
	if keyID := attemptAPIKeyFromContext(ctx); keyID != "" {
		query := keyFailures(tx, resource.ID, keyID)
		if !hasKeyHalfOpenClaim(ctx) {
			query = query.Where("cooldown_until IS NULL OR cooldown_until <= ?", now)
		}
		if err := query.Delete(&providerResourceKeyFailure{}).Error; err != nil {
			return err
		}
	}
	if resource.Healthy && resource.FailureCount > 0 {
		return tx.Model(&providerResourceKeyFailure{}).
			Where("provider_resource_id = ? AND active_for_resource = ?", resource.ID, true).
			Updates(map[string]any{"active_for_resource": false, "updated_at": now}).Error
	}
	return nil
}

func clearResourceKeyFailures(tx *gorm.DB, resourceID string) error {
	return tx.Where("provider_resource_id = ?", resourceID).Delete(&providerResourceKeyFailure{}).Error
}

// Admin operations that reset the resource streak also reset every key.
func (s *GormStore) updateResourceHealth(id string, updates map[string]any) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&ProviderResource{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		if updates["failure_count"] == 0 {
			return clearResourceKeyFailures(tx, id)
		}
		return nil
	})
}
