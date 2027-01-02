//go:build integration

package server

import (
	"net/http"
	"testing"

	"gorm.io/gorm"
)

// TestPostgresAutoMonitorCleanupSeesTargetRestoredByAnotherInstance commits the
// target from a second instance right before the first one runs its DELETE.
func TestPostgresAutoMonitorCleanupSeesTargetRestoredByAnotherInstance(t *testing.T) {
	admin, pgURL := openPostgresAdmin(t)
	dsn, err := withSearchPath(pgURL, createPostgresSchema(t, admin, "tokenhub_pg_monitor_cleanup_"))
	if err != nil {
		t.Fatal(err)
	}
	openStore := func() *GormStore {
		t.Helper()
		store, err := NewStoreWithDialect(dsn, Config{Environment: "test"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store
	}
	cleaning, other := openStore(), openStore()
	other.AddProvider(Provider{ID: "prv_base", Name: "Base", Type: ProviderMock, Status: StatusActive, Healthy: true})

	var restore func()
	if err := cleaning.db.Callback().Delete().Before("gorm:delete").Register("test:restore_target", func(*gorm.DB) {
		if restore != nil {
			restore()
			restore = nil
		}
	}); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name    string
		fields  map[string]any
		restore func()
		deleted bool
	}{
		{"provider", map[string]any{"auto_key": "provider:prv_back", "target_type": "provider", "provider_id": "prv_back"}, func() {
			other.AddProvider(Provider{ID: "prv_back", Name: "Back", Type: ProviderMock, Status: StatusActive, Healthy: true})
		}, false},
		{"resource", map[string]any{"auto_key": "resource:res_back", "target_type": "resource", "provider_resource_id": "res_back"}, func() {
			if _, err := other.AddProviderResource(ProviderResource{ID: "res_back", ProviderID: "prv_base", Name: "Back", Status: StatusActive}); err != nil {
				t.Error(err)
			}
		}, false},
		{"published model", map[string]any{"auto_key": "model:model-back", "target_type": "model", "model": "model-back"}, func() {
			other.AddModel(Model{Name: "model-back", Modality: "chat", Status: StatusActive})
		}, false},
		{"route", map[string]any{"auto_key": "model:route-back", "target_type": "model", "model": "route-back"}, func() {
			other.AddRoute(ModelRoute{ModelName: "route-back", ProviderID: "prv_base", ProviderModel: "route-back", Status: StatusActive})
		}, false},
		{"catalog reference", map[string]any{"auto_key": "model:model-reference", "target_type": "model", "model": "model-reference"}, func() {
			other.AddModel(Model{Name: "model-reference", Modality: "chat", Status: StatusActive, Metadata: map[string]string{"source": "tokenhub-standard-catalog"}})
		}, true},
		{"still gone", map[string]any{"auto_key": "provider:prv_gone", "target_type": "provider", "provider_id": "prv_gone"}, func() {}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.fields["managed_by"] = "tokenhub_auto"
			test.fields["interval_seconds"] = 1234
			created := cleaning.CreateResource("monitors", AdminResource{Name: test.name, Status: StatusActive, Fields: test.fields})
			observed, ok := autoMonitorForTest(cleaning, created.ID)
			if !ok {
				t.Fatal("monitor was not created")
			}
			restore = test.restore
			deleted, err := cleaning.DeleteAutoMonitorIfUnchanged(observed)
			if err != nil {
				t.Fatal(err)
			}
			if restore != nil {
				t.Fatal("the DELETE did not run")
			}
			_, kept := autoMonitorForTest(cleaning, created.ID)
			if deleted != test.deleted || kept == test.deleted {
				t.Fatalf("deleted=%v kept=%v, want deleted=%v", deleted, kept, test.deleted)
			}
		})
	}
}

// TestPostgresMonitorRunDoesNotRestoreMonitorDeletedByAnotherInstance deletes the monitor
// from a second instance after RunMonitor read it and before it saves the result.
func TestPostgresMonitorRunDoesNotRestoreMonitorDeletedByAnotherInstance(t *testing.T) {
	admin, pgURL := openPostgresAdmin(t)
	dsn, err := withSearchPath(pgURL, createPostgresSchema(t, admin, "tokenhub_pg_monitor_run_"))
	if err != nil {
		t.Fatal(err)
	}
	openStore := func() *GormStore {
		t.Helper()
		store, err := NewStoreWithDialect(dsn, Config{Environment: "test"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store
	}
	running, cleaning := openStore(), openStore()
	monitor := running.CreateResource("monitors", AdminResource{Name: "Gone", Status: StatusActive, Fields: map[string]any{
		"managed_by": "tokenhub_auto", "auto_key": "model:gone-model", "target_type": "model", "model": "gone-model",
	}})
	observed, ok := autoMonitorForTest(cleaning, monitor.ID)
	if !ok {
		t.Fatal("monitor was not created")
	}
	cleaned := false
	if err := running.db.Callback().Update().Before("gorm:update").Register("test:clean_monitor", func(*gorm.DB) {
		if cleaned {
			return
		}
		cleaned = true
		if deleted, err := cleaning.DeleteAutoMonitorIfUnchanged(observed); err != nil || !deleted {
			t.Errorf("cleanup: deleted=%v err=%v", deleted, err)
		}
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := running.RunMonitor(monitor.ID); err == nil || AsHTTPError(err).Status != http.StatusNotFound {
		t.Fatalf("expected monitor_not_found, got %v", err)
	}
	if !cleaned {
		t.Fatal("the cleanup between read and save was not exercised")
	}
	if _, ok := autoMonitorForTest(running, monitor.ID); ok {
		t.Fatal("the run restored the deleted monitor")
	}
	var alerts int64
	if err := running.db.Model(&AlertEvent{}).Where("scope_id = ?", monitor.ID).Count(&alerts).Error; err != nil || alerts != 0 {
		t.Fatalf("alerts=%d err=%v, want none for the deleted monitor", alerts, err)
	}
}

// TestPostgresMonitorRunDoesNotOverwriteRecreatedMonitor deletes the monitor and
// recreates it under the same ID from a second instance after RunMonitor read it
// and before it saves the result.
func TestPostgresMonitorRunDoesNotOverwriteRecreatedMonitor(t *testing.T) {
	admin, pgURL := openPostgresAdmin(t)
	dsn, err := withSearchPath(pgURL, createPostgresSchema(t, admin, "tokenhub_pg_monitor_recreate_"))
	if err != nil {
		t.Fatal(err)
	}
	openStore := func() *GormStore {
		t.Helper()
		store, err := NewStoreWithDialect(dsn, Config{Environment: "test"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store
	}
	running, other := openStore(), openStore()
	fields := func(interval int) map[string]any {
		return map[string]any{
			"managed_by": "tokenhub_auto", "auto_key": "model:back-model", "target_type": "model", "model": "back-model",
			"interval_seconds": interval,
		}
	}
	monitorID := autoMonitorID("model", "back-model")
	running.CreateResource("monitors", AdminResource{ID: monitorID, Name: "Back", Status: StatusActive, Fields: fields(60)})
	observed, ok := autoMonitorForTest(other, monitorID)
	if !ok {
		t.Fatal("monitor was not created")
	}
	recreated := false
	if err := running.db.Callback().Update().Before("gorm:update").Register("test:recreate_monitor", func(*gorm.DB) {
		if recreated {
			return
		}
		recreated = true
		if deleted, err := other.DeleteAutoMonitorIfUnchanged(observed); err != nil || !deleted {
			t.Errorf("cleanup: deleted=%v err=%v", deleted, err)
		}
		other.AddProvider(Provider{ID: "prv_back", Name: "Back", Type: ProviderMock, Status: StatusActive, Healthy: true})
		other.AddRoute(ModelRoute{ModelName: "back-model", ProviderID: "prv_back", ProviderModel: "back-model", Status: StatusActive})
		other.CreateResource("monitors", AdminResource{ID: monitorID, Name: "Back", Status: StatusActive, Fields: fields(1234)})
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := running.RunMonitor(monitorID); err == nil || AsHTTPError(err).Status != http.StatusConflict {
		t.Fatalf("expected monitor_changed, got %v", err)
	}
	if !recreated {
		t.Fatal("the recreation between read and save was not exercised")
	}
	current, ok := autoMonitorForTest(running, monitorID)
	if !ok {
		t.Fatal("the recreated monitor is gone")
	}
	if _, ran := current.Fields["last_status"]; ran || int64Field(current.Fields, "interval_seconds") != 1234 {
		t.Fatalf("the old run overwrote the recreated monitor: %v", current.Fields)
	}
	var alerts int64
	if err := running.db.Model(&AlertEvent{}).Where("scope_id = ?", monitorID).Count(&alerts).Error; err != nil || alerts != 0 {
		t.Fatalf("alerts=%d err=%v, want no stale alert", alerts, err)
	}
}
