package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
)

const aiapiNetworkCatalogFile = "../../../data/provider-catalog.json"

func TestAIAPINetworkCatalogDeclaresChatRequestControls(t *testing.T) {
	entries, err := loadLocalProviderCatalog(aiapiNetworkCatalogFile)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(entries, func(entry ProviderCatalogEntry) bool { return entry.ID == "aiapi-network" })
	if index < 0 {
		t.Fatal("aiapi-network catalog entry missing")
	}
	entry := entries[index]
	if entry.Type != ProviderOpenAICompatible || entry.BaseURL != "https://api.aiapi.network/v1" {
		t.Fatalf("aiapi-network connection = %s %s", entry.Type, entry.BaseURL)
	}
	if len(entry.Models) == 0 {
		t.Fatal("aiapi-network catalog models missing")
	}
	for _, model := range entry.Models {
		for _, parameter := range []string{"max_tokens", "temperature", "top_p", "stop", "seed", "tools", "tool_choice", "response_format"} {
			if !slices.Contains(model.SupportedParameters, parameter) {
				t.Errorf("%s parameters = %v, want %s", model.ID, model.SupportedParameters, parameter)
			}
		}
	}
}

func TestAIAPINetworkModelsRequirePriceConfirmationBeforePublication(t *testing.T) {
	store, app := newAIAPINetworkCatalogServer(t)
	modelIDs := []string{"deepseek-v4.1-flash", "glm-5.3-flash"}
	const providerID = "aiapi-network-publication"
	response := methodRoutingJSONRequest(t, app.Handler(), http.MethodPost, "/api/admin/providers", map[string]any{
		"id": providerID, "catalog_id": "aiapi-network", "selected_models": modelIDs,
		"api_key": "synthetic-key", "healthy": true,
	}, "dev_admin_token")
	if response.Code != http.StatusCreated {
		t.Fatalf("import inventory: %d %s", response.Code, response.Body)
	}
	inventory := map[string]ProviderModel{}
	for _, model := range store.ListProviderModels() {
		if model.ProviderID == providerID {
			inventory[model.UpstreamModel] = model
		}
	}
	for _, modelID := range modelIDs {
		t.Run(modelID, func(t *testing.T) {
			model, ok := inventory[modelID]
			if !ok {
				t.Fatal("model was not imported")
			}
			payload := map[string]any{
				"create_only": true, "name": modelID, "modality": "chat",
				"routes": []ModelRoute{{ProviderID: providerID, ProviderModel: modelID, Weight: 100, Status: StatusActive}},
			}
			before := len(store.ListRoutes())
			response := methodRoutingJSONRequest(t, app.Handler(), http.MethodPost, "/api/admin/models", payload, "dev_admin_token")
			assertJSONError(t, response, http.StatusBadRequest, "provider_model_price_required")
			if got := len(store.ListRoutes()); got != before {
				t.Fatalf("rejected publication changed the route count from %d to %d", before, got)
			}

			metadata := cloneStringMap(model.Metadata)
			metadata["pricing_status"] = "configured"
			response = methodRoutingJSONRequest(t, app.Handler(), http.MethodPatch, "/api/admin/provider-models/"+model.ID, map[string]any{
				"input_price_usd_per_1m": 2, "output_price_usd_per_1m": 10, "metadata": metadata,
			}, "dev_admin_token")
			if response.Code != http.StatusOK {
				t.Fatalf("confirm costs: %d %s", response.Code, response.Body)
			}
			response = methodRoutingJSONRequest(t, app.Handler(), http.MethodPost, "/api/admin/models", payload, "dev_admin_token")
			if response.Code != http.StatusCreated {
				t.Fatalf("publish after confirming costs: %d %s", response.Code, response.Body)
			}
		})
	}
}

func TestAIAPINetworkModelsSurviveRefreshWithoutUpstreamEntry(t *testing.T) {
	content, err := os.ReadFile(aiapiNetworkCatalogFile)
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		Providers map[string]json.RawMessage `json:"providers"`
	}
	if err := json.Unmarshal(content, &catalog); err != nil {
		t.Fatal(err)
	}
	delete(catalog.Providers, "aiapi-network")
	upstreamCatalog, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(upstreamCatalog)
	}))
	t.Cleanup(upstream.Close)

	_, app := newAIAPINetworkCatalogServer(t)
	app.providerCatalog.upstreamURL = upstream.URL
	app.providerCatalog.upstreamClient = upstream.Client()
	assertModels := func(stage string) {
		t.Helper()
		response := methodRoutingRequest(app.Handler(), http.MethodGet, "/api/admin/provider-catalog/aiapi-network", "dev_admin_token")
		if response.Code != http.StatusOK {
			t.Fatalf("%s: read catalog: %d %s", stage, response.Code, response.Body)
		}
		var payload struct {
			Data ProviderCatalogEntry `json:"data"`
		}
		if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(payload.Data.Models))
		for _, model := range payload.Data.Models {
			ids = append(ids, model.ID)
		}
		slices.Sort(ids)
		if payload.Data.ModelsCount != 2 || !slices.Equal(ids, []string{"deepseek-v4.1-flash", "glm-5.3-flash"}) {
			t.Fatalf("%s: models_count=%d models=%v", stage, payload.Data.ModelsCount, ids)
		}
	}
	assertModels("before refresh")
	if _, source, err := app.providerCatalog.ForceReload(context.Background()); err != nil || source != providerCatalogUpstreamSource {
		t.Fatalf("refresh source = %q, error = %v", source, err)
	}
	assertModels("after refresh")
}

func newAIAPINetworkCatalogServer(t *testing.T) (*GormStore, *Server) {
	t.Helper()
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{AdminToken: "dev_admin_token", ProviderCatalogFile: aiapiNetworkCatalogFile})
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	if _, err := app.InitializeProviderCatalog(context.Background()); err != nil {
		t.Fatal(err)
	}
	return store, app
}
