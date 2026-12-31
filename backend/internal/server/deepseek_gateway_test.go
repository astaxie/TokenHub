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
	for _, tc := range []struct{ model, path, body string }{
		{"deepseek-flash", "/chat/completions", `{"messages":[{"role":"user","content":"Return json"}],"response_format":{"type":"json_object"},"tools":[{"type":"function","function":{"name":"lookup"}}],"tool_choice":"auto","logprobs":true,"top_logprobs":5}`},
		{"deepseek-v4-pro", "/chat/completions", `{"messages":[{"role":"user","content":"Look up"}],"thinking":{"type":"disabled"},"tools":[{"type":"function","function":{"name":"lookup"}}],"tool_choice":"required","top_p":0.7}`},
		{"deepseek-v4-flash-vision-exp", "/responses", `{"input":"Return json","text":{"format":{"type":"json_object"}},"top_logprobs":5}`},
	} {
		t.Run(tc.model, func(t *testing.T) {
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
			server := newDeepSeekJevGateway(t, upstream.URL, tc.model)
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

func newDeepSeekJevGateway(t *testing.T, url string, ids ...string) *Server {
	t.Helper()
	server, _, _, policy := jevFixture(t)
	server.config.SemanticRoutingEnabled = false
	store := server.store.(*GormStore)
	models := providerModelsByID(deepSeekCatalogSources(t)["package"].Models)
	for i, candidate := range policy.SemanticRouting.Candidates {
		id := ids[i%len(ids)]
		model := models[id]
		if model.ID == "" {
			t.Fatalf("missing DeepSeek model %s", id)
		}
		model.InputPriceUSDPer1M = 1
		store.AddProviderModel(providerModelFromCatalog(candidate.ProviderID, model))
		if err := store.db.Model(&Provider{}).Where("id = ?", candidate.ProviderID).Updates(map[string]any{"type": "deepseek", "base_url": url, "options": `{"catalog_id":"deepseek","responses_store":"on"}`}).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.db.Model(&ModelRoute{}).Where("id = ?", policy.Routes[i].RouteID).Update("provider_model", id).Error; err != nil {
			t.Fatal(err)
		}
		policy.SemanticRouting.Candidates[i].ProviderModel = id
	}
	if _, err := store.UpdateModelRoutePolicy("auto-chat", policy); err != nil {
		t.Fatal(err)
	}
	return server
}

func TestDeepSeekJevPreservesStatelessImageHistory(t *testing.T) {
	var recorded recordedResponses
	upstream := httptest.NewServer(recorded.handler("resp_vision"))
	defer upstream.Close()
	s := newDeepSeekJevGateway(t, upstream.URL, "deepseek-v4-flash-vision-exp")
	img := imageDataURL("X", 1100)
	for i, body := range []string{imageTurn("auto-chat", img), continuedImageTurn("auto-chat", img, "again")} {
		res := postResponses(t, s.Handler(), body, "thk_semantic_test", "vision-session")
		if res.Code != 200 || recorded.calls() != i+1 {
			t.Fatalf("turn %d: %d %s calls=%d", i, res.Code, res.Body, recorded.calls())
		}
		got := upstreamObject(t, recorded.last())
		if got["store"] != false || got["previous_response_id"] != nil || !reflect.DeepEqual(got["input"], upstreamObject(t, []byte(body))["input"]) {
			t.Errorf("turn %d: stateless image history was rewritten (store=%v previous=%v)", i, got["store"], got["previous_response_id"])
		}
	}
}

func TestDeepSeekJevChoosesCompatibleSearchModel(t *testing.T) {
	var recorded recordedResponses
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorded.handler(NewID("resp"))(w, r)
	}))
	defer upstream.Close()
	s := newDeepSeekJevGateway(t, upstream.URL, "deepseek-flash", "deepseek-v4-pro")
	for _, tc := range []struct{ tool, want string }{
		{`{"type":"web_search"}`, "deepseek-v4-pro"},
		{`{"type":"tool_search","execution":"client"}`, "deepseek-flash"},
	} {
		res := postResponses(t, s.Handler(), `{"model":"auto-chat","input":"Search","tools":[`+tc.tool+`],"tool_choice":"auto"}`, "thk_semantic_test", "")
		if res.Code != 200 {
			t.Fatalf("%s: %d %s", tc.tool, res.Code, res.Body)
		}
		if got := upstreamObject(t, recorded.last())["model"]; got != tc.want {
			t.Errorf("%s reached %v, want %s", tc.tool, got, tc.want)
		}
	}
}
