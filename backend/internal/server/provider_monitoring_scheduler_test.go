package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestProviderMonitoringRetriesOnlyFailedProviders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := NewMemoryStore()
		defer func() { _ = store.Close() }()
		provider := store.AddProvider(Provider{Name: "Single route", Type: "flaky"})
		store.AddProvider(Provider{Name: "Other", Type: "stable"})
		store.AddModel(Model{Name: "solo", Modality: "chat", Status: StatusActive})
		store.AddRoute(ModelRoute{ModelName: "solo", ProviderID: provider.ID, ProviderModel: "solo"})
		server := New(store)
		server.adapterRegistry.Register("stable", &pluginHealthProbeAdapter{}, AdapterCapabilityProbe)
		setProbe := func(adapter ProviderHealthProber) {
			server.pluginRuntimeMu.Lock()
			defer server.pluginRuntimeMu.Unlock()
			server.adapterRegistry.Register("flaky", adapter, AdapterCapabilityProbe)
		}
		setProbe(timeoutHealthProbeAdapter{})
		server.providerMonitoring.StartScheduler(5 * time.Minute)
		defer func() { _ = server.Shutdown(context.Background()) }()

		check := func(after time.Duration, probes, regular int, healthy bool) {
			t.Helper()
			time.Sleep(after)
			synctest.Wait()
			observations := store.ListProviderObservations(time.Time{})
			var attempts int
			for _, observation := range observations {
				if observation.ProviderID == provider.ID {
					attempts++
				}
			}
			if attempts != probes || len(observations)-attempts != regular {
				t.Fatalf("got %d probes and %d stable, want %d and %d", attempts, len(observations)-attempts, probes, regular)
			}
			routes, err := store.SelectRouteCandidates("solo")
			if healthy && (err != nil || len(routes) != 1) || !healthy && !errors.Is(err, ErrProviderMissing) {
				t.Fatalf("after %d probes: routes=%d, err=%v, want healthy=%t", probes, len(routes), err, healthy)
			}
		}
		check(time.Second, 1, 1, true)
		// A replacement scheduler must pick up the retry in the same revision.
		if err := server.providerMonitoring.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
		server.providerMonitoring.StartScheduler(5 * time.Minute)
		synctest.Wait()
		check(119*time.Second, 1, 1, true) // The retry interval starts when the timeout finishes.
		check(time.Second, 2, 1, true)
		check(2*time.Minute, 3, 1, false)
		check(time.Minute+time.Second, 3, 2, false) // The regular tick must not probe early.
		setProbe(&pluginHealthProbeAdapter{})
		check(time.Minute, 4, 2, true)
		check(2*time.Minute, 4, 2, true)
		setProbe(timeoutHealthProbeAdapter{})
		check(2*time.Minute, 5, 3, true)
	})
}

type overlappingProbe struct {
	calls atomic.Int32
	slow  bool
}

func (p *overlappingProbe) ProbeProvider(ctx context.Context, _ Provider) (any, error) {
	attempt := p.calls.Add(1)
	if p.slow && attempt == 2 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if !p.slow && attempt <= 3 {
		return nil, errors.New("temporary failure")
	}
	return map[string]any{"ok": true}, nil
}

func TestProviderMonitoringRetryDuringSlowSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := NewMemoryStore()
		defer func() { _ = store.Close() }()
		provider := store.AddProvider(Provider{Name: "Recovering", Type: "recovering"})
		store.AddProvider(Provider{Name: "Slow", Type: "slow"})
		store.AddModel(Model{Name: "solo", Modality: "chat", Status: StatusActive})
		store.AddRoute(ModelRoute{ModelName: "solo", ProviderID: provider.ID, ProviderModel: "solo"})
		server := New(store)
		defer func() { _ = server.Shutdown(context.Background()) }()
		recovering, slow := &overlappingProbe{}, &overlappingProbe{slow: true}
		server.adapterRegistry.Register("recovering", recovering, AdapterCapabilityProbe)
		server.adapterRegistry.Register("slow", slow, AdapterCapabilityProbe)
		server.providerMonitoring.StartScheduler(5 * time.Minute)
		replica := newProviderMonitoringScheduler(store, server.runProviderMonitoring)
		replica.StartScheduler(5 * time.Minute)
		defer func() { _ = replica.Shutdown(context.Background()) }()

		time.Sleep(5*time.Minute + time.Second)
		synctest.Wait()
		if recovering.calls.Load() != 3 || slow.calls.Load() != 2 {
			t.Fatalf("minute 5: recovering=%d, slow=%d", recovering.calls.Load(), slow.calls.Load())
		}
		if _, err := store.SelectRouteCandidates("solo"); !errors.Is(err, ErrProviderMissing) {
			t.Fatalf("expected unavailable route after three failures, got %v", err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		routes, err := store.SelectRouteCandidates("solo")
		if recovering.calls.Load() != 4 || err != nil || len(routes) != 1 {
			t.Fatalf("minute 6: attempts=%d, routes=%d, err=%v", recovering.calls.Load(), len(routes), err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if recovering.calls.Load() != 4 || slow.calls.Load() != 2 {
			t.Fatalf("duplicate probe after sweep: recovering=%d, slow=%d", recovering.calls.Load(), slow.calls.Load())
		}
	})
}

func TestProviderMonitoringRetryUsesOnlyScheduledProviderFailures(t *testing.T) {
	store := NewMemoryStore()
	defer func() { _ = store.Close() }()
	provider := store.AddProvider(Provider{Name: "Shared", Type: "timeout_health"})
	now := time.Now().UTC()
	for _, sample := range []ProviderObservation{
		{Source: "active_probe", ObservedAt: now.Add(-9 * time.Minute)},
		{Source: "active_probe", Success: true, ObservedAt: now.Add(-8 * time.Minute)},
		{Source: "active_probe", ObservedAt: now.Add(-5 * time.Minute)},
		{Source: "active_probe", ResourceID: "resource", ObservedAt: now.Add(-4 * time.Minute)},
		{Source: "gateway_request", ObservedAt: now.Add(-3 * time.Minute)},
	} {
		sample.ProviderID = provider.ID
		store.RecordProviderObservation(sample)
	}
	server := New(store)
	defer func() { _ = server.Shutdown(context.Background()) }()
	server.adapterRegistry.Register(provider.Type, timeoutHealthProbeAdapter{}, AdapterCapabilityProbe)
	for range 2 {
		next, err := server.providerMonitoring.runDue(context.Background(), now, true, time.Time{})
		if err != nil || next.Before(now.Add(2*time.Minute)) {
			t.Fatalf("retry deadline = %v, err = %v", next, err)
		}
	}
	if got := len(store.ListProviderObservations(time.Time{})); got != 6 {
		t.Fatalf("repeated retry rounds recorded %d observations, want 6", got)
	}
	if updated, _ := store.GetProvider(provider.ID); !updated.Healthy {
		t.Fatal("resource or gateway failures counted against provider health")
	}
	if _, err := server.integrations.TestProvider(context.Background(), provider.ID); err == nil {
		t.Fatal("manual probe unexpectedly succeeded")
	}
	if updated, _ := store.GetProvider(provider.ID); updated.Healthy {
		t.Fatal("manual probe should still apply the result immediately")
	}
	server.adapterRegistry.Register(provider.Type, &pluginHealthProbeAdapter{}, AdapterCapabilityProbe)
	if _, err := server.integrations.TestProvider(context.Background(), provider.ID); err != nil {
		t.Fatal(err)
	}
	failures, err := store.ProviderProbeFailures(context.Background())
	if err != nil || !failures[provider.ID].IsZero() {
		t.Fatalf("manual success did not reset scheduled failures: %v, %v", failures, err)
	}
}

func TestProviderMonitoringSchedulerRunsOncePerRevision(t *testing.T) {
	store := NewMemoryStore()
	runs := 0
	scheduler := newProviderMonitoringScheduler(store, func(context.Context, bool, time.Time) (time.Time, error) {
		runs++
		return time.Time{}, nil
	})
	base := time.Date(2026, time.October, 3, 12, 0, 0, 0, time.UTC)

	if _, err := scheduler.runDue(context.Background(), base, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := scheduler.runDue(context.Background(), base.Add(4*time.Minute), false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("same scheduler revision ran %d times, want 1", runs)
	}
	if _, err := scheduler.runDue(context.Background(), base.Add(5*time.Minute), false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("next scheduler revision ran %d times, want 2", runs)
	}
}

func TestProviderMonitoringSchedulerRetriesFailedRevision(t *testing.T) {
	store := NewMemoryStore()
	runs := 0
	scheduler := newProviderMonitoringScheduler(store, func(context.Context, bool, time.Time) (time.Time, error) {
		runs++
		if runs == 1 {
			return time.Time{}, errors.New("transient probe failure")
		}
		return time.Time{}, nil
	})
	now := time.Date(2026, time.October, 3, 12, 0, 0, 0, time.UTC)

	if _, err := scheduler.runDue(context.Background(), now, false, time.Time{}); err == nil {
		t.Fatal("first scheduler run unexpectedly succeeded")
	}
	if _, err := scheduler.runDue(context.Background(), now.Add(time.Minute), false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("failed scheduler revision ran %d times, want retry", runs)
	}
}
