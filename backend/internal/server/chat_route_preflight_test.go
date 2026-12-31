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

func TestChatSharedCapacityAfterPartialTransform(t *testing.T) {
	for _, endpoint := range []string{"/v1/chat/completions", "/api/admin/playground/chat", "/api/admin/playground/chat/stream"} {
		for _, stream := range []bool{false, true} {
			playground := strings.HasPrefix(endpoint, "/api/")
			if playground && stream != strings.HasSuffix(endpoint, "/stream") {
				continue
			}
			for _, transform := range []bool{false, true} {
				name := strings.TrimPrefix(endpoint, "/")
				if stream {
					name += "-stream"
				}
				if transform {
					name += "-partial"
				}
				t.Run(name, func(t *testing.T) {
					var calls, rewrites atomic.Int32
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls.Add(1)
						var body struct {
							Model     string `json:"model"`
							MaxTokens int    `json:"max_tokens"`
							Choice    struct {
								Type string `json:"type"`
							} `json:"tool_choice"`
						}
						if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
							t.Error(err)
						}
						if body.Model != "claude-haiku-5-5" || body.Choice.Type != "any" || (transform && body.MaxTokens != 256) {
							t.Errorf("unexpected request %+v", body)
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
					s, store := newPlaygroundTestServer(t)
					t.Cleanup(func() {
						if err := s.Shutdown(context.Background()); err != nil {
							t.Error(err)
						}
					})
					_, token, err := store.CreateAPIKey("prj_demo", APIKey{Name: "test", Allowed: []string{"shared-chat"}, Status: StatusActive}, "thk_shared_chat")
					if err != nil {
						t.Fatal(err)
					}
					store.AddModel(Model{Name: "shared-chat", Modality: "chat", Status: StatusActive, InputPriceUSDPer1M: 1, OutputPriceUSDPer1M: 1})
					provider := store.AddProvider(Provider{ID: "fixture", Name: "Synthetic", Type: ProviderAnthropic, Status: StatusActive, Healthy: true, BaseURL: upstream.URL})
					resource, err := store.AddProviderResource(ProviderResource{ID: "shared", Name: "shared", ProviderID: provider.ID, ResourceType: ProviderResourceAPIKey, APIKey: "synthetic", Healthy: true, Status: StatusActive, RateLimitRPM: 1})
					if err != nil {
						t.Fatal(err)
					}
					for i, m := range []string{"claude-opus-5-6", "claude-haiku-5-5"} {
						store.AddRoute(ModelRoute{ModelName: "shared-chat", ProviderID: provider.ID, ProviderResourceID: resource.ID, ProviderModel: m, Status: StatusActive, Priority: i + 1, Weight: 100, Strategy: RouteStrategyPriorityOnly})
					}
					if transform {
						hook := pluginmeta.GatewayHookDescriptor{
							PluginID: "test.shared", HookID: "budget-only", Stage: pluginmeta.StageRequestTransform,
							Scope:  pluginmeta.GatewayHookScope{ProviderIDs: []string{provider.ID}},
							Reads:  []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest},
							Writes: []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest},
						}
						if err := s.gatewayChain.RegisterHook(hook); err != nil {
							t.Fatal(err)
						}
						if err := s.gatewayHooks.RegisterHandler(hook, pluginmeta.GatewayHookHandlerFunc(func(_ context.Context, in pluginmeta.GatewayHookInput) (pluginmeta.GatewayHookResult, error) {
							rewrites.Add(1)
							var body map[string]any
							if err := json.Unmarshal(in.Data[pluginmeta.DataProviderRequest], &body); err != nil {
								return pluginmeta.GatewayHookResult{}, err
							}
							body["max_tokens"] = 256
							return rawProviderRequestPatch(t, body), nil
						})); err != nil {
							t.Fatal(err)
						}
					}
					payload := map[string]any{
						"model": "shared-chat", "stream": stream,
						"messages":    []any{map[string]any{"role": "user", "content": "hi"}},
						"tool_choice": "required",
						"tools": []any{map[string]any{"type": "function", "function": map[string]any{
							"name": "lookup", "parameters": map[string]any{"type": "object"},
						}}},
					}
					if playground {
						token = ""
						payload["project_id"] = "prj_demo"
					}
					res := doJSON(t, s.Handler(), http.MethodPost, endpoint, payload, token)
					if res.Code != 200 || calls.Load() != 1 || !strings.Contains(res.Body, "fallback") || strings.Contains(res.Body, "playground.failed") || (transform && rewrites.Load() != 2) {
						t.Fatalf("status=%d calls=%d rewrites=%d body=%.280s", res.Code, calls.Load(), rewrites.Load(), res.Body)
					}
					var attempts []RouteAttemptLog
					if err := store.db.Where("provider_id = ?", provider.ID).Find(&attempts).Error; err != nil {
						t.Fatal(err)
					}
					if len(attempts) != 1 || !attempts[0].Invoked || attempts[0].ProviderModel != "claude-haiku-5-5" {
						t.Fatalf("unexpected attempts: %+v", attempts)
					}
				})
			}
		}
	}
}

func TestDelegatedChoiceRequiresMatchingToolTypeAndName(t *testing.T) {
	custom := map[string]any{"type": "custom", "custom": map[string]any{"name": "lookup"}}
	function := map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}}
	for _, tc := range []struct{ choice, definition any }{
		{custom, function}, {function, custom},
		{custom, map[string]any{"type": "custom", "custom": map[string]any{"name": "other"}}},
		{"required", map[string]any{"type": "custom"}}, {"required", map[string]any{"type": "function"}},
	} {
		if err := validateDelegatedChatTools(ChatCompletionRequest{ToolChoice: tc.choice, Tools: []any{tc.definition}}); err == nil {
			t.Errorf("invalid declaration accepted: %+v", tc)
		}
	}
	for _, choice := range []any{"auto", "required", custom} {
		req := ChatCompletionRequest{ToolChoice: choice, Tools: []any{custom}}
		if err := (AnthropicAdapter{}).chatRouteCompatibility("claude-haiku-5-5", req); err == nil {
			t.Errorf("native adapter accepted custom tool with choice %v", choice)
		}
	}
}

func TestDelegatedAllowedToolsChecksEveryReference(t *testing.T) {
	lookup := map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}}
	custom := map[string]any{"type": "custom", "custom": map[string]any{"name": "lookup"}}
	absent := map[string]any{"type": "function", "function": map[string]any{"name": "absent"}}
	for _, subset := range []any{
		nil, map[string]any{"mode": "none", "tools": []any{lookup}},
		map[string]any{"mode": "required", "tools": []any{}},
		map[string]any{"mode": "required", "tools": []any{lookup, absent}},
		map[string]any{"mode": "auto", "tools": []any{custom}},
		map[string]any{"mode": "auto", "tools": []any{"auto"}},
	} {
		req := ChatCompletionRequest{Tools: []any{lookup}, ToolChoice: map[string]any{"type": "allowed_tools", "allowed_tools": subset}}
		if err := validateDelegatedChatTools(req); err == nil {
			t.Errorf("accepted invalid allowed_tools value: %+v", subset)
		}
	}
}

func TestForcedToolsSkipTextOnlyFallbacks(t *testing.T) {
	s := New(NewMemoryStore())
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	routes := []RouteSelection{
		{Provider: Provider{Type: ProviderAnthropic}, ProviderModel: "claude-opus-5-5"},
		{Provider: Provider{Type: ProviderDify}, ProviderModel: "app"},
		{Provider: Provider{Type: ProviderMock}, ProviderModel: "echo"},
	}
	tool := map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}}
	for _, stream := range []bool{false, true} {
		for _, choice := range []any{"required", tool} {
			req := ChatCompletionRequest{Stream: stream, ToolChoice: choice, Tools: []any{tool}}
			if out, err := s.compatibleChatRoutes(RoutedCall{Routes: routes}, req); err == nil || len(out.Routes) != 0 {
				t.Fatalf("forced choice reached a text-only fallback: %v, routes=%d", err, len(out.Routes))
			}
			withTools := append(routes, RouteSelection{Provider: Provider{Type: ProviderAnthropic}, ProviderModel: "claude-haiku-5-5"})
			out, err := s.compatibleChatRoutes(RoutedCall{Routes: withTools}, req)
			if err != nil || len(out.Routes) != 1 || out.Routes[0].ProviderModel != "claude-haiku-5-5" {
				t.Fatalf("missing tool-capable fallback: %v, routes=%d", err, len(out.Routes))
			}
		}
	}
}

type failingChatRefreshStore struct {
	*GormStore
	refreshes atomic.Int32
}

func (*failingChatRefreshStore) SupportsNativeProviderResourceCredentialRefresh(ProviderResource) bool {
	return true
}
func (s *failingChatRefreshStore) RefreshProviderResourceCredentials(context.Context, string, bool) (ProviderResourceCredentials, error) {
	s.refreshes.Add(1)
	return ProviderResourceCredentials{}, NewHTTPError(http.StatusServiceUnavailable, "refresh_unavailable", "Temporary token service error")
}

func TestChatTransformKeepsRefreshFailuresInsideCapacityLease(t *testing.T) {
	store, secret, id := newResourceRoutedStore(t, "refresh_fixture")
	store.failureThreshold = 2
	failing := &failingChatRefreshStore{GormStore: store}
	s := New(failing)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	s.adapterRegistry.Register("refresh_fixture", &GoogleSubscriptionAdapter{ProviderType: providerGeminiCLISubscription}, AdapterCapabilityChat)
	hook := pluginmeta.GatewayHookDescriptor{PluginID: "test.refresh", HookID: "observe", Stage: pluginmeta.StageRequestTransform, Writes: []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest}}
	if err := s.gatewayChain.RegisterHook(hook); err != nil {
		t.Fatal(err)
	}
	if err := s.gatewayHooks.RegisterHandler(hook, pluginmeta.GatewayHookHandlerFunc(func(context.Context, pluginmeta.GatewayHookInput) (pluginmeta.GatewayHookResult, error) {
		return pluginmeta.GatewayHookResult{Decision: pluginmeta.HookDecisionContinue}, nil
	})); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"model": "gpt-4.1-mini", "messages": []any{map[string]any{"role": "user", "content": "hello"}}}
	for _, token := range []string{secret, secondBreakerSecret(t, store)} {
		resp := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", payload, token)
		if resp.Code != 503 || !strings.Contains(resp.Body, "refresh_unavailable") {
			t.Fatalf("refresh: %d %.200s", resp.Code, resp.Body)
		}
	}
	resource := findResource(t, store, id)
	if resource.Healthy || resource.CooldownUntil == nil || resource.FailureCount < 2 {
		t.Fatalf("refresh failures did not trip the breaker: healthy=%v failures=%d", resource.Healthy, resource.FailureCount)
	}
	_ = doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", payload, secret)
	if failing.refreshes.Load() != 2 {
		t.Fatalf("unexpected refreshes: %d", failing.refreshes.Load())
	}
}

func TestDelegatedChatChecksReferencesBeforeMixedProviderFailover(t *testing.T) {
	s := New(NewMemoryStore())
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	s.adapterRegistry.Register(providerGeminiCLISubscription, &GoogleSubscriptionAdapter{ProviderType: providerGeminiCLISubscription}, AdapterCapabilityChat, AdapterCapabilityChatStream)
	hook := pluginmeta.GatewayHookDescriptor{
		PluginID: "test.reference", HookID: "rewrite", Stage: pluginmeta.StageRequestTransform,
		Scope:  pluginmeta.GatewayHookScope{ProviderTypes: []string{ProviderGemini, providerGeminiCLISubscription}},
		Writes: []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest},
	}
	if err := s.gatewayChain.RegisterHook(hook); err != nil {
		t.Fatal(err)
	}
	tool := func(name string) any {
		return map[string]any{"type": "function", "function": map[string]any{"name": name}}
	}
	for _, kind := range []string{ProviderGemini, providerGeminiCLISubscription} {
		routed := RoutedCall{Routes: []RouteSelection{
			{Provider: Provider{Type: ProviderAnthropic}, ProviderModel: "claude-opus-5-5"},
			{Provider: Provider{Type: kind}, ProviderModel: "gemini-2.5-flash"},
		}}
		for _, stream := range []bool{false, true} {
			req := ChatCompletionRequest{Stream: stream, Tools: []any{tool("declared")}, ToolChoice: tool("missing")}
			if got, err := s.compatibleChatRoutes(routed, req); err == nil || AsHTTPError(err).Status != 400 || len(got.Routes) != 0 {
				t.Fatalf("%s accepted an undeclared function: %v routes=%d", kind, err, len(got.Routes))
			}
			req.ToolChoice = tool("declared")
			if got, err := s.compatibleChatRoutes(routed, req); err != nil || len(got.Routes) != 1 || got.Routes[0].Provider.Type != kind {
				t.Fatalf("%s rejected a declared function: %v routes=%d", kind, err, len(got.Routes))
			}
		}
	}
}

func TestGeminiRejectsForcedChoiceWithoutFinalDeclarations(t *testing.T) {
	for _, choice := range []any{"required", map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}}} {
		req := ChatCompletionRequest{Messages: []ChatMessage{{Role: "user", Content: "hello"}}, ToolChoice: choice}
		if _, err := buildGeminiRequest("gemini-2.5-flash", req); providerErrorDisposition(err) != ProviderErrorRouteSkipped || AsHTTPError(err).Code != "unsupported_tool_choice" {
			t.Errorf("missing final declarations for %v: %v", choice, err)
		}
	}
}

func TestPlaygroundRejectsForcedToolsOnMessageOnlyCodexBridge(t *testing.T) {
	var calls atomic.Int32
	s, store, _ := newCodexCompatibilityRouteTestServer(t, roundTripperFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, io.ErrUnexpectedEOF
	}))
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	tool := map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}}
	req := ChatCompletionRequest{Model: codexCompatibilityRouteModel, Messages: []ChatMessage{{Role: "user", Content: "hello"}}, ToolChoice: "required", Tools: []any{tool}}
	payload := map[string]any{"project_id": store.ListProjects()[0].ID, "model": req.Model, "messages": req.Messages, "tools": req.Tools, "tool_choice": req.ToolChoice}
	for _, path := range []string{"/api/admin/playground/chat", "/api/admin/playground/chat/stream"} {
		res := doJSON(t, s.Handler(), http.MethodPost, path, payload, "")
		if calls.Load() != 0 || !strings.Contains(res.Body, "unsupported_tool_choice") || (strings.HasSuffix(path, "/stream") && !strings.Contains(res.Body, "playground.failed")) {
			t.Fatalf("%s calls=%d status=%d body=%.500s", path, calls.Load(), res.Code, res.Body)
		}
	}
	converted, err := chatToCodexResponsesRequest(req)
	if err != nil || string(converted.raw["tool_choice"]) != `"required"` || len(converted.raw["tools"]) == 0 {
		t.Fatalf("public Chat bridge lost tools: %v", err)
	}
	req.Tools = nil
	if _, err := chatToCodexResponsesRequest(req); err == nil || AsHTTPError(err).Code != "unsupported_tool_choice" {
		t.Fatalf("empty forced declaration accepted: %v", err)
	}
}

func TestChatHookCapacityOrdering(t *testing.T) {
	for _, mode := range []string{"decline", "skip", "rpm", "concurrency"} {
		for _, stream := range []bool{false, true} {
			name := mode
			if stream {
				name += "-stream"
			}
			t.Run(name, func(t *testing.T) {
				var calls, hooks atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					var body struct {
						Model string `json:"model"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "claude-sonnet-4-6" {
						t.Errorf("unexpected upstream model %s: %v", body.Model, err)
					}
					if stream {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(w, `data: {"type":"message_start","message":{"usage":{"input_tokens":2}}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"served"}}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}

data: {"type":"message_stop"}

`)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"served"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`)
				}))
				defer upstream.Close()
				store := NewMemoryStore()
				project := store.CreateProject(Project{Name: "Hook ordering"})
				_, secret, err := store.CreateAPIKey(project.ID, APIKey{Name: "fixture", Allowed: []string{"alias"}, Status: StatusActive}, "thk_synthetic_order")
				if err != nil {
					t.Fatal(err)
				}
				store.AddModel(Model{Name: "alias", Modality: "chat", Status: StatusActive})
				provider := store.AddProvider(Provider{ID: "fixture", Name: "Fixture", Type: ProviderAnthropic, BaseURL: upstream.URL, Status: StatusActive, Healthy: true})
				shared := mode == "decline" || mode == "skip"
				for i, id := range []string{"first", "second"} {
					if i == 0 || !shared {
						resource := ProviderResource{ID: id, Name: id, ProviderID: provider.ID, ResourceType: ProviderResourceAPIKey, APIKey: "fake", Status: StatusActive, Healthy: true, RateLimitRPM: 1, MaxConcurrency: 1}
						if mode == "concurrency" {
							resource.RateLimitRPM = 0
						}
						if _, err := store.AddProviderResource(resource); err != nil {
							t.Fatal(err)
						}
					} else {
						id = "first"
					}
					store.AddRoute(ModelRoute{ModelName: "alias", ProviderID: provider.ID, ProviderResourceID: id, ProviderModel: []string{"claude-opus-5-6", "claude-sonnet-4-6"}[i], Status: StatusActive, Priority: i + 1, Weight: 100, Strategy: RouteStrategyPriorityOnly})
				}
				s := New(store)
				t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
				hook := pluginmeta.GatewayHookDescriptor{
					PluginID: "test.order", HookID: mode, Stage: pluginmeta.StageRequestTransform, FailurePolicy: pluginmeta.FailurePolicyFailClosed,
					Scope: pluginmeta.GatewayHookScope{ResourceIDs: []string{"first"}}, Writes: []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest},
				}
				if mode == "decline" {
					hook.Stage = pluginmeta.StageProviderCall
					hook.Writes = []pluginmeta.GatewayDataClass{pluginmeta.DataProviderResponse}
					if stream {
						hook.Writes = []pluginmeta.GatewayDataClass{pluginmeta.DataStreamEvents}
					}
				} else if mode == "skip" {
					hook.FailurePolicy = pluginmeta.FailurePolicySkipRoute
				} else {
					lease, _, err := store.CheckProviderResourceCapacity(context.Background(), "first")
					if err != nil {
						t.Fatal(err)
					}
					if mode == "rpm" {
						store.ReleaseProviderResourceCapacity("first", lease)
					} else {
						defer store.ReleaseProviderResourceCapacity("first", lease)
					}
				}
				if err := s.gatewayChain.RegisterHook(hook); err != nil {
					t.Fatal(err)
				}
				if err := s.gatewayHooks.RegisterHandler(hook, pluginmeta.GatewayHookHandlerFunc(func(context.Context, pluginmeta.GatewayHookInput) (pluginmeta.GatewayHookResult, error) {
					n := hooks.Add(1)
					if mode == "skip" && n == 1 {
						return pluginmeta.GatewayHookResult{}, NewHTTPError(502, "skip", "Skip first transform")
					}
					if !shared {
						return pluginmeta.GatewayHookResult{}, NewHTTPError(502, "unexpected_hook", "Unavailable resource reached the hook")
					}
					return pluginmeta.GatewayHookResult{Decision: pluginmeta.HookDecisionContinue}, nil
				})); err != nil {
					t.Fatal(err)
				}
				res := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", map[string]any{"model": "alias", "messages": []any{map[string]any{"role": "user", "content": "hello"}}, "temperature": 0.5, "stream": stream}, secret)
				wantHooks := int32(0)
				if shared {
					wantHooks = 2
				}
				if res.Code != 200 || !strings.Contains(res.Body, "served") || calls.Load() != 1 || hooks.Load() != wantHooks {
					t.Fatalf("status=%d hooks=%d calls=%d %.175s", res.Code, hooks.Load(), calls.Load(), res.Body)
				}
				var attempts []RouteAttemptLog
				if err := store.db.Where("invoked = ?", true).Find(&attempts).Error; err != nil || len(attempts) != 1 || attempts[0].ProviderModel != "claude-sonnet-4-6" {
					t.Fatalf("unexpected invoked attempts: %d %v", len(attempts), err)
				}
				var count int64
				if err := store.db.Model(&meteringEntry{}).Where("kind = ?", "attempt_prepared").Count(&count).Error; err != nil || count != 1 {
					t.Fatalf("prepared attempts=%d: %v", count, err)
				}
			})
		}
	}
}

func TestCodexChatTransformedRejectionReleasesCapacity(t *testing.T) {
	for _, stream := range []bool{false, true} {
		var calls, rewrites atomic.Int32
		s, store, key := newCodexCompatibilityRouteTestServer(t, roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return codexCompatibilityRouteResponse(t, r)
		}))
		t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
		const id = "rsrc_codex_bridge_route"
		if err := store.db.Model(&ProviderResource{}).Where("id = ?", id).Update("rate_limit_rpm", 1).Error; err != nil {
			t.Fatal(err)
		}
		hook := pluginmeta.GatewayHookDescriptor{
			PluginID: "test.codex", HookID: "omit", Stage: pluginmeta.StageRequestTransform,
			Reads:  []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest},
			Writes: []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest},
		}
		if err := s.gatewayChain.RegisterHook(hook); err != nil {
			t.Fatal(err)
		}
		if err := s.gatewayHooks.RegisterHandler(hook, pluginmeta.GatewayHookHandlerFunc(func(_ context.Context, in pluginmeta.GatewayHookInput) (pluginmeta.GatewayHookResult, error) {
			if rewrites.Add(1) > 1 {
				return pluginmeta.GatewayHookResult{Decision: pluginmeta.HookDecisionContinue}, nil
			}
			var body map[string]any
			if err := json.Unmarshal(in.Data[pluginmeta.DataProviderRequest], &body); err != nil {
				return pluginmeta.GatewayHookResult{}, err
			}
			delete(body, "tools")
			return rawProviderRequestPatch(t, body), nil
		})); err != nil {
			t.Fatal(err)
		}
		payload := codexCompatibilityChatPayload(stream)
		payload["tool_choice"] = "required"
		for i, want := range []int{400, 200} {
			resp := doCodexCompatibilityRouteJSON(t, s.Handler(), "/v1/chat/completions", payload, key, "codex-capacity")
			if resp.Code != want || int(calls.Load()) != i || providerResourceRequestTotal(t, store, id) != int64(i) {
				t.Fatalf("stream=%v request=%d status=%d calls=%d body=%.190s", stream, i, resp.Code, calls.Load(), resp.Body.String())
			}
		}
	}
}

func TestMessagesTextOnlyRejectionDoesNotChargeResource(t *testing.T) {
	for _, kind := range []string{ProviderDify, ProviderMock} {
		for _, stream := range []bool{false, true} {
			name := kind
			if stream {
				name += "-stream"
			}
			t.Run(name, func(t *testing.T) {
				var calls atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if stream {
						w.Header().Set("content-type", "text/event-stream")
						_, _ = io.WriteString(w, `data: {"event":"message","answer":"served"}

data: {"event":"message_end","metadata":{"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}}

`)
						return
					}
					w.Header().Set("content-type", "application/json")
					_, _ = io.WriteString(w, `{"answer":"served"}`)
				}))
				defer upstream.Close()
				store, secret, id := newResourceRoutedStore(t, kind)
				if err := store.db.Model(&ProviderResource{}).Where("id = ?", id).Updates(map[string]any{"rate_limit_rpm": 1, "base_url": upstream.URL}).Error; err != nil {
					t.Fatal(err)
				}
				s := New(store)
				t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
				payload := map[string]any{
					"model": "gpt-4.1-mini", "stream": stream, "max_tokens": 128,
					"messages":    []any{map[string]any{"role": "user", "content": "hello"}},
					"tools":       []any{map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}},
					"tool_choice": map[string]any{"type": "any"},
				}
				bad := doJSON(t, s.Handler(), http.MethodPost, "/v1/messages", payload, secret)
				if bad.Code != 400 || !strings.Contains(bad.Body, "unsupported_tool_choice") || calls.Load() != 0 || providerResourceRequestTotal(t, store, id) != 0 {
					t.Errorf("rejection status=%d calls=%d requests=%d %.165s", bad.Code, calls.Load(), providerResourceRequestTotal(t, store, id), bad.Body)
				}
				delete(payload, "tools")
				delete(payload, "tool_choice")
				ok := doJSON(t, s.Handler(), http.MethodPost, "/v1/messages", payload, secret)
				if ok.Code != 200 || providerResourceRequestTotal(t, store, id) != 1 || (kind == ProviderDify && calls.Load() != 1) {
					t.Fatalf("valid status=%d calls=%d %.175s", ok.Code, calls.Load(), ok.Body)
				}
				var count int64
				if err := store.db.Model(&RouteAttemptLog{}).Where("invoked = ?", true).Count(&count).Error; err != nil || count != 1 {
					t.Fatalf("invoked attempts=%d: %v", count, err)
				}
			})
		}
	}
}
