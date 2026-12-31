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

// withKeyHalfOpenClaim records the cooldown deadline the trial set when it
// claimed the key, so completion can tell whether a newer cooldown replaced it.
func withKeyHalfOpenClaim(ctx context.Context, deadline time.Time) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, keyHalfOpenClaim{}, deadline)
}

func keyHalfOpenDeadline(ctx context.Context) (time.Time, bool) {
	if ctx == nil {
		return time.Time{}, false
	}
	deadline, ok := ctx.Value(keyHalfOpenClaim{}).(time.Time)
	return deadline, ok
}

func hasKeyHalfOpenClaim(ctx context.Context) bool {
	_, ok := keyHalfOpenDeadline(ctx)
	return ok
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

// claimKeyTrial returns the new cooldown deadline when this call won the key's
// half-open trial, or nil when the key has no cooldown.
func (s *GormStore) claimKeyTrial(tx *gorm.DB, resourceID, keyID string, now time.Time) (*time.Time, error) {
	if keyID == "" {
		return nil, nil
	}
	var row providerResourceKeyFailure
	if err := keyFailures(tx, resourceID, keyID).Find(&row).Error; err != nil || row.CooldownUntil == nil {
		return nil, err
	}
	// Bind the expired deadline by value: Updates writes the new deadline into
	// row before the WHERE clause is built, so a pointer would compare against it.
	expired := *row.CooldownUntil
	if !now.Before(expired) {
		// Completion matches this deadline exactly, and PostgreSQL stores
		// microseconds, so drop the precision the column would lose.
		next := now.Add(s.keyCooldownWindow(row.FailureCount)).Truncate(time.Microsecond)
		claim := tx.Model(&providerResourceKeyFailure{}).Where("id = ? AND cooldown_until = ?", row.ID, expired).
			Updates(map[string]any{"cooldown_until": next, "updated_at": now})
		if claim.Error != nil {
			return nil, claim.Error
		}
		if claim.RowsAffected == 1 {
			return &next, nil
		}
	}
	return nil, NewHTTPError(http.StatusTooManyRequests, "api_key_resource_cooling_down", "API key is cooling down for this provider resource")
}

// The parent resource is locked throughout the read, increment and streak count.
func (s *GormStore) recordResourceFailure(tx *gorm.DB, resource ProviderResource, keyID string, now time.Time) (int, bool, error) {
	next := s.nextFailureCount(resource.FailureCount)
	if keyID == "" {
		return next, next >= s.failureThreshold, nil
	}
	live, err := s.lockLiveAttemptKey(tx, keyID)
	if err != nil {
		return 0, false, err
	}
	// A key deleted while its attempt was in flight keeps no per-key state, so
	// it cannot count toward the distinct-key threshold below.
	if live {
		if err := s.upsertKeyFailure(tx, resource.ID, keyID, now); err != nil {
			return 0, false, err
		}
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
	err = tx.Model(&providerResourceKeyFailure{}).
		Where("provider_resource_id = ? AND active_for_resource = ?", resource.ID, true).Count(&distinct).Error
	return next, distinct >= int64(s.distinctKeyFailureThreshold), err
}

// lockLiveAttemptKey reports whether the attempt's key still exists and holds
// it against DeleteAPIKey and DeleteProject until the transaction commits.
// Both take their scope lock before removing the key's failure rows, so a late
// completion either sees the key gone or finishes before those rows are removed.
func (s *GormStore) lockLiveAttemptKey(tx *gorm.DB, keyID string) (bool, error) {
	if err := s.lockScopeForSharedRead(tx, "api_key", keyID); err != nil {
		return false, err
	}
	var key APIKey
	if err := tx.Select("id", "project_id").Where("id = ?", keyID).Limit(1).Find(&key).Error; err != nil || key.ID == "" {
		return false, err
	}
	if err := s.lockScopeForSharedRead(tx, "project", key.ProjectID); err != nil {
		return false, err
	}
	// DeleteProject removes keys under the project lock alone, so check again
	// now that it is held.
	var count int64
	err := tx.Model(&APIKey{}).Where("id = ?", keyID).Count(&count).Error
	return count > 0, err
}

func (s *GormStore) upsertKeyFailure(tx *gorm.DB, resourceID, keyID string, now time.Time) error {
	var row providerResourceKeyFailure
	if err := keyFailures(tx, resourceID, keyID).Find(&row).Error; err != nil {
		return err
	}
	if row.ID == "" {
		row = providerResourceKeyFailure{ID: NewID("rkf"), ProviderResourceID: resourceID, APIKeyID: keyID}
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
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "provider_resource_id"}, {Name: "api_key_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"failure_count", "cooldown_until", "active_for_resource", "updated_at"}),
	}).Create(&row).Error
}

func recordKeySuccess(ctx context.Context, tx *gorm.DB, resource ProviderResource, now time.Time) error {
	if keyID := attemptAPIKeyFromContext(ctx); keyID != "" {
		// A parked key still owes one half-open trial after its cooldown expires,
		// so only the trial that claimed the current deadline may clear it. Any
		// other success resets a streak that has not reached a cooldown.
		query := keyFailures(tx, resource.ID, keyID)
		if deadline, ok := keyHalfOpenDeadline(ctx); ok {
			query = query.Where("cooldown_until IS NULL OR cooldown_until = ?", deadline)
		} else {
			query = query.Where("cooldown_until IS NULL")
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
