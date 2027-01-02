//go:build integration

package server

import (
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
