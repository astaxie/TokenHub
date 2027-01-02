package server

import (
	"net/http"
	"testing"
)

func autoMonitorForTest(store Store, id string) (AdminResource, bool) {
	for _, item := range store.ListResources("monitors") {
		if item.ID == id {
			return item, true
		}
	}
	return AdminResource{}, false
}

func TestAutoMonitorRemovedWhenPublishedCatalogModelIsDeleted(t *testing.T) {
	store, app, provider := modelTemplateFixture(t)
	resp := methodRoutingJSONRequest(t, app, http.MethodPost, "/api/admin/models", map[string]any{
		"create_only": true, "name": "selected-model", "modality": "chat",
		"routes": []ModelRoute{{ProviderID: provider.ID, ProviderModel: "selected-model", Weight: 100, Status: StatusActive}},
	}, modelCreateOnlyAdminToken)
	if resp.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", resp.Code, resp.Body)
	}
	listMonitors := func() {
		t.Helper()
		if resp := methodRoutingRequest(app, http.MethodGet, "/api/admin/resources/monitors", modelCreateOnlyAdminToken); resp.Code != http.StatusOK {
			t.Fatalf("monitor list: %d %s", resp.Code, resp.Body)
		}
	}
	listMonitors()
	deletedID, keptID := autoMonitorID("model", "selected-model"), autoMonitorID("model", "other")
	for _, id := range []string{deletedID, keptID} {
		if _, ok := autoMonitorForTest(store, id); !ok {
			t.Fatalf("auto monitor %s was not created", id)
		}
	}

	// "other" stays published (external role) but loses its only route.
	for _, route := range store.ListRoutes() {
		if route.ModelName == "other" {
			if err := store.DeleteRoute(route.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if resp := methodRoutingRequest(app, http.MethodDelete, "/api/admin/models/selected-model", modelCreateOnlyAdminToken); resp.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", resp.Code, resp.Body)
	}
	if model, ok := modelByNameForTest(store.ListModels(), "selected-model"); !ok || model.Metadata["source"] != "tokenhub-standard-catalog" {
		t.Fatalf("expected the restored reference row, got %+v", model)
	}
	listMonitors()
	if monitor, ok := autoMonitorForTest(store, deletedID); ok {
		t.Fatalf("monitor of the deleted publication kept: %+v", monitor.Fields)
	}
	if _, ok := autoMonitorForTest(store, keptID); !ok {
		t.Fatal("monitor of a published model without active routes was removed")
	}
}

type monitorEditedDuringRefreshStore struct {
	Store
	edit func()
}

func (store *monitorEditedDuringRefreshStore) ListMonitorTargets() (MonitorTargets, error) {
	if store.edit != nil {
		store.edit()
		store.edit = nil
	}
	return store.Store.ListMonitorTargets()
}

func TestAutoMonitorCleanupKeepsMonitorEditedAfterSnapshot(t *testing.T) {
	base := NewMemoryStore()
	if err := BootstrapBaseData(base); err != nil {
		t.Fatal(err)
	}
	provider := base.AddProvider(Provider{
		ID:       "prv_edited_monitor",
		Name:     "Edited Monitor Provider",
		Type:     ProviderMock,
		Status:   StatusActive,
		Healthy:  true,
		Priority: 1,
	})
	store := &monitorEditedDuringRefreshStore{Store: base}
	app := New(store).Handler()
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/resources/monitors", nil, ""); resp.Code != http.StatusOK {
		t.Fatalf("default monitor list failed: %d %s", resp.Code, resp.Body)
	}
	monitorID := autoMonitorID("provider", provider.ID)
	if _, ok := autoMonitorForTest(base, monitorID); !ok {
		t.Fatalf("auto monitor %s was not created", monitorID)
	}
	if err := base.DeleteProvider(provider.ID); err != nil {
		t.Fatal(err)
	}

	// The refresh has already read the monitor list when the administrator
	// turns the stale auto monitor into a manual one.
	store.edit = func() {
		_, err := base.UpdateResource("monitors", monitorID, AdminResource{
			Name:   "Manual provider monitor",
			Status: StatusActive,
			Fields: map[string]any{"target_type": "provider", "provider_id": provider.ID, "interval_seconds": 600},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/resources/monitors", nil, ""); resp.Code != http.StatusOK {
		t.Fatalf("monitor list after delete failed: %d %s", resp.Code, resp.Body)
	}
	if store.edit != nil {
		t.Fatal("the edit between snapshot and cleanup was not exercised")
	}
	monitor, ok := autoMonitorForTest(base, monitorID)
	if !ok {
		t.Fatal("manual monitor saved after the snapshot was deleted")
	}
	if monitor.Name != "Manual provider monitor" || stringifyValueForTest(monitor.Fields["managed_by"]) != "" {
		t.Fatalf("manual monitor changed: name=%s fields=%+v", monitor.Name, monitor.Fields)
	}
}

func TestAutoMonitorCleanupKeepsMonitorRetargetedToLiveProvider(t *testing.T) {
	store := NewMemoryStore()
	if err := BootstrapBaseData(store); err != nil {
		t.Fatal(err)
	}
	addProvider := func(id string) Provider {
		return store.AddProvider(Provider{ID: id, Name: id, Type: ProviderMock, Status: StatusActive, Healthy: true, Priority: 1})
	}
	deleted, live := addProvider("prv_retarget_deleted"), addProvider("prv_retarget_live")
	app := New(store).Handler()
	listMonitors := func() {
		t.Helper()
		if resp := doJSON(t, app, http.MethodGet, "/api/admin/resources/monitors", nil, ""); resp.Code != http.StatusOK {
			t.Fatalf("monitor list failed: %d %s", resp.Code, resp.Body)
		}
	}
	listMonitors()
	monitorID := autoMonitorID("provider", deleted.ID)
	monitor, ok := autoMonitorForTest(store, monitorID)
	if !ok {
		t.Fatalf("auto monitor %s was not created", monitorID)
	}

	// An API client moves the monitor to the live provider and keeps the
	// original managed_by and auto_key.
	fields := map[string]any{}
	for key, value := range monitor.Fields {
		fields[key] = value
	}
	fields["provider_id"] = live.ID
	fields["interval_seconds"] = 1234
	if resp := doJSON(t, app, http.MethodPatch, "/api/admin/resources/monitors/"+monitorID, map[string]any{"name": monitor.Name, "status": monitor.Status, "fields": fields}, ""); resp.Code != http.StatusOK {
		t.Fatalf("retarget failed: %d %s", resp.Code, resp.Body)
	}
	if err := store.DeleteProvider(deleted.ID); err != nil {
		t.Fatal(err)
	}
	listMonitors()
	monitor, ok = autoMonitorForTest(store, monitorID)
	if !ok {
		t.Fatal("monitor retargeted to a live provider was deleted")
	}
	if key := monitorTargetKey(monitor.Fields); key != "provider:"+live.ID || float64Field(monitor.Fields, "interval_seconds") != 1234 {
		t.Fatalf("retargeted monitor lost its settings: %+v", monitor.Fields)
	}
}

type targetRestoredDuringRefreshStore struct {
	Store
	restore func()
}

func (store *targetRestoredDuringRefreshStore) ListMonitorTargets() (MonitorTargets, error) {
	targets, err := store.Store.ListMonitorTargets()
	if store.restore != nil {
		store.restore()
		store.restore = nil
	}
	return targets, err
}

func TestAutoMonitorCleanupKeepsMonitorOfTargetRestoredAfterSnapshot(t *testing.T) {
	base := NewMemoryStore()
	if err := BootstrapBaseData(base); err != nil {
		t.Fatal(err)
	}
	provider := Provider{ID: "prv_restored", Name: "Restored Provider", Type: ProviderMock, Status: StatusActive, Healthy: true, Priority: 1}
	base.AddProvider(provider)
	model := Model{Name: "restored-model", Modality: "chat", Status: StatusActive}
	base.AddModel(model)
	route := ModelRoute{ModelName: model.Name, ProviderID: provider.ID, ProviderModel: model.Name, Weight: 100, Status: StatusActive}
	base.AddRoute(route)
	store := &targetRestoredDuringRefreshStore{Store: base}
	app := New(store).Handler()
	listMonitors := func() {
		t.Helper()
		if resp := doJSON(t, app, http.MethodGet, "/api/admin/resources/monitors", nil, ""); resp.Code != http.StatusOK {
			t.Fatalf("monitor list failed: %d %s", resp.Code, resp.Body)
		}
	}
	listMonitors()
	monitorID := autoMonitorID("model", model.Name)
	monitor, ok := autoMonitorForTest(base, monitorID)
	if !ok {
		t.Fatalf("auto monitor %s was not created", monitorID)
	}
	monitor.Fields["interval_seconds"] = 1234
	if _, err := base.UpdateResource("monitors", monitorID, AdminResource{Name: monitor.Name, Status: monitor.Status, Fields: monitor.Fields}); err != nil {
		t.Fatal(err)
	}
	if err := base.DeleteModelWithTemplate(model.Name, nil); err != nil {
		t.Fatal(err)
	}

	// The model is published again right after the refresh read its targets.
	store.restore = func() {
		base.AddModel(model)
		base.AddRoute(route)
	}
	listMonitors()
	if store.restore != nil {
		t.Fatal("the restore between snapshot and cleanup was not exercised")
	}
	monitor, ok = autoMonitorForTest(base, monitorID)
	if !ok {
		t.Fatal("monitor of the restored model was deleted")
	}
	if interval := float64Field(monitor.Fields, "interval_seconds"); interval != 1234 {
		t.Fatalf("monitor of the restored model lost its settings: %+v", monitor.Fields)
	}
}
