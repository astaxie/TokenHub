package server

import (
	"context"
	"time"

	"gorm.io/gorm"
)

type providerReservationKey struct{}

// A hook may span a minute boundary. Only release a request from the bucket
// charged by this attempt, using the database clock from acquisition.
type providerRequestReservation struct {
	at, trialDeadline time.Time
	bucket            string
}

func (r *providerRequestReservation) record(resource ProviderResource, at time.Time) {
	r.at = at
	r.bucket = ""
	if resource.RateLimitRPM > 0 || resource.TokenLimitTPM > 0 {
		r.bucket = minuteBucket(at)
	}
}

func cancelUnsentChatAttempt(store Store, ctx context.Context, route RouteSelection, leaseID string) error {
	if undo, ok := store.(interface {
		cancelUnsentProviderAttempt(context.Context, RouteSelection, string) error
	}); ok {
		return undo.cancelUnsentProviderAttempt(ctx, route, leaseID)
	}
	store.ReleaseProviderResourceCapacity(routeResourceID(route), leaseID)
	return nil
}

// A decline followed by local incompatibility has no upstream operation.
// Cancel its provisional metering record and capacity together before the
// next candidate reuses the attempt number. Never undo a newer breaker claim.
func (s *GormStore) cancelUnsentProviderAttempt(ctx context.Context, route RouteSelection, leaseID string) error {
	heartbeatErr := s.stopInFlightLeaseHeartbeat(leaseID)
	s.mu.Lock()
	defer s.mu.Unlock()
	resourceID := routeResourceID(route)
	r, _ := ctx.Value(providerReservationKey{}).(*providerRequestReservation)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if resourceID != "" {
			if err := s.lockScopeForUpdate(tx, "provider_resource", resourceID); err != nil {
				return err
			}
		}
		if snapshot := route.MeteringSnapshot; snapshot != nil && snapshot.RequestID != "" {
			cancel := tx.Where("id = ? AND kind = ? AND scope = ?", snapshot.ID, "attempt_prepared", snapshot.RequestID).Delete(&meteringEntry{})
			if cancel.Error != nil {
				return cancel.Error
			}
			if cancel.RowsAffected != 1 {
				return ErrCoordinationLeaseLost
			}
		}
		if leaseID != "" {
			if err := tx.Where("id = ? AND scope_type = ? AND scope_id = ?", leaseID, "provider_resource", resourceID).Delete(&InFlightLease{}).Error; err != nil {
				return err
			}
		}
		if r == nil || resourceID == "" {
			return nil
		}
		if r.bucket != "" {
			if err := tx.Model(&ProviderResourceBucket{}).Where("resource_id = ? AND bucket = ? AND requests > 0", resourceID, r.bucket).
				UpdateColumn("requests", gorm.Expr("requests - 1")).Error; err != nil {
				return err
			}
		}
		if !r.trialDeadline.IsZero() {
			if err := tx.Model(&ProviderResource{}).Where("id = ? AND healthy = ? AND cooldown_until = ?", resourceID, false, r.trialDeadline).
				UpdateColumn("cooldown_until", r.at).Error; err != nil {
				return err
			}
		}
		if deadline, ok := keyHalfOpenDeadline(ctx); ok {
			if err := keyFailures(tx, resourceID, attemptAPIKeyFromContext(ctx)).Model(&providerResourceKeyFailure{}).
				Where("cooldown_until = ?", deadline).UpdateColumn("cooldown_until", r.at).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return heartbeatErr
}
