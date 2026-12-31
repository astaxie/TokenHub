package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	pluginmeta "tokenhub/backend/internal/plugin"
)

func TestAnthropicLocalContractSkipsRoute(t *testing.T) {
	for _, tc := range []struct{ controls, code string }{
		{`"max_tokens":128001`, "model_output_limit_exceeded"},
		{`"max_completion_tokens":128001`, "model_output_limit_exceeded"},
		{`"thinking":{"type":"disabled"}`, "unsupported_reasoning_effort"},
		{`"reasoning":{"effort":"low"}`, "unsupported_reasoning_effort"},
		{`"reasoning_effort":"none"`, "unsupported_reasoning_effort"},
		{`"temperature":0.5`, "unsupported_sampling"},
		{`"temperature":1,"top_p":0.99`, "unsupported_sampling"},
		{`"top_p":1`, "unsupported_sampling"},
		{`"top_k":1`, "unsupported_sampling"},
		{`"tool_choice":"required"`, "unsupported_tool_choice"},
		{`"tool_choice":{"type":"function","function":{"name":"lookup"}}`, "unsupported_tool_choice"},
	} {
		var req ChatCompletionRequest
		if err := json.Unmarshal([]byte(`{"messages":[{"role":"user","content":"test"}],`+tc.controls+`}`), &req); err != nil {
			t.Fatal(err)
		}
		_, err := (AnthropicAdapter{}).buildRequest("claude-opus-5-6", req)
		if providerErrorDisposition(err) != ProviderErrorRouteSkipped || providerAttemptOutcome(err) != AttemptNeutral || AsHTTPError(err).Status != http.StatusBadRequest || AsHTTPError(err).Code != tc.code {
			t.Errorf("%s: expected neutral route skip with %s, got %v (%s)", tc.controls, tc.code, err, providerErrorDisposition(err))
		}
	}
}

func TestAnthropicGatewayLocalRejectionPreservesHealthAndFallsBack(t *testing.T) {
	for _, stream := range []bool{false, true} {
		name := "sync"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct {
					Model  string `json:"model"`
					Stream bool   `json:"stream"`
					Choice struct {
						Type string `json:"type"`
					} `json:"tool_choice"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				if r.URL.Path != "/v1/messages" || body.Model != "claude-haiku-5-5" || body.Choice.Type != "any" || body.Stream != stream {
					t.Errorf("unexpected upstream request: %s %+v", r.URL.Path, body)
				}
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, `data: {"type":"message_start","message":{"usage":{"input_tokens":2}}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"fallback"}}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}

data: {"type":"message_stop"}

`)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"fallback"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`)
			}))
			defer upstream.Close()
			store := NewMemoryStore()
			project := store.CreateProject(Project{Name: "Claude fallback", Status: StatusActive})
			_, token, err := store.CreateAPIKey(project.ID, APIKey{Name: "test", Allowed: []string{"claude-alias"}, Status: StatusActive}, "thk_claude_fallback")
			if err != nil {
				t.Fatal(err)
			}
			store.AddModel(Model{Name: "claude-alias", Modality: "chat", Status: StatusActive})
			provider := store.AddProvider(Provider{ID: "fixture", Name: "Synthetic Claude", Type: ProviderAnthropic, Status: StatusActive, Healthy: true, BaseURL: upstream.URL})
			// Even one local rejection charged to this resource would starve Haiku.
			resource, err := store.AddProviderResource(ProviderResource{ID: "shared", Name: "shared", ProviderID: provider.ID, ResourceType: ProviderResourceAPIKey, APIKey: "synthetic", Healthy: true, Status: StatusActive, RateLimitRPM: 1})
			if err != nil {
				t.Fatal(err)
			}
			addRoute := func(model string, priority int) {
				store.AddRoute(ModelRoute{ModelName: "claude-alias", ProviderID: provider.ID, ProviderResourceID: resource.ID, ProviderModel: model, Status: StatusActive, Priority: priority, Weight: 100, Strategy: RouteStrategyPriorityOnly})
			}
			addRoute("claude-opus-5-6", 1)
			s := NewWithConfig(store, Config{})
			t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
			// Unrelated transforms and audit-only hooks cannot rescue an
			// incompatible request. They must not bypass the preflight.
			for _, hook := range []pluginmeta.GatewayHookDescriptor{
				{PluginID: "test.shared", HookID: "other-project", Stage: pluginmeta.StageRequestTransform, Scope: pluginmeta.GatewayHookScope{ProjectIDs: []string{"unrelated"}}, Writes: []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest}},
				{PluginID: "test.shared", HookID: "observer", Stage: pluginmeta.StageProviderCall, Writes: []pluginmeta.GatewayDataClass{pluginmeta.DataAudit}},
			} {
				if err := s.gatewayChain.RegisterHook(hook); err != nil {
					t.Fatal(err)
				}
				if err := s.gatewayHooks.RegisterHandler(hook, pluginmeta.GatewayHookHandlerFunc(func(context.Context, pluginmeta.GatewayHookInput) (pluginmeta.GatewayHookResult, error) {
					if hook.HookID == "other-project" {
						t.Error("ran hook for a different project")
					}
					return pluginmeta.GatewayHookResult{}, nil
				})); err != nil {
					t.Fatal(err)
				}
			}
			checkHealth := func() {
				t.Helper()
				if after, ok := store.GetProviderResource(resource.ID); !ok || !after.Healthy || after.FailureCount != 0 {
					t.Errorf("local validation changed primary health: healthy=%t failures=%d", after.Healthy, after.FailureCount)
				}
			}
			req := ChatCompletionRequest{Model: "claude-alias", Stream: stream, MaxTokens: 128001, Messages: []ChatMessage{{Role: "user", Content: "hello"}}}
			rejected := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", req, token)
			if rejected.Code != http.StatusBadRequest || !strings.Contains(rejected.Body, "model_output_limit_exceeded") || calls.Load() != 0 {
				t.Fatalf("expected local rejection without dispatch: %d %s calls=%d", rejected.Code, rejected.Body, calls.Load())
			}
			checkHealth()
			req.MaxTokens = 512
			temp := 0.5
			req.Temperature = &temp
			sampling := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", req, token)
			if sampling.Code != http.StatusBadRequest || !strings.Contains(sampling.Body, "unsupported_sampling") || calls.Load() != 0 {
				t.Errorf("sampling: %d %s calls=%d", sampling.Code, sampling.Body, calls.Load())
			}
			req.Temperature = nil
			addRoute("claude-haiku-5-5", 2)
			req.ToolChoice = "required"
			for _, tools := range []any{nil, []any{}} {
				req.Tools = tools
				empty := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", req, token)
				if empty.Code != http.StatusBadRequest || !strings.Contains(empty.Body, "unsupported_tool_choice") || calls.Load() != 0 {
					t.Errorf("forced choice lost without tools: %d %s calls=%d", empty.Code, empty.Body, calls.Load())
				}
			}
			req.Tools = []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}}}
			ok := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", req, token)
			checkHealth()
			if ok.Code != http.StatusOK || !strings.Contains(ok.Body, "fallback") || calls.Load() != 1 || (stream && !strings.Contains(ok.Body, "[DONE]")) {
				t.Fatalf("expected one compatible fallback: %d %s calls=%d", ok.Code, ok.Body, calls.Load())
			}
			var attempts []RouteAttemptLog
			if err := store.db.Find(&attempts).Error; err != nil {
				t.Fatal(err)
			}
			if len(attempts) != 1 || attempts[0].ProviderModel != "claude-haiku-5-5" || !attempts[0].Invoked {
				t.Fatalf("unexpected attempts: %+v", attempts)
			}
		})
	}
}

func TestClaudePreflightRespectsRewritesAndOtherAdapters(t *testing.T) {
	s := New(NewMemoryStore())
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	primary := RouteSelection{Provider: Provider{ID: "primary", Type: ProviderAnthropic}, ProviderModel: "claude-sonnet-5-6"}
	other := RouteSelection{Provider: Provider{ID: "other", Type: ProviderOpenAICompatible}, ProviderModel: "unrelated"}
	temp := 0.5
	req := ChatCompletionRequest{Temperature: &temp, Messages: []ChatMessage{{Role: "user", Content: "hello"}}}
	routed := RoutedCall{Routes: []RouteSelection{primary, other}}
	for _, stream := range []bool{false, true} {
		req.Stream = stream
		got, err := s.compatibleChatRoutes(routed, req)
		if err != nil || len(got.Routes) != 1 || got.Routes[0].Provider.ID != "other" {
			t.Fatalf("sampling fallback: routes=%d err=%v", len(got.Routes), err)
		}
	}
	hook := pluginmeta.GatewayHookDescriptor{PluginID: "test.claude", HookID: "adapt", Stage: pluginmeta.StageRequestTransform, Scope: pluginmeta.GatewayHookScope{ProviderIDs: []string{primary.Provider.ID}}, Writes: []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest}}
	if err := s.gatewayChain.RegisterHook(hook); err != nil {
		t.Fatal(err)
	}
	got, err := s.compatibleChatRoutes(routed, req)
	if err != nil || len(got.Routes) != 2 {
		t.Fatalf("plugin cannot repair the request: routes=%d err=%v", len(got.Routes), err)
	}
}

func TestClaudeResponsesToolChoicePolicy(t *testing.T) {
	entries, err := loadLocalProviderCatalog("../../../data/provider-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.ID != "anthropic" {
			continue
		}
		m := providerModelFromCatalog("example", providerModelsByID(entry.Models)["claude-opus-5-6"])
		for _, choice := range []string{`"auto"`, `"none"`, `"required"`, `{"type":"function","name":"lookup"}`} {
			var req ResponsesRequest
			if err := json.Unmarshal([]byte(`{"input":"test","tools":[{"type":"function","name":"lookup"}],"tool_choice":`+choice+`}`), &req); err != nil {
				t.Fatal(err)
			}
			reject := choice != `"auto"` && choice != `"none"`
			if got := jevResponsesAdmission(m, req, true); got.rejected() != reject {
				t.Errorf("choice %s: %+v", choice, got)
			}
		}
		return
	}
	t.Fatal("missing Anthropic catalog")
}

func TestClaudeSamplingDefaultsRemainLocalToAdapter(t *testing.T) {
	temperature, topP := 1.0, 0.99
	for _, req := range []ChatCompletionRequest{{Temperature: &temperature}, {TopP: &topP}} {
		req.Messages = []ChatMessage{{Role: "user", Content: "test"}}
		for _, id := range []string{"claude-opus-5-6", "claude-sonnet-5-6", "claude-fable-5-2"} {
			body, err := (AnthropicAdapter{}).buildRequest(id, req)
			if err != nil || body["temperature"] != nil || body["top_p"] != nil {
				t.Fatalf("%s: defaults not omitted: %v, %v", id, body, err)
			}
		}
		body, err := (AnthropicAdapter{}).buildRequest("claude-sonnet-4-6", req)
		if err != nil || (req.Temperature != nil && body["temperature"] != temperature) || (req.TopP != nil && body["top_p"] != topP) {
			t.Fatalf("legacy controls changed: %v, %v", body, err)
		}
	}
}

func TestClaudePreflightOnlyDefersToEligibleHooks(t *testing.T) {
	s := New(NewMemoryStore())
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	route := RouteSelection{Provider: Provider{ID: "current", Type: ProviderAnthropic}, ProviderModel: "claude-opus-5-6"}
	call := CallContext{Project: Project{ID: "here"}, Key: APIKey{ID: "current-key"}}
	register := func(id string, stage pluginmeta.GatewayHookStage, scope pluginmeta.GatewayHookScope, output pluginmeta.GatewayDataClass) {
		t.Helper()
		if err := s.gatewayChain.RegisterHook(pluginmeta.GatewayHookDescriptor{PluginID: "test.eligibility", HookID: id, Stage: stage, Scope: scope, Writes: []pluginmeta.GatewayDataClass{output}}); err != nil {
			t.Fatal(err)
		}
	}
	register("different-key", pluginmeta.StageRequestTransform, pluginmeta.GatewayHookScope{APIKeyIDs: []string{"another-key"}}, pluginmeta.DataProviderRequest)
	register("different-operation", pluginmeta.StageRequestTransform, pluginmeta.GatewayHookScope{Operations: []string{"different"}}, pluginmeta.DataProviderRequest)
	register("audit", pluginmeta.StageRequestTransform, pluginmeta.GatewayHookScope{}, pluginmeta.DataAudit)
	oversize := ChatCompletionRequest{MaxTokens: 128001}
	if err := s.nativeChatRouteCompatibility(call, route, oversize); providerErrorDisposition(err) != ProviderErrorRouteSkipped {
		t.Fatalf("unmatched hook bypassed preflight: %v", err)
	}
	register("sync-only", pluginmeta.StageProviderCall, pluginmeta.GatewayHookScope{}, pluginmeta.DataProviderResponse)
	if err := s.nativeChatRouteCompatibility(call, route, oversize); err != nil {
		t.Fatalf("eligible hook rejected: %v", err)
	}
	oversize.Stream = true
	if err := s.nativeChatRouteCompatibility(call, route, oversize); providerErrorDisposition(err) != ProviderErrorRouteSkipped {
		t.Fatalf("sync hook bypassed streaming preflight: %v", err)
	}
	register("stream", pluginmeta.StageProviderCall, pluginmeta.GatewayHookScope{}, pluginmeta.DataStreamEvents)
	if err := s.nativeChatRouteCompatibility(call, route, oversize); err != nil {
		t.Fatalf("eligible stream hook rejected: %v", err)
	}
}

func TestClaudeJevHonorsScopedToolChoiceTransform(t *testing.T) {
	s, routed, _, policy := jevFixture(t)
	s.config.SemanticRoutingEnabled = false
	var hooks, calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if choice, ok := body["tool_choice"].(map[string]any); !ok || choice["type"] != "auto" {
			t.Errorf("upstream choice: %v", body["tool_choice"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`)
	}))
	defer upstream.Close()
	entries, err := loadLocalProviderCatalog("../../../data/provider-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.ID == "anthropic" {
			model := providerModelsByID(entry.Models)["claude-opus-5-6"]
			configureJevCandidates(t, s.store.(*GormStore), policy, upstream.URL, ProviderAnthropic, `{"catalog_id":"anthropic"}`, []ProviderCatalogModel{model})
		}
	}
	hook := pluginmeta.GatewayHookDescriptor{
		PluginID: "test.claude", HookID: "adapt", Stage: pluginmeta.StageRequestTransform,
		Scope: pluginmeta.GatewayHookScope{
			APIKeyIDs: []string{routed.Call.Key.ID}, ProjectIDs: []string{routed.Call.Project.ID},
			Operations: []string{"request_transform"},
		},
		Writes: []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest},
		Reads:  []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest},
	}
	if err := s.gatewayChain.RegisterHook(hook); err != nil {
		t.Fatal(err)
	}
	if err := s.gatewayHooks.RegisterHandler(hook, pluginmeta.GatewayHookHandlerFunc(func(_ context.Context, in pluginmeta.GatewayHookInput) (pluginmeta.GatewayHookResult, error) {
		hooks.Add(1)
		var body map[string]any
		if err := json.Unmarshal(in.Data[pluginmeta.DataProviderRequest], &body); err != nil {
			t.Error(err)
		}
		body["tool_choice"] = "auto"
		return rawProviderRequestPatch(t, body), nil
	})); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"model":    "auto-chat",
		"messages": []any{map[string]any{"role": "user", "content": "test"}},
		"tools":    []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}}},
	}
	for _, choice := range []string{"auto", "required"} {
		body["tool_choice"] = choice
		hooks.Store(0)
		calls.Store(0)
		resp := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", body, "thk_semantic_test")
		if resp.Code != 200 || hooks.Load() != 1 || calls.Load() != 1 {
			t.Fatalf("%s %d hooks=%d calls=%d body=%s", choice, resp.Code, hooks.Load(), calls.Load(), resp.Body)
		}
	}
	// The scoped transform only defers tool choice. It cannot bypass
	// other explicit policy restrictions on the same candidate.
	body["top_k"] = 7
	blocked := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", body, "thk_semantic_test")
	if blocked.Code != http.StatusServiceUnavailable || !strings.Contains(blocked.Body, "jev_no_eligible_candidates") || hooks.Load() != 1 || calls.Load() != 1 {
		t.Fatalf("unrelated constraint bypassed: %d %s hooks=%d calls=%d", blocked.Code, blocked.Body, hooks.Load(), calls.Load())
	}

	delete(body, "top_k")
	body["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": "absent"}}
	invalid := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", body, "thk_semantic_test")
	if invalid.Code != http.StatusBadRequest || hooks.Load() != 1 || calls.Load() != 1 {
		t.Fatalf("missing function reached transform: %d hooks=%d calls=%d", invalid.Code, hooks.Load(), calls.Load())
	}
	body["tool_choice"] = "required"
	for _, tools := range []any{nil, []any{}} {
		body["tools"] = tools
		for _, stream := range []bool{false, true} {
			body["stream"] = stream
			resp := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", body, "thk_semantic_test")
			if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body, "unsupported_tool_choice") || hooks.Load() != 1 || calls.Load() != 1 {
				t.Fatalf("empty forced choice reached transform: %d hooks=%d calls=%d", resp.Code, hooks.Load(), calls.Load())
			}
		}
	}
}
