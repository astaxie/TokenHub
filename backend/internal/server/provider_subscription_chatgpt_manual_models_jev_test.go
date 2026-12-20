package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
)

func TestChatGPTManualModelImportJevAdmission(t *testing.T) {
	adapter, upstream := chatGPTSubscriptionFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("Unexpected upstream path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprint(w, `{"models":[{"slug":"discovered-model","context_window":65536,"supported_reasoning_levels":[{"effort":"high"}]}]}`)
	})
	catalog, _, err := adapter.ResourceModels(context.Background(), upstream, ProviderResource{ID: "account"}, "")
	if err != nil || len(catalog.Models) != 1 {
		t.Fatalf("Discovery failed: catalog=%+v error=%v", catalog, err)
	}
	baseline := catalog.Models[0]
	store := NewMemoryStore()
	server := New(store)
	t.Cleanup(func() { _ = server.Shutdown(context.Background()) })
	provider := store.AddProvider(Provider{Name: "Manual model fixture", Type: ProviderChatGPTSubscription, Status: StatusActive, Healthy: true})
	resource, err := store.AddProviderResource(ProviderResource{
		ProviderID: provider.ID, Name: "Manual model account", ResourceType: ProviderResourceChatGPTSubscription,
		Credentials: &ProviderResourceCredentials{AccessToken: "synthetic-access"},
		Options:     map[string]string{chatGPTAccountManualModelsOption: "manual-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	catalog = server.withChatGPTAccountManualModels(resource.ID, catalog)
	if len(catalog.Models) != 2 || catalog.Models[1].ID != "manual-model" {
		t.Fatalf("Manual catalog entry missing: %+v", catalog.Models)
	}
	result, err := server.importProviderModels(ProviderModelImportRequest{ProviderID: provider.ID, Models: catalog.Models[1:]})
	if err != nil || result.ImportedModels != 1 {
		t.Fatalf("Import failed: result=%+v error=%v", result, err)
	}
	models := store.ListProviderModels()
	if len(models) != 1 {
		t.Fatalf("Expected one persisted model, got %d", len(models))
	}
	model := models[0]
	if model.ContextWindow != 0 || model.InputPriceUSDPer1M != 0 || model.OutputPriceUSDPer1M != 0 ||
		model.Metadata["reasoning_effort_options"] != "" || model.Metadata["supported_reasoning_levels"] != "" {
		t.Fatalf("Manual model inferred model-specific declarations: %+v", model)
	}
	for _, scenario := range []struct {
		name, endpoint, body, rejectedParameter string
	}{
		{"Chat tools and reasoning", "chat", `{"model":"manual-model","messages":[{"role":"user","content":"Look up the value"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],"tool_choice":"auto","parallel_tool_calls":false,"reasoning_effort":"low"}`, ""},
		{"Responses tools and reasoning", "responses", `{"model":"manual-model","input":"Look up the value","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}],"tool_choice":"auto","parallel_tool_calls":false,"reasoning":{"effort":"low"}}`, ""},
		{"Chat sampling remains undeclared", "chat", `{"model":"manual-model","messages":[],"temperature":0.5}`, "temperature"},
		{"Responses sampling remains undeclared", "responses", `{"model":"manual-model","input":"Hello","temperature":0.5}`, "temperature"},
		{"Responses output limit remains undeclared", "responses", `{"model":"manual-model","input":"Hello","max_output_tokens":100}`, "max_output_tokens"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var compatibility jevCompatibility
			if scenario.endpoint == "chat" {
				var request ChatCompletionRequest
				if err := json.Unmarshal([]byte(scenario.body), &request); err != nil {
					t.Fatal(err)
				}
				compatibility = jevChatCompatibility(model, request)
			} else {
				var request ResponsesRequest
				if err := json.Unmarshal([]byte(scenario.body), &request); err != nil {
					t.Fatal(err)
				}
				compatibility = jevResponsesCompatibility(model, request)
			}
			wantReason := ""
			if scenario.rejectedParameter != "" {
				wantReason = "parameter_not_declared"
			}
			if compatibility.Reason != wantReason || compatibility.Parameter != scenario.rejectedParameter {
				t.Fatalf("Imported manual model admission = %+v, want reason=%q parameter=%q", compatibility, wantReason, scenario.rejectedParameter)
			}
		})
	}
	if !slices.Equal(model.SupportedParameters, baseline.SupportedParameters) ||
		!slices.Equal(model.Capabilities, baseline.Capabilities) || !slices.Equal(model.OutputModalities, baseline.OutputModalities) {
		t.Fatalf("Manual model differs from the ChatGPT adapter baseline: %+v", model)
	}
}
