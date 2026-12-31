package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDeepSeekJevForwardsDeclaredControls(t *testing.T) {
	models := providerModelsByID(deepSeekCatalogSources(t)["package"].Models)
	for _, tc := range []struct{ model, path, body string }{
		{"deepseek-flash", "/chat/completions", `{"messages":[{"role":"user","content":"Return json"}],"response_format":{"type":"json_object"},"tools":[{"type":"function","function":{"name":"lookup"}}],"tool_choice":"auto","logprobs":true,"top_logprobs":5}`},
		{"deepseek-v4-pro", "/chat/completions", `{"messages":[{"role":"user","content":"Look up"}],"thinking":{"type":"disabled"},"tools":[{"type":"function","function":{"name":"lookup"}}],"tool_choice":"required","top_p":0.7}`},
		{"deepseek-v4-flash-vision-exp", "/responses", `{"input":"Return json","text":{"format":{"type":"json_object"}},"top_logprobs":5}`},
	} {
		t.Run(tc.model, func(t *testing.T) {
			server, _, _, policy := jevFixture(t)
			server.config.SemanticRoutingEnabled = false
			var body map[string]any
			if err := json.Unmarshal([]byte(tc.body), &body); err != nil {
				t.Fatal(err)
			}
			body["model"] = "auto-chat"
			history := []any{
				map[string]any{"role": "user", "content": "Return json"},
				map[string]any{"role": "assistant", "content": "{}"},
				map[string]any{"role": "user", "content": "Continue"},
			}
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := calls.Add(1)
				var got map[string]any
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				if r.URL.Path != tc.path || got["model"] != tc.model {
					t.Errorf("unexpected upstream request %s %v", r.URL.Path, got)
				}
				expected := body
				if tc.path == "/responses" && call > 1 {
					expected = map[string]any{"input": history}
					if _, ok := got["previous_response_id"]; ok {
						t.Error("stateless provider received a previous response ID")
					}
				}
				for key, want := range expected {
					if key != "model" && !reflect.DeepEqual(got[key], want) {
						t.Errorf("%s changed: got %v want %v", key, got[key], want)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.path == "/responses" {
					_ = json.NewEncoder(w).Encode(map[string]any{"id": "resp_example", "object": "response", "status": "completed", "model": tc.model, "output": []any{}})
				} else {
					_ = json.NewEncoder(w).Encode(map[string]any{"id": "chat_example", "model": tc.model, "choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "{}"}}}})
				}
			}))
			defer upstream.Close()
			store := server.store.(*GormStore)
			for i, candidate := range policy.SemanticRouting.Candidates {
				model := models[tc.model]
				model.InputPriceUSDPer1M = 1
				store.AddProviderModel(providerModelFromCatalog(candidate.ProviderID, model))
				if err := store.db.Model(&Provider{}).Where("id = ?", candidate.ProviderID).Updates(map[string]any{"type": "deepseek", "base_url": upstream.URL}).Error; err != nil {
					t.Fatal(err)
				}
				if err := store.db.Model(&ModelRoute{}).Where("id = ?", policy.Routes[i].RouteID).Update("provider_model", tc.model).Error; err != nil {
					t.Fatal(err)
				}
				policy.SemanticRouting.Candidates[i].ProviderModel = tc.model
			}
			if _, err := store.UpdateModelRoutePolicy("auto-chat", policy); err != nil {
				t.Fatal(err)
			}
			result := doJSON(t, server.Handler(), http.MethodPost, "/v1"+tc.path, body, "thk_semantic_test")
			if result.Code != 200 || calls.Load() != 1 {
				t.Fatalf("expected one successful call: %d %s calls=%d", result.Code, result.Body, calls.Load())
			}
			if tc.path != "/responses" {
				return
			}
			var first struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal([]byte(result.Body), &first); err != nil || first.ID == "" {
				t.Fatalf("missing response ID: %s", result.Body)
			}
			follow := map[string]any{"model": "auto-chat", "input": "Continue", "previous_response_id": first.ID}
			denied := doJSON(t, server.Handler(), http.MethodPost, "/v1/responses", follow, "thk_semantic_test")
			if denied.Code != http.StatusConflict || !strings.Contains(denied.Body, "jev_previous_route_unavailable") || calls.Load() != 1 {
				t.Fatalf("bound continuation: %d %s calls=%d", denied.Code, denied.Body, calls.Load())
			}
			fresh := doJSON(t, server.Handler(), http.MethodPost, "/v1/responses", map[string]any{"model": "auto-chat", "input": history}, "thk_semantic_test")
			if fresh.Code != http.StatusOK || calls.Load() != 2 {
				t.Fatalf("full history: %d %s calls=%d", fresh.Code, fresh.Body, calls.Load())
			}
		})
	}
}
