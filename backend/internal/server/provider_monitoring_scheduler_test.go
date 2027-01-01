package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	pluginmeta "tokenhub/backend/internal/plugin"

	"gorm.io/gorm"
)

type monitoringSequenceProbe struct {
	calls     atomic.Int32
	successAt int32
}

func (p *monitoringSequenceProbe) ProbeProvider(context.Context, Provider) (any, error) {
	if p.calls.Add(1) == p.successAt {
		return map[string]any{"ok": true}, nil
	}
	return nil, errors.New("temporary failure")
}

func TestProviderMonitoringRetriesProbePersistence(t *testing.T) {
	for _, tc := range []struct {
		name      string
		successAt int32
		checkAt   time.Duration
	}{
		{"health update", 4, 8 * time.Minute},      // Fail at 0, 2, 4, then recover at 6.
		{"observation insert", 3, 5 * time.Minute}, // Recover at 4 before the next failure at 5.
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := NewMemoryStore()
				defer func() { _ = store.Close() }()
				provider := store.AddProvider(Provider{Name: "Recovering", Type: "recovery_persistence"})
				store.AddModel(Model{Name: "solo", Modality: "chat", Status: StatusActive})
				store.AddRoute(ModelRoute{ModelName: "solo", ProviderID: provider.ID, ProviderModel: "solo"})
				server := New(store)
				defer func() { _ = server.Shutdown(context.Background()) }()
				probe := &monitoringSequenceProbe{successAt: tc.successAt}
				server.adapterRegistry.Register(provider.Type, probe, AdapterCapabilityProbe)

				var rejected atomic.Bool
				var err error
				if tc.name == "health update" {
					err = store.db.Callback().Update().Before("gorm:update").Register("test:reject_health", func(tx *gorm.DB) {
						values, _ := tx.Statement.Dest.(map[string]any)
						if tx.Statement.Table == "providers" && values["healthy"] == true && !rejected.Swap(true) {
							_ = tx.AddError(errors.New("injected health update failure"))
						}
					})
				} else {
					err = store.db.Callback().Create().Before("gorm:create").Register("test:reject_observation", func(tx *gorm.DB) {
						sample, ok := tx.Statement.Dest.(*ProviderObservation)
						if ok && sample.Success && !rejected.Swap(true) {
							_ = tx.AddError(errors.New("injected observation insert failure"))
						}
					})
				}
				if err != nil {
					t.Fatal(err)
				}
				server.providerMonitoring.StartScheduler(5 * time.Minute)
				successAt := time.Duration(tc.successAt-1) * 2 * time.Minute
				time.Sleep(successAt)
				synctest.Wait()
				if !rejected.Load() || len(store.ListProviderObservations(time.Time{})) != int(tc.successAt)-1 {
					t.Fatal("failed write must leave the successful observation uncommitted")
				}
				time.Sleep(tc.checkAt - successAt)
				synctest.Wait()
				routes, err := store.SelectRouteCandidates("solo")
				if err != nil || len(routes) != 1 {
					t.Fatalf("expected route available at %v, got %d routes, err=%v", tc.checkAt, len(routes), err)
				}
				history := store.ListProviderObservations(time.Time{})
				if probe.calls.Load() != 4 || len(history) != 4 || !history[4-tc.successAt].Success {
					t.Fatalf("expected four probes and four records including the recovery, got %d probes and %d records", probe.calls.Load(), len(history))
				}
			})
		})
	}
}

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
	calls      atomic.Int32
	failures   int32
	slowAt     int32
	firstDelay time.Duration
	slowDelay  time.Duration
}

func (p *overlappingProbe) ProbeProvider(ctx context.Context, _ Provider) (any, error) {
	attempt := p.calls.Add(1)
	if attempt == 1 {
		time.Sleep(p.firstDelay)
	}
	if attempt == p.slowAt {
		if p.slowDelay > 0 {
			time.Sleep(p.slowDelay)
			return map[string]any{"ok": true}, nil
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if attempt <= p.failures {
		return nil, errors.New("temporary failure")
	}
	return map[string]any{"ok": true}, nil
}

func registerMonitoringQuotaFixture(t *testing.T, server *Server, provider Provider, probe *overlappingProbe, delay time.Duration) (*atomic.Int32, ProviderResource) {
	t.Helper()
	resource, err := server.store.AddProviderResource(ProviderResource{
		ProviderID: provider.ID, Name: "Account", ResourceType: "monitoring_account", Status: StatusActive, Healthy: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	pluginID := "tokenhub.provider.monitoring-overlap"
	if err := server.adapterRegistry.RegisterPlugin(pluginmeta.BuiltInProvider(pluginID, "Monitoring overlap", []string{provider.Type}, []string{string(AdapterCapabilityQuota)}), AdapterRegistration{
		Type: provider.Type, Adapter: probe, Capabilities: []AdapterCapability{AdapterCapabilityProbe, AdapterCapabilityQuota},
	}); err != nil {
		t.Fatal(err)
	}
	calls := &atomic.Int32{}
	if err := server.pluginActions.Register(pluginmeta.ActionDescriptor{
		PluginID: pluginID, ActionID: "monitoring.quota.read", Kind: pluginmeta.ActionKindRead,
		Capability: "quota.read", Subject: provider.Type, Metadata: map[string]string{"provider_resource_type": resource.ResourceType},
	}, pluginmeta.ActionHandlerFunc(func(_ context.Context, _ pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		call := calls.Add(1)
		if call == 2 {
			time.Sleep(delay)
		}
		return pluginmeta.ActionResult{Data: map[string]any{"plan_type": "test", "remaining_percent": float64(call)}}, nil
	})); err != nil {
		t.Fatal(err)
	}
	return calls, resource
}

func TestProviderMonitoringQuotaRefreshDuringSlowRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := NewMemoryStore()
		defer func() { _ = store.Close() }()
		provider := store.AddProvider(Provider{Name: "Retrying", Type: "quota_retry"})
		server := New(store)
		defer func() { _ = server.Shutdown(context.Background()) }()
		probe := &overlappingProbe{firstDelay: 50 * time.Second, failures: 2, slowAt: 3, slowDelay: time.Minute}
		quotaCalls, resource := registerMonitoringQuotaFixture(t, server, provider, probe, 0)
		server.providerMonitoring.StartScheduler(5 * time.Minute)
		replica := newProviderMonitoringScheduler(store, server.runProviderMonitoring)
		replica.StartScheduler(5 * time.Minute)
		defer func() { _ = replica.Shutdown(context.Background()) }()

		time.Sleep(5*time.Minute + time.Second)
		synctest.Wait()
		snapshot, ok := server.cachedProviderMonitoringQuota(resource.ID, 0)
		remaining, valid := providerQuotaRemainingPercent(snapshot)
		if probe.calls.Load() != 3 || quotaCalls.Load() != 2 || !ok || !valid || remaining != 2 {
			t.Errorf("minute 5: probes=%d quota calls=%d snapshot=%v, want 3, 2, refreshed snapshot", probe.calls.Load(), quotaCalls.Load(), snapshot)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if probe.calls.Load() != 3 || quotaCalls.Load() != 2 {
			t.Errorf("after retry drained: probes=%d quota calls=%d, want 3 and 2", probe.calls.Load(), quotaCalls.Load())
		}
	})
}

func TestProviderMonitoringRetryDuringSlowQuotaRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := NewMemoryStore()
		defer func() { _ = store.Close() }()
		provider := store.AddProvider(Provider{Name: "Recovering", Type: "recovering"})
		store.AddModel(Model{Name: "solo", Modality: "chat", Status: StatusActive})
		store.AddRoute(ModelRoute{ModelName: "solo", ProviderID: provider.ID, ProviderModel: "solo"})
		server := New(store)
		defer func() { _ = server.Shutdown(context.Background()) }()
		probe := &overlappingProbe{failures: 3}
		quotaCalls, _ := registerMonitoringQuotaFixture(t, server, provider, probe, 110*time.Second)
		server.providerMonitoring.StartScheduler(5 * time.Minute)
		replica := newProviderMonitoringScheduler(store, server.runProviderMonitoring)
		replica.StartScheduler(5 * time.Minute)
		defer func() { _ = replica.Shutdown(context.Background()) }()

		time.Sleep(5*time.Minute + time.Second)
		synctest.Wait()
		if probe.calls.Load() != 3 || quotaCalls.Load() != 2 {
			t.Errorf("minute 5: probes=%d quota calls=%d, want 3 and 2", probe.calls.Load(), quotaCalls.Load())
		}
		if _, err := store.SelectRouteCandidates("solo"); !errors.Is(err, ErrProviderMissing) {
			t.Errorf("expected unavailable route after three failures, got %v", err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		routes, err := store.SelectRouteCandidates("solo")
		if probe.calls.Load() != 4 || err != nil || len(routes) != 1 {
			t.Errorf("minute 6: probes=%d routes=%d err=%v, want 4 probes and one route", probe.calls.Load(), len(routes), err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if probe.calls.Load() != 4 || quotaCalls.Load() != 2 {
			t.Errorf("after quota drained: probes=%d quota calls=%d, want 4 and 2", probe.calls.Load(), quotaCalls.Load())
		}
	})
}

func TestProviderMonitoringRetryDuringSlowSweep(t *testing.T) {
	testProviderMonitoringOverlap(t, &overlappingProbe{slowAt: 2})
}

func TestProviderMonitoringRetryAcrossSlowRetryAndSweep(t *testing.T) {
	// Fail at 0:50 and 2:50 so the 4:50 retry spans the 5:00 sweep.
	testProviderMonitoringOverlap(t, &overlappingProbe{firstDelay: 50 * time.Second, failures: 2, slowAt: 3})
}

func testProviderMonitoringOverlap(t *testing.T, slow *overlappingProbe) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		store := NewMemoryStore()
		defer func() { _ = store.Close() }()
		provider := store.AddProvider(Provider{Name: "Recovering", Type: "recovering"})
		store.AddProvider(Provider{Name: "Slow", Type: "slow"})
		store.AddProvider(Provider{Name: "Healthy", Type: "stable"})
		store.AddModel(Model{Name: "solo", Modality: "chat", Status: StatusActive})
		store.AddRoute(ModelRoute{ModelName: "solo", ProviderID: provider.ID, ProviderModel: "solo"})
		server := New(store)
		defer func() { _ = server.Shutdown(context.Background()) }()
		recovering := &overlappingProbe{failures: 3}
		healthy := &pluginHealthProbeAdapter{}
		server.adapterRegistry.Register("stable", healthy, AdapterCapabilityProbe)
		server.adapterRegistry.Register("recovering", recovering, AdapterCapabilityProbe)
		server.adapterRegistry.Register("slow", slow, AdapterCapabilityProbe)
		server.providerMonitoring.StartScheduler(5 * time.Minute)
		replica := newProviderMonitoringScheduler(store, server.runProviderMonitoring)
		replica.StartScheduler(5 * time.Minute)
		defer func() { _ = replica.Shutdown(context.Background()) }()

		time.Sleep(5*time.Minute + time.Second)
		synctest.Wait()
		if recovering.calls.Load() != 3 || slow.calls.Load() != slow.slowAt || healthy.calls != 2 {
			t.Fatalf("minute 5: recovering=%d, slow=%d, healthy=%d", recovering.calls.Load(), slow.calls.Load(), healthy.calls)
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
		if recovering.calls.Load() != 4 || slow.calls.Load() != slow.slowAt || healthy.calls != 2 {
			t.Fatalf("duplicate probe after sweep: recovering=%d, slow=%d, healthy=%d", recovering.calls.Load(), slow.calls.Load(), healthy.calls)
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
		next, err := server.providerMonitoring.runDue(context.Background(), time.Time{}, nil)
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
	run := func(context.Context) error {
		runs++
		return nil
	}
	base := time.Date(2026, time.October, 3, 12, 0, 0, 0, time.UTC)

	if err := runProviderMonitoringSweep(context.Background(), store, base, run); err != nil {
		t.Fatal(err)
	}
	if err := runProviderMonitoringSweep(context.Background(), store, base.Add(4*time.Minute), run); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("same scheduler revision ran %d times, want 1", runs)
	}
	if err := runProviderMonitoringSweep(context.Background(), store, base.Add(5*time.Minute), run); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("next scheduler revision ran %d times, want 2", runs)
	}
}

func TestProviderMonitoringSchedulerRetriesFailedRevision(t *testing.T) {
	store := NewMemoryStore()
	runs := 0
	run := func(context.Context) error {
		runs++
		if runs == 1 {
			return errors.New("transient probe failure")
		}
		return nil
	}
	now := time.Date(2026, time.October, 3, 12, 0, 0, 0, time.UTC)

	if err := runProviderMonitoringSweep(context.Background(), store, now, run); err == nil {
		t.Fatal("first scheduler run unexpectedly succeeded")
	}
	if err := runProviderMonitoringSweep(context.Background(), store, now.Add(time.Minute), run); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("failed scheduler revision ran %d times, want retry", runs)
	}
}
