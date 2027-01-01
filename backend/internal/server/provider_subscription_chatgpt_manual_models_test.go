package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestChatGPTManualAccountModelCatalogAndResponses(t *testing.T) {
	const manual = "gpt-manual"
	fixture, _ := chatGPTSubscriptionFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			_, _ = fmt.Fprint(w, `{"models":[{"slug":"gpt-public","visibility":"list"},{"slug":"gpt-hidden","visibility":"hidden"}]}`)
		case "/responses":
			var req ResponsesRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != manual {
				t.Errorf("upstream model = %q, error = %v", req.Model, err)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"OK\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-manual\",\"model\":\"gpt-manual\",\"output\":[],\"usage\":{\"input_tokens\":2,\"output_tokens\":1}}}\n\n")
		default:
			t.Errorf("unexpected upstream request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	store := NewMemoryStore()
	server := New(store)
	t.Cleanup(func() { _ = server.Shutdown(context.Background()) })
	adapter, ok := resolveTypedAdapter[*ChatGPTSubscriptionAdapter](server.adapterRegistry, ProviderChatGPTSubscription)
	if !ok {
		t.Fatal("ChatGPT adapter missing")
	}
	*adapter = *fixture
	provider := store.AddProvider(Provider{Name: "ChatGPT fixture", Type: ProviderChatGPTSubscription, Status: StatusActive, Healthy: true})
	resource, err := store.AddProviderResource(ProviderResource{
		ID: "account", ProviderID: provider.ID, Name: "Fixture account", ResourceType: ProviderResourceChatGPTSubscription,
		Status: StatusActive, Healthy: true, Credentials: &ProviderResourceCredentials{AccessToken: "fixture-access"},
	})
	if err != nil {
		t.Fatal(err)
	}
	project := store.CreateProject(Project{Name: "Manual Model Project"})
	_, secret, err := store.CreateAPIKey(project.ID, APIKey{Name: "Fixture key", Status: StatusActive}, "thk_manual_account_model")
	if err != nil {
		t.Fatal(err)
	}
	store.AddModel(Model{Name: manual, Modality: "chat", Status: StatusActive})
	store.AddRoute(ModelRoute{ModelName: manual, ProviderID: provider.ID, ProviderResourceID: resource.ID, ProviderModel: manual})
	handler := server.Handler()
	catalog := func(want ...string) {
		t.Helper()
		resp := doJSON(t, handler, http.MethodGet, "/api/admin/provider-catalog/chatgpt-subscription?resource_id="+resource.ID, nil, "")
		var doc struct{ Data ProviderCatalogEntry }
		if err := json.Unmarshal([]byte(resp.Body), &doc); resp.Code != http.StatusOK || err != nil || doc.Data.ModelsCount != len(want) || len(doc.Data.Models) != len(want) {
			t.Fatalf("account catalog = %d %s", resp.Code, resp.Body)
		}
		for i, model := range doc.Data.Models {
			if model.ID != want[i] {
				t.Fatalf("model %d = %q, want %q", i, model.ID, want[i])
			}
		}
	}
	call := func(code int, marker string) {
		t.Helper()
		resp := doJSON(t, handler, http.MethodPost, "/v1/responses", ResponsesRequest{Model: manual, Input: "ping"}, secret)
		if resp.Code != code || !strings.Contains(resp.Body, marker) {
			t.Fatalf("responses = %d %s, want %d and %q", resp.Code, resp.Body, code, marker)
		}
	}
	patch := func(payload map[string]any) {
		t.Helper()
		resp := doJSON(t, handler, http.MethodPatch, "/api/admin/provider-resources/"+resource.ID, payload, "")
		if resp.Code != http.StatusOK {
			t.Fatalf("provider resource patch = %d %s", resp.Code, resp.Body)
		}
	}
	catalog("gpt-public")
	call(http.StatusServiceUnavailable, "provider_resource_model_unavailable")
	patch(map[string]any{"healthy": true, "options": map[string]string{chatGPTAccountManualModelsOption: manual + ", gpt-public, *, " + manual}})
	catalog("gpt-public", manual)
	call(http.StatusOK, "resp-manual")
	patch(map[string]any{"healthy": true, "options": map[string]string{}})
	catalog("gpt-public", manual)
	patch(map[string]any{"healthy": true, "options": map[string]string{chatGPTAccountManualModelsOption: ""}})
	catalog("gpt-public")
	call(http.StatusServiceUnavailable, "provider_resource_model_unavailable")
	patch(map[string]any{"healthy": true, "options": map[string]string{chatGPTAccountManualModelsOption: manual}})
	catalog("gpt-public", manual)
	patch(map[string]any{"credentials": map[string]any{"replace": true, "access_token": "replacement-access"}})
	catalog("gpt-public")
	call(http.StatusServiceUnavailable, "provider_resource_model_unavailable")
}

func TestChatGPTManualAccountModelIDs(t *testing.T) {
	maxID := strings.Repeat("a", 128)
	for _, scenario := range []struct {
		name     string
		resource *ProviderResource
		want     []string
	}{
		{name: "missing resource"},
		{name: "no options", resource: &ProviderResource{ResourceType: ProviderResourceChatGPTSubscription}},
		{name: "other account type", resource: &ProviderResource{ResourceType: ProviderResourceOpenAISubscription, Options: map[string]string{chatGPTAccountManualModelsOption: "gpt-manual"}}},
		{name: "trim deduplicate and validate", resource: &ProviderResource{ResourceType: ProviderResourceChatGPTSubscription, Options: map[string]string{chatGPTAccountManualModelsOption: " gpt-manual, gpt-manual, ,*,../model,model name,model/path,_leading,model\nname,gpt-test:variant_1," + maxID + "," + maxID + "a"}}, want: []string{"gpt-manual", "gpt-test:variant_1", maxID}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			if got := chatGPTAccountManualModels(scenario.resource); !slices.Equal(got, scenario.want) {
				t.Fatalf("manual models = %q, want %q", got, scenario.want)
			}
		})
	}
}

func TestChatGPTManualAccountModelRoutingIsScoped(t *testing.T) {
	server := New(NewMemoryStore())
	t.Cleanup(func() { _ = server.Shutdown(context.Background()) })
	resource := func(id, resourceType, manual string) *ProviderResource {
		return &ProviderResource{ID: id, ResourceType: resourceType, Options: map[string]string{
			providerResourceSupportedModelsOption: `["gpt-public"]`,
			chatGPTAccountManualModelsOption:      manual,
		}}
	}
	routes := []RouteSelection{
		{Provider: Provider{Type: ProviderChatGPTSubscription}, Resource: resource("configured", ProviderResourceChatGPTSubscription, "gpt-manual"), ProviderModel: "gpt-manual"},
		{Provider: Provider{Type: ProviderChatGPTSubscription}, Resource: resource("unconfigured", ProviderResourceChatGPTSubscription, ""), ProviderModel: "gpt-manual"},
		{Provider: Provider{Type: ProviderOpenAICodex}, Resource: resource("codex", ProviderResourceOpenAISubscription, "gpt-manual"), ProviderModel: "gpt-manual"},
	}
	filtered, err := server.filterProviderAccountRoutesByModel("public-alias", routes)
	if err != nil || len(filtered) != 1 || filtered[0].Resource.ID != "configured" {
		t.Fatalf("manual route selection = %#v, error = %v", filtered, err)
	}
	if _, err := server.filterProviderAccountRoutesByModel("public-alias", routes[1:]); AsHTTPError(err).Code != "provider_resource_model_unavailable" {
		t.Fatalf("unconfigured routes error = %v", err)
	}
}
