package server

import (
	"testing"
	"time"
)

func TestLocalSkipReturnsHalfOpenResourceAndKeyTrials(t *testing.T) {
	store, _, id := newResourceRoutedStore(t, "trial_resource")
	breakerKeys(t, store, "first")
	store.keyFailureThreshold = 1
	ctx := withAttemptAPIKey(t.Context(), "first")
	store.FinishProviderResourceAttempt(ctx, id, "", AttemptFailed, Usage{})
	expired := time.Now().UTC().Add(-time.Minute)
	if err := keyFailures(store.db, id, "first").Model(&providerResourceKeyFailure{}).Update("cooldown_until", expired).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Model(&ProviderResource{}).Where("id = ?", id).Updates(map[string]any{"healthy": false, "cooldown_until": expired, "rate_limit_rpm": 1, "max_concurrency": 1}).Error; err != nil {
		t.Fatal(err)
	}
	route := RouteSelection{Resource: &ProviderResource{ID: id}}
	for i := 0; i < 2; i++ {
		lease, trial, err := store.CheckProviderResourceCapacity(ctx, id)
		if err != nil || !hasHalfOpenClaim(trial) || !hasKeyHalfOpenClaim(trial) {
			t.Fatalf("trial %d: %v", i, err)
		}
		if err := store.cancelUnsentProviderAttempt(trial, route, lease); err != nil {
			t.Fatal(err)
		}
		if got := providerResourceRequestTotal(t, store, id); got != 0 {
			t.Fatalf("unused requests=%d", got)
		}
		if findResource(t, store, id).Healthy {
			t.Fatal("local skip healed a failed resource")
		}
	}
}
