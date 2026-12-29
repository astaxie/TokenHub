package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func secondBreakerSecret(t *testing.T, store *GormStore) string {
	t.Helper()
	project := store.CreateProject(Project{Name: "Second breaker tenant"})
	_, secret, err := store.CreateAPIKey(project.ID, APIKey{
		Name: "second-key", Allowed: []string{"gpt-4.1-mini"}, Status: StatusActive,
	}, "thk_second_breaker_key")
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

// breakerKeys creates real API keys with the given IDs, since key failure
// state is only recorded for keys that still exist.
func breakerKeys(t *testing.T, store *GormStore, ids ...string) {
	t.Helper()
	project := store.CreateProject(Project{Name: "Breaker keys"})
	for _, id := range ids {
		if _, _, err := store.CreateAPIKey(project.ID, APIKey{ID: id, Name: id, Status: StatusActive}, "thk_breaker_"+id); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGatewayResourceKeyIsolationAndFailover(t *testing.T) {
	store, first, id := newResourceRoutedStore(t, "flaky_resource")
	second := secondBreakerSecret(t, store)
	breakerKeys(t, store, "third")
	store.keyFailureThreshold = 2
	store.failureThreshold = 2
	failing, calls := true, 0
	server := New(store)
	server.adapterRegistry.Register("flaky_resource", flakyAdapter{failing: &failing, calls: &calls}, AdapterCapabilityChat)
	app := server.Handler()
	chat := func(secret string, want int) {
		t.Helper()
		resp := doJSON(t, app, http.MethodPost, "/v1/chat/completions", map[string]any{
			"model":    "gpt-4.1-mini",
			"messages": []map[string]any{{"role": "user", "content": "hi"}},
		}, secret)
		if resp.Code != want || (want == 429 && !strings.Contains(resp.Body, "api_key_resource_cooling_down")) {
			t.Fatalf("want %d, got %d: %s", want, resp.Code, resp.Body)
		}
	}
	chat(first, 502)
	chat(first, 502)
	failing = false
	chat(first, 429)
	chat(second, 200)
	chat(first, 429)
	if calls != 3 || !findResource(t, store, id).Healthy {
		t.Fatalf("expected three primary calls and a healthy resource, got %d calls", calls)
	}
	// One failure reaches the total threshold but cannot combine with the
	// parked key after the second tenant's success ended that streak.
	store.failureThreshold = 1
	store.FinishProviderResourceAttempt(withAttemptAPIKey(t.Context(), "third"), id, "", AttemptFailed, Usage{})
	if !findResource(t, store, id).Healthy {
		t.Fatal("stale failure counted toward the next streak")
	}
	backup := store.AddProvider(Provider{ID: "prv_backup", Name: "Backup", Type: ProviderMock, Status: StatusActive, Healthy: true})
	resource, err := store.AddProviderResource(ProviderResource{
		ProviderID: backup.ID, Name: "Backup", ResourceType: "mock", Status: StatusActive, Healthy: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateRoute(ModelRoute{
		ModelName: "gpt-4.1-mini", ProviderID: backup.ID, ProviderResourceID: resource.ID,
		ProviderModel: "backup-chat", Priority: 2, Weight: 100, Status: StatusActive, Strategy: "priority_only",
	}); err != nil {
		t.Fatal(err)
	}
	chat(first, 200)
	if calls != 3 {
		t.Fatal("parked key reached the primary")
	}
	chat(second, 200)
	if calls != 4 {
		t.Fatal("healthy key bypassed the primary")
	}
	if !shouldFailoverRoutedError(NewHTTPError(429, "api_key_resource_cooling_down", "cooldown"), true) {
		t.Fatal("bound routes must allow failover during key cooldown")
	}
}

func assertKeyFailureRows(t *testing.T, store *GormStore, id string, want int64) {
	t.Helper()
	var count int64
	if err := store.db.Model(&providerResourceKeyFailure{}).Where("provider_resource_id = ?", id).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != want {
		t.Fatalf("got %d key failure rows, want %d", count, want)
	}
}

func TestResourceKeyHalfOpen(t *testing.T) {
	store, _, id := newResourceRoutedStore(t, "flaky_resource")
	breakerKeys(t, store, "first")
	store.keyFailureThreshold = 1
	store.cooldownDuration, store.cooldownMax = time.Minute, time.Hour
	ctx := withAttemptAPIKey(t.Context(), "first")
	store.FinishProviderResourceAttempt(ctx, id, "", AttemptFailed, Usage{})
	store.FinishProviderResourceAttempt(ctx, id, "", AttemptNeutral, Usage{})
	store.FinishProviderResourceAttempt(ctx, id, "", AttemptSucceeded, Usage{})
	assertKeyFailureRows(t, store, id, 1)
	expire := func() {
		t.Helper()
		if err := keyFailures(store.db, id, "first").Model(&providerResourceKeyFailure{}).
			Update("cooldown_until", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
			t.Fatal(err)
		}
	}
	expire()
	type result struct {
		lease string
		ctx   context.Context
		err   error
	}
	results := make(chan result, 8)
	for range cap(results) {
		go func() {
			lease, trial, err := store.CheckProviderResourceCapacity(ctx, id)
			results <- result{lease, trial, err}
		}()
	}
	var winner result
	admitted := 0
	for range cap(results) {
		r := <-results
		if r.err == nil {
			admitted++
			winner = r
		} else if AsHTTPError(r.err).Code != "api_key_resource_cooling_down" {
			t.Fatal(r.err)
		}
	}
	if admitted != 1 || !hasKeyHalfOpenClaim(winner.ctx) {
		t.Fatalf("expected one marked trial, admitted %d", admitted)
	}
	store.FinishProviderResourceAttempt(winner.ctx, id, winner.lease, AttemptFailed, Usage{})
	var row providerResourceKeyFailure
	if err := keyFailures(store.db, id, "first").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.FailureCount != 2 || row.CooldownUntil == nil || row.CooldownUntil.Sub(row.UpdatedAt) != 2*time.Minute {
		t.Fatalf("expected doubled cooldown, got %+v", row)
	}
	expire()
	lease, trial, err := store.CheckProviderResourceCapacity(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	store.FinishProviderResourceAttempt(trial, id, lease, AttemptSucceeded, Usage{})
	assertKeyFailureRows(t, store, id, 0)
}

func TestResourceDistinctKeyTripAndCleanup(t *testing.T) {
	store, secret, id := newResourceRoutedStore(t, "flaky_resource")
	_, key, err := store.ValidateAPIKey(secret, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	breakerKeys(t, store, "second")
	store.failureThreshold, store.keyFailureThreshold = 2, 2
	fail := func(ctx context.Context) {
		store.FinishProviderResourceAttempt(ctx, id, "", AttemptFailed, Usage{})
	}
	first := withAttemptAPIKey(t.Context(), key.ID)
	fail(first)
	fail(first)
	if !findResource(t, store, id).Healthy {
		t.Fatal("one key opened the resource breaker")
	}
	fail(withAttemptAPIKey(t.Context(), "second"))
	r := findResource(t, store, id)
	if r.Healthy || r.CooldownUntil == nil || r.LastCheckedAt == nil || r.CooldownUntil.Sub(*r.LastCheckedAt) != store.cooldownDuration {
		t.Fatal("expected initial resource trip at base cooldown")
	}
	for _, keyID := range []string{key.ID, "second", "third"} {
		_, _, err := store.CheckProviderResourceCapacity(withAttemptAPIKey(t.Context(), keyID), id)
		if err == nil || AsHTTPError(err).Status != 429 || AsHTTPError(err).Code != "provider_resource_cooling_down" {
			t.Fatalf("expected global cooldown, got %v", err)
		}
	}
	assertKeyFailureRows(t, store, id, 2)
	if _, err := store.RecoverProviderResource(id); err != nil {
		t.Fatal(err)
	}
	assertKeyFailureRows(t, store, id, 0)
	fail(first)
	assertKeyFailureRows(t, store, id, 1)
	if err := store.DeleteAPIKey(key.ID); err != nil {
		t.Fatal(err)
	}
	assertKeyFailureRows(t, store, id, 0)
	fail(withAttemptAPIKey(t.Context(), "second"))
	assertKeyFailureRows(t, store, id, 1)
	fail(t.Context())
	if findResource(t, store, id).Healthy {
		t.Fatal("unkeyed failure did not trip the resource breaker")
	}
	if err := store.DeleteProviderResource(id); err != nil {
		t.Fatal(err)
	}
	assertKeyFailureRows(t, store, id, 0)
}

func TestParkedKeyCannotClaimResourceTrial(t *testing.T) {
	t.Setenv("TOKENHUB_RESOURCE_FAILURE_THRESHOLD", "1")
	t.Setenv("TOKENHUB_RESOURCE_KEY_FAILURE_THRESHOLD", "1")
	t.Setenv("TOKENHUB_RESOURCE_DISTINCT_KEY_THRESHOLD", "1")
	store, _, id := newResourceRoutedStore(t, "flaky_resource")
	breakerKeys(t, store, "first")
	first := withAttemptAPIKey(t.Context(), "first")
	store.FinishProviderResourceAttempt(first, id, "", AttemptFailed, Usage{})
	if findResource(t, store, id).Healthy {
		t.Fatal("single-key configuration did not open the resource breaker")
	}
	expireCooldown(t, store, id)
	lease, _, err := store.CheckProviderResourceCapacity(first, id)
	if err == nil || AsHTTPError(err).Code != "api_key_resource_cooling_down" || lease != "" {
		t.Fatalf("parked key must be rejected before claiming a trial, got lease %q and error %v", lease, err)
	}
	lease, trial, err := store.CheckProviderResourceCapacity(withAttemptAPIKey(t.Context(), "second"), id)
	if err != nil || !hasHalfOpenClaim(trial) {
		t.Fatalf("second key could not claim the resource trial: %v", err)
	}
	store.FinishProviderResourceAttempt(trial, id, lease, AttemptSucceeded, Usage{})
	assertKeyFailureRows(t, store, id, 0)
}

func TestStaleKeyTrialKeepsNewerCooldown(t *testing.T) {
	store, _, id := newResourceRoutedStore(t, "flaky_resource")
	breakerKeys(t, store, "first")
	store.keyFailureThreshold = 1
	store.cooldownDuration, store.cooldownMax = time.Minute, time.Hour
	ctx := withAttemptAPIKey(t.Context(), "first")
	store.FinishProviderResourceAttempt(ctx, id, "", AttemptFailed, Usage{})
	expire := func() {
		t.Helper()
		if err := keyFailures(store.db, id, "first").Model(&providerResourceKeyFailure{}).
			Update("cooldown_until", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
			t.Fatal(err)
		}
	}
	expire()
	slowLease, slow, err := store.CheckProviderResourceCapacity(ctx, id)
	if err != nil || !hasKeyHalfOpenClaim(slow) {
		t.Fatalf("first trial was not admitted: %v", err)
	}
	expire()
	lease, second, err := store.CheckProviderResourceCapacity(ctx, id)
	if err != nil || !hasKeyHalfOpenClaim(second) {
		t.Fatalf("second trial was not admitted: %v", err)
	}
	store.FinishProviderResourceAttempt(second, id, lease, AttemptFailed, Usage{})
	store.FinishProviderResourceAttempt(slow, id, slowLease, AttemptSucceeded, Usage{})
	assertKeyFailureRows(t, store, id, 1)
	if _, _, err := store.CheckProviderResourceCapacity(ctx, id); err == nil || AsHTTPError(err).Code != "api_key_resource_cooling_down" {
		t.Fatalf("stale trial cleared the newer cooldown: %v", err)
	}
}

func TestInFlightSuccessKeepsExpiredKeyCooldown(t *testing.T) {
	store, _, id := newResourceRoutedStore(t, "flaky_resource")
	breakerKeys(t, store, "first")
	store.cooldownDuration, store.cooldownMax = time.Minute, time.Hour
	ctx := withAttemptAPIKey(t.Context(), "first")
	admit := func() (string, context.Context) {
		t.Helper()
		lease, attempt, err := store.CheckProviderResourceCapacity(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return lease, attempt
	}

	// Below the threshold there is no cooldown, so any success ends the streak.
	store.keyFailureThreshold = 2
	store.FinishProviderResourceAttempt(ctx, id, "", AttemptFailed, Usage{})
	assertKeyFailureRows(t, store, id, 1)
	store.FinishProviderResourceAttempt(ctx, id, "", AttemptSucceeded, Usage{})
	assertKeyFailureRows(t, store, id, 0)

	store.keyFailureThreshold = 1
	slowLease, slow := admit()
	lease, failing := admit()
	store.FinishProviderResourceAttempt(failing, id, lease, AttemptFailed, Usage{})
	if err := keyFailures(store.db, id, "first").Model(&providerResourceKeyFailure{}).
		Update("cooldown_until", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	store.FinishProviderResourceAttempt(slow, id, slowLease, AttemptSucceeded, Usage{})
	assertKeyFailureRows(t, store, id, 1)

	lease, trial := admit()
	deadline, claimed := keyHalfOpenDeadline(trial)
	if !claimed || !deadline.Equal(deadline.Truncate(time.Microsecond)) {
		t.Fatalf("expected a trial claim at database precision, got %v (claimed %v)", deadline, claimed)
	}
	if _, _, err := store.CheckProviderResourceCapacity(ctx, id); err == nil || AsHTTPError(err).Code != "api_key_resource_cooling_down" {
		t.Fatalf("second request was admitted during the trial: %v", err)
	}
	store.FinishProviderResourceAttempt(trial, id, lease, AttemptFailed, Usage{})
	var row providerResourceKeyFailure
	if err := keyFailures(store.db, id, "first").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.FailureCount != 2 || row.CooldownUntil == nil || row.CooldownUntil.Sub(row.UpdatedAt) != 2*time.Minute {
		t.Fatalf("expected doubled cooldown, got %+v", row)
	}
}

func TestResourceMonitorResetClearsDistinctKeyStreak(t *testing.T) {
	store, _, id := newResourceRoutedStore(t, "flaky_resource")
	breakerKeys(t, store, "key-a", "key-b")
	store.failureThreshold, store.keyFailureThreshold, store.distinctKeyFailureThreshold = 2, 2, 2
	fail := func(keyID string) {
		store.FinishProviderResourceAttempt(withAttemptAPIKey(t.Context(), keyID), id, "", AttemptFailed, Usage{})
	}
	fail("key-a")
	monitor := store.CreateResource("monitors", AdminResource{
		Name: "Resource monitor", Status: StatusActive,
		Fields: map[string]any{"target_type": "provider_resource", "provider_resource_id": id},
	})
	result, err := store.RunMonitor(monitor.ID)
	if err != nil || result.Status != "ok" {
		t.Fatalf("resource monitor did not report healthy: %+v %v", result, err)
	}
	if r := findResource(t, store, id); !r.Healthy || r.FailureCount != 0 {
		t.Fatalf("monitor did not reset the resource streak: %+v", r)
	}
	assertKeyFailureRows(t, store, id, 0)
	fail("key-b")
	fail("key-b")
	if !findResource(t, store, id).Healthy {
		t.Fatal("key B alone tripped the resource breaker after a monitor reset")
	}
	if _, _, err := store.CheckProviderResourceCapacity(withAttemptAPIKey(t.Context(), "key-a"), id); err != nil {
		t.Fatalf("key A should still route after key B failed alone: %v", err)
	}
}

func TestLateCompletionForDeletedKeyLeavesNoState(t *testing.T) {
	store, _, id := newResourceRoutedStore(t, "flaky_resource")
	breakerKeys(t, store, "key-a", "key-b")
	store.failureThreshold, store.keyFailureThreshold, store.distinctKeyFailureThreshold = 2, 2, 2
	ctxA := withAttemptAPIKey(t.Context(), "key-a")
	lease, attempt, err := store.CheckProviderResourceCapacity(ctxA, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteAPIKey("key-a"); err != nil {
		t.Fatal(err)
	}
	store.FinishProviderResourceAttempt(attempt, id, lease, AttemptFailed, Usage{})
	assertKeyFailureRows(t, store, id, 0)
	store.FinishProviderResourceAttempt(withAttemptAPIKey(t.Context(), "key-b"), id, "", AttemptFailed, Usage{})
	assertKeyFailureRows(t, store, id, 1)
	if !findResource(t, store, id).Healthy {
		t.Fatal("deleted key counted toward the distinct-key threshold")
	}

	// A key removed with its project is skipped the same way.
	project := store.CreateProject(Project{Name: "Doomed tenant"})
	if _, _, err := store.CreateAPIKey(project.ID, APIKey{ID: "key-c", Name: "key-c", Status: StatusActive}, "thk_breaker_key-c"); err != nil {
		t.Fatal(err)
	}
	ctxC := withAttemptAPIKey(t.Context(), "key-c")
	lease, attempt, err = store.CheckProviderResourceCapacity(ctxC, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteProject(project.ID); err != nil {
		t.Fatal(err)
	}
	store.FinishProviderResourceAttempt(attempt, id, lease, AttemptFailed, Usage{})
	assertKeyFailureRows(t, store, id, 1)
	if !findResource(t, store, id).Healthy {
		t.Fatal("key from a deleted project counted toward the distinct-key threshold")
	}
}
