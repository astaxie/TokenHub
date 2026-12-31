package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

func modelTemplateFixture(t *testing.T) (*GormStore, http.Handler, Provider) {
	t.Helper()
	store, app, provider := modelCreateOnlyHTTPFixture(t)
	seed := modelCatalogSeed{
		Name: "selected-model", Title: "Original", Category: "openai", Family: "example",
		Modality: "chat", ContextWindow: 8192, InputPriceUSDPer1M: 2,
		InputModalities: []string{"text"}, OutputModalities: []string{"text"},
		Capabilities: []string{"chat"}, SupportedParameters: []string{"temperature"},
	}
	other := seed
	other.Name = "other"
	data, err := yaml.Marshal(modelCatalogDocument{Version: 1, Models: []modelCatalogSeed{seed, other}})
	if err != nil {
		t.Fatal(err)
	}
	app.config.ModelCatalogFile = filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(app.config.ModelCatalogFile, data, 0o600); err != nil {
		t.Fatal(err)
	}
	store.AddModel(withExternalModelRole(Model{Name: other.Name, InputPriceUSDPer1M: 42, Status: StatusDisabled, Metadata: map[string]string{"title": "Keep"}}))
	store.AddRoute(ModelRoute{ModelName: other.Name, ProviderID: provider.ID, ProviderModel: seed.Name})
	return store, app.Handler(), provider
}

func TestAdminDeleteModelRestoresOnlyMatchingTemplate(t *testing.T) {
	store, app, provider := modelTemplateFixture(t)
	before, routes := store.ListModels(), store.ListRoutes()
	publish := func() {
		t.Helper()
		resp := methodRoutingJSONRequest(t, app, http.MethodPost, "/api/admin/models", map[string]any{
			"create_only": true, "name": "selected-model", "modality": "chat",
			"metadata": map[string]string{"title": "Modified", "custom": "remove"},
			"routes":   []ModelRoute{{ProviderID: provider.ID, ProviderModel: "selected-model", Weight: 100, Status: StatusActive}},
		}, modelCreateOnlyAdminToken)
		if resp.Code != http.StatusCreated || len(store.ListRoutes()) != 2 {
			t.Fatalf("publish: %d %s", resp.Code, resp.Body)
		}
	}
	publish()
	deleted := methodRoutingRequest(app, http.MethodDelete, "/api/admin/models/selected-model", modelCreateOnlyAdminToken)
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", deleted.Code, deleted.Body)
	}
	models := store.ListModels()
	model, ok := modelByNameForTest(models, "selected-model")
	if !ok || model.Metadata["source"] != "tokenhub-standard-catalog" || model.Metadata[modelDirectoryRoleKey] != "" ||
		model.InputPriceUSDPer1M != 2 || model.Metadata["title"] != "Original" || model.Metadata["custom"] != "" || model.ContextWindow != 8192 {
		t.Fatalf("expected the original template, got %+v", model)
	}
	if !reflect.DeepEqual(routes, store.ListRoutes()) || !reflect.DeepEqual(before[0], models[0]) {
		t.Fatal("unrelated model or routes changed")
	}
	publish()
}

func TestAdminRestoreMissingTemplatesSkipsExistingAndCustomModels(t *testing.T) {
	store, app, provider := modelTemplateFixture(t)
	before, routes := store.ListModels(), store.ListRoutes()
	store.AddModel(withExternalModelRole(Model{Name: "custom"}))
	store.AddRoute(ModelRoute{ModelName: "custom", ProviderID: provider.ID, ProviderModel: "selected-model"})
	deleted := methodRoutingRequest(app, http.MethodDelete, "/api/admin/models/custom", modelCreateOnlyAdminToken)
	if deleted.Code != http.StatusNoContent || !reflect.DeepEqual(before, store.ListModels()) || !reflect.DeepEqual(routes, store.ListRoutes()) {
		t.Fatal("custom model and its routes should be removed")
	}
	const path = "/api/admin/models/restore-defaults/missing"
	for _, want := range []int{1, 0} {
		resp := methodRoutingJSONRequest(t, app, http.MethodPost, path, map[string]any{}, modelCreateOnlyAdminToken)
		var result struct{ Restored int }
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &result) != nil || result.Restored != want {
			t.Fatalf("expected %d restored: %d %s", want, resp.Code, resp.Body)
		}
		models := store.ListModels()
		if len(models) != 2 || models[1].Name != "selected-model" || models[1].Metadata[modelDirectoryRoleKey] != "" ||
			!reflect.DeepEqual(before[0], models[0]) || !reflect.DeepEqual(routes, store.ListRoutes()) {
			t.Fatal("backfill must insert only the missing reference without publishing it")
		}
	}
}

func TestDeleteModelRollsBackFailedTemplateRestore(t *testing.T) {
	store, _, _ := modelTemplateFixture(t)
	models, routes := store.ListModels(), store.ListRoutes()
	invalid := Model{Name: "other", Metadata: map[string]string{modelPricingModeKey: "invalid"}}
	if err := store.DeleteModelWithTemplate("other", &invalid); err == nil {
		t.Fatal("expected template validation to fail")
	}
	if !reflect.DeepEqual(models, store.ListModels()) || !reflect.DeepEqual(routes, store.ListRoutes()) {
		t.Fatal("failed restoration must roll back the model and route deletion")
	}
}
