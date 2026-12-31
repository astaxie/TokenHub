package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pluginmeta "tokenhub/backend/internal/plugin"
)

const subscriptionFallbackJSON = `{"id":"msg-test","content":[{"type":"text","text":"served"}],"stop_reason":"end_turn","usage":{"input_tokens":4,"output_tokens":2}}`
const subscriptionFallbackStream = `data: {"type":"message_start","message":{"usage":{"input_tokens":4}}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"served"}}

data: {"type":"content_block_stop","index":0}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}

data: {"type":"message_stop"}

`

func subscriptionMessagesFixture(t *testing.T, kind string, stream bool, calls *atomic.Int32) (ProviderAdapter, Provider) {
	t.Helper()
	response, mime := subscriptionFallbackJSON, "application/json"
	if stream {
		response, mime = subscriptionFallbackStream, "text/event-stream"
	}
	check := func(model any) {
		calls.Add(1)
		if model != "claude-sonnet-4-6" {
			t.Errorf("sent incompatible model %v", model)
		}
	}
	if kind == "copilot" {
		return copilotSubscriptionFixture(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/token":
				_, _ = fmt.Fprintf(w, `{"token":"session","expires_at":%d}`, time.Now().Add(time.Hour).Unix())
			case "/models":
				_, _ = io.WriteString(w, `{"data":[{"id":"claude-opus-5-6","supported_endpoints":["/v1/messages"],"capabilities":{"type":"chat"}},{"id":"claude-sonnet-4-6","supported_endpoints":["/v1/messages"],"capabilities":{"type":"chat"}}]}`)
			case "/v1/messages":
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				check(body["model"])
				w.Header().Set("Content-Type", mime)
				_, _ = io.WriteString(w, response)
			default:
				t.Errorf("unexpected endpoint %s", r.URL.Path)
				w.WriteHeader(400)
			}
		})
	}
	worker, provider := subscriptionWorkerJSONFixture(t, "anthropic", response)
	worker.Pool.start = func(_ *http.Client, auth string, _ func(context.Context, string, string) error) (*subscriptionWorkerProcess, error) {
		return fakeSubscriptionProcess(auth, func(cmd map[string]any) []subscriptionWorkerEvent {
			if cmd["operation"] == "models" {
				return []subscriptionWorkerEvent{{Event: "result", Result: json.RawMessage(`{"models":[{"id":"claude-opus-5-6","protocol":"anthropic"},{"id":"claude-opus-4-5","protocol":"anthropic"},{"id":"claude-sonnet-4-6","protocol":"anthropic"}]}`)}}
			}
			check(cmd["model"])
			return []subscriptionWorkerEvent{
				{Event: "response", Status: 200, Headers: http.Header{"Content-Type": []string{mime}}},
				{Event: "chunk", Data: base64.StdEncoding.EncodeToString([]byte(response))}, {Event: "end"},
			}
		}), nil
	}
	return worker, provider
}

func TestSubscriptionMessagesLocalRejectionKeepsSharedCapacity(t *testing.T) {
	for _, kind := range []string{"copilot", "worker", "worker-effort", "worker-messages-usage"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", kind, stream), func(t *testing.T) {
				var calls atomic.Int32
				adapter, provider := subscriptionMessagesFixture(t, kind, stream, &calls)
				store := NewMemoryStore()
				project := store.CreateProject(Project{Name: "Subscription test"})
				_, token, err := store.CreateAPIKey(project.ID, APIKey{Name: "test", Allowed: []string{"alias"}, Status: StatusActive}, "thk_subscription_fixture")
				if err != nil {
					t.Fatal(err)
				}
				store.AddModel(Model{Name: "alias", Modality: "chat", Status: StatusActive})
				provider.ID, provider.Type, provider.Status, provider.Healthy = "test", "subscription_test", StatusActive, true
				store.AddProvider(provider)
				resource, err := store.AddProviderResource(ProviderResource{ID: "account", ProviderID: provider.ID, Name: "Account", ResourceType: ProviderResourceAPIKey, APIKey: "synthetic", RateLimitRPM: 1, MaxConcurrency: 1, Status: StatusActive, Healthy: true})
				if err != nil {
					t.Fatal(err)
				}
				first := "claude-opus-5-6"
				control, value := "temperature", any(0.5)
				if kind == "worker-effort" {
					first, control, value = "claude-opus-4-5", "reasoning_effort", "max"
				}
				for i, m := range []string{first, "claude-sonnet-4-6"} {
					store.AddRoute(ModelRoute{ModelName: "alias", ProviderID: provider.ID, ProviderResourceID: resource.ID, ProviderModel: m, Status: StatusActive, Priority: i + 1, Weight: 100, Strategy: RouteStrategyPriorityOnly})
				}
				s := New(store)
				t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
				if kind == "worker-messages-usage" {
					descriptor := providerPluginDescriptorWithRouteProtocol("test.subscription.usage", "Subscription test", provider.Type, AdapterCapabilityChat, providerRouteProtocolChatCompletions)
					if err := s.adapterRegistry.RegisterPlugin(descriptor, AdapterRegistration{Type: provider.Type, Adapter: adapter, Capabilities: []AdapterCapability{AdapterCapabilityChat, AdapterCapabilityChatStream}}); err != nil {
						t.Fatal(err)
					}
					registerSubscriptionUsageHook(t, s)
					resp := doJSON(t, s.Handler(), http.MethodPost, "/v1/messages", map[string]any{
						"model": "alias", "messages": []any{map[string]any{"role": "user", "content": "hello"}},
						"stream": stream, "temperature": 0.5, "max_tokens": 64,
					}, token)
					var attempts []RouteAttemptLog
					if err := store.db.Where("invoked = ?", true).Find(&attempts).Error; err != nil || len(attempts) != 1 || attempts[0].TotalTokens != 7 || calls.Load() != 0 || providerResourceRequestTotal(t, store, resource.ID) != 1 {
						t.Fatalf("usage lost: attempts=%d calls=%d status=%d body=%.210s err=%v", len(attempts), calls.Load(), resp.Code, resp.Body, err)
					}
					return
				}
				s.adapterRegistry.Register(provider.Type, adapter, AdapterCapabilityChat, AdapterCapabilityChatStream)
				result := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", map[string]any{
					"model": "alias", "messages": []any{map[string]any{"role": "user", "content": "hello"}}, "stream": stream, control: value,
				}, token)
				if result.Code != 200 || !strings.Contains(result.Body, "served") || calls.Load() != 1 || providerResourceRequestTotal(t, store, resource.ID) != 1 {
					t.Fatalf("result=%d inference calls=%d %.215s", result.Code, calls.Load(), result.Body)
				}
				var attempts []RouteAttemptLog
				if err := store.db.Find(&attempts).Error; err != nil || len(attempts) != 1 || attempts[0].ProviderModel != "claude-sonnet-4-6" || !attempts[0].Invoked {
					t.Fatalf("attempts=%d err=%v", len(attempts), err)
				}
			})
		}
	}
}

func TestSubscriptionLocalRejectionKeepsReportedHookUsage(t *testing.T) {
	var calls atomic.Int32
	adapter, provider := subscriptionMessagesFixture(t, "worker", false, &calls)
	store, _, id := newResourceRoutedStore(t, "usage_fixture")
	provider.ID, provider.Type = "prv_usage_fixture", "usage_fixture"
	resource := findResource(t, store, id)
	s := New(store)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	s.adapterRegistry.Register(provider.Type, adapter, AdapterCapabilityChat)
	registerSubscriptionUsageHook(t, s)
	routed := RoutedCall{Routes: []RouteSelection{{Provider: provider, Resource: &resource, ProviderModel: "claude-opus-5-6"}}}
	temperature := 0.5
	req := ChatCompletionRequest{Model: "alias", Messages: []ChatMessage{{Role: "user", Content: "hello"}}, Temperature: &temperature}
	_, _, _, attempts, err := s.executeRoutedChat(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), routed, req)
	if err == nil || calls.Load() != 0 || len(attempts) != 1 || attempts[0].Usage.TotalTokens != 7 || providerResourceRequestTotal(t, store, id) != 1 {
		t.Fatalf("hook usage lost: calls=%d attempts=%d requests=%d err=%v", calls.Load(), len(attempts), providerResourceRequestTotal(t, store, id), err)
	}
}

func TestSubscriptionResponsesConversionAllowsNativeChatFallback(t *testing.T) {
	tool := map[string]any{"type": "custom", "custom": map[string]any{"name": "lookup"}}
	for _, choice := range []any{nil, "required", tool} {
		req := ChatCompletionRequest{Model: "alias", Messages: []ChatMessage{{Role: "user", Content: "hello"}}, Tools: []any{tool}, ToolChoice: choice}
		if _, err := chatToSubscriptionResponsesRequest(req); providerErrorDisposition(err) != ProviderErrorRouteSkipped {
			t.Fatalf("valid custom tool did not allow fallback: %v", err)
		}
	}
	for _, invalid := range []any{
		map[string]any{"type": "custom"},
		map[string]any{"type": false, "function": map[string]any{"name": "lookup"}},
		map[string]any{"function": map[string]any{"name": "lookup"}},
		map[string]any{"type": nil, "function": map[string]any{"name": "lookup"}},
	} {
		bad := ChatCompletionRequest{Tools: []any{invalid}, ToolChoice: "required"}
		if _, err := chatToSubscriptionResponsesRequest(bad); err == nil || providerErrorDisposition(err) == ProviderErrorRouteSkipped {
			t.Errorf("malformed declaration treated as route-specific: %v %v", invalid, err)
		}
	}
}

func registerSubscriptionUsageHook(t *testing.T, s *Server) {
	t.Helper()
	hook := pluginmeta.GatewayHookDescriptor{
		PluginID: "test.usage", HookID: "report", Stage: pluginmeta.StageProviderCall,
		Writes: []pluginmeta.GatewayDataClass{pluginmeta.DataUsage},
	}
	if err := s.gatewayChain.RegisterHook(hook); err != nil {
		t.Fatal(err)
	}
	if err := s.gatewayHooks.RegisterHandler(hook, pluginmeta.GatewayHookHandlerFunc(func(context.Context, pluginmeta.GatewayHookInput) (pluginmeta.GatewayHookResult, error) {
		return rawUsagePatch(t, Usage{PromptTokens: 7, TotalTokens: 7}), nil
	})); err != nil {
		t.Fatal(err)
	}
}
