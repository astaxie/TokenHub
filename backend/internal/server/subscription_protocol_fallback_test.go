package server

import (
	"bytes"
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
)

func TestGoogleSubscriptionInvalidMessagesDoesNotChargeRPM(t *testing.T) {
	for _, kind := range []string{providerGeminiCLISubscription, providerAntigravitySubscription} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", kind, stream), func(t *testing.T) {
				var calls atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if googleSubscriptionTestProject(w, r) {
						return
					}
					calls.Add(1)
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, `data: {"response":{"candidates":[{"content":{"parts":[{"text":"served"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}}

`)
				}))
				defer upstream.Close()
				store, key, id := newResourceRoutedStore(t, "google_test")
				if err := store.db.Model(&ProviderResource{}).Where("id = ?", id).Updates(map[string]any{"rate_limit_rpm": 1, "base_url": upstream.URL}).Error; err != nil {
					t.Fatal(err)
				}
				s := New(store)
				t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
				a := googleSubscriptionTestAdapter(upstream, kind)
				provider, _ := store.GetProvider("prv_google_test")
				provider.APIKey = "test"
				if _, err := store.UpdateProvider(provider.ID, provider); err != nil {
					t.Fatal(err)
				}
				descriptor := providerPluginDescriptorWithRouteProtocol("test.google", "Google test", "google_test", AdapterCapabilityChat, providerRouteProtocolChatCompletions)
				if err := s.adapterRegistry.RegisterPlugin(descriptor, AdapterRegistration{Type: "google_test", Adapter: a, Capabilities: []AdapterCapability{AdapterCapabilityChat, AdapterCapabilityChatStream}}); err != nil {
					t.Fatal(err)
				}
				payload := map[string]any{"model": "gpt-4.1-mini", "messages": []any{map[string]any{"role": "user", "content": "hello"}}, "max_tokens": 64, "stream": stream, "tool_choice": map[string]any{"type": "any"}}
				bad := doJSON(t, s.Handler(), http.MethodPost, "/v1/messages", payload, key)
				if bad.Code != 400 || !strings.Contains(bad.Body, "unsupported_tool_choice") || calls.Load() != 0 || providerResourceRequestTotal(t, store, id) != 0 {
					t.Errorf("bad %d rpm=%d calls=%d %.175s", bad.Code, providerResourceRequestTotal(t, store, id), calls.Load(), bad.Body)
				}
				delete(payload, "tool_choice")
				good := doJSON(t, s.Handler(), http.MethodPost, "/v1/messages", payload, key)
				if good.Code != 200 || !strings.Contains(good.Body, "served") || calls.Load() != 1 || providerResourceRequestTotal(t, store, id) != 1 {
					t.Fatalf("good %d calls=%d %.165s", good.Code, calls.Load(), good.Body)
				}
				var n int64
				if err := store.db.Model(&RouteAttemptLog{}).Where("invoked = ?", true).Count(&n).Error; err != nil || n != 1 {
					t.Fatalf("attempts=%d %v", n, err)
				}
			})
		}
	}
}

func TestWorkerResponsesMapsLongForcedFunctionNames(t *testing.T) {
	name := strings.Repeat("long_", 19) + "lookup"
	names := codexToolNameMap([]string{name})
	mapped := names[name]
	if mapped == name || len(mapped) > 64 {
		t.Fatal("test requires a shortened name")
	}
	for _, stream := range []bool{false, true} {
		tool := map[string]any{"type": "function", "function": map[string]any{"name": name}}
		for _, choice := range []any{"required", tool} {
			a, p := subscriptionWorkerJSONFixture(t, "responses", "")
			a.Definition = subscriptionWorkerDefinition{"factory", "Factory"}
			events := codexCompatibilityRouteSSE(t, mapped)
			a.Pool.start = func(_ *http.Client, auth string, _ func(context.Context, string, string) error) (*subscriptionWorkerProcess, error) {
				return fakeSubscriptionProcess(auth, func(cmd map[string]any) []subscriptionWorkerEvent {
					if cmd["operation"] == "models" {
						return []subscriptionWorkerEvent{{Event: "result", Result: json.RawMessage(`{"models":[{"id":"m","protocol":"responses","capabilities":{"toolcall":true}}]}`)}}
					}
					body, _ := cmd["body"].(map[string]any)
					tools, _ := body["tools"].([]any)
					want := "required"
					if choice != "required" {
						want = mapped
					}
					got, _ := body["tool_choice"].(string)
					if object, ok := body["tool_choice"].(map[string]any); ok {
						got, _ = object["name"].(string)
					}
					if len(tools) != 1 || tools[0].(map[string]any)["name"] != mapped || got != want {
						t.Errorf("unexpected tool mapping %v", body)
					}
					return []subscriptionWorkerEvent{{Event: "response", Status: 200, Headers: http.Header{"Content-Type": []string{"text/event-stream"}}}, {Event: "chunk", Data: base64.StdEncoding.EncodeToString([]byte(events))}, {Event: "end"}}
				}), nil
			}
			req := ChatCompletionRequest{Model: "alias", Messages: []ChatMessage{{Role: "user", Content: "hi"}}, Tools: []any{tool}, ToolChoice: choice, Stream: stream}
			var buf bytes.Buffer
			var err error
			if stream {
				_, err = a.ChatStream(t.Context(), p, "m", req, &buf)
			} else {
				var result any
				result, _, err = a.Chat(t.Context(), p, "m", req)
				if err == nil {
					err = json.NewEncoder(&buf).Encode(result)
				}
			}
			if err != nil || !strings.Contains(buf.String(), name) {
				t.Errorf("stream=%t choice=%T err=%v response=%.155s", stream, choice, err, buf.String())
			}
		}
	}
}

func TestCopilotMessagesRejectsUnsupportedEffortBeforeInference(t *testing.T) {
	for _, stream := range []bool{false, true} {
		var calls atomic.Int32
		adapter, _ := copilotSubscriptionFixture(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/token":
				_, _ = fmt.Fprintf(w, `{"token":"session","expires_at":%d}`, time.Now().Add(time.Hour).Unix())
			case "/models":
				_, _ = io.WriteString(w, `{"data":[{"id":"claude-opus-5-6","supported_endpoints":["/v1/messages"],"capabilities":{"type":"chat"}},{"id":"fallback","supported_endpoints":["/chat/completions"],"capabilities":{"type":"chat"}}]}`)
			case "/chat/completions":
				calls.Add(1)
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"served"},"finish_reason":"stop"}]}

data: [DONE]

`)
				} else {
					_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"served"}}]}`)
				}
			default:
				t.Errorf("incompatible inference to %s", r.URL.Path)
				w.WriteHeader(400)
			}
		})
		adapter.RefreshCredentials = func(context.Context, string, bool) (ProviderResourceCredentials, error) {
			return ProviderResourceCredentials{AccessToken: "synthetic"}, nil
		}
		store, key, id := newResourceRoutedStore(t, "copilot_test")
		if err := store.db.Model(&ProviderResource{}).Where("id = ?", id).Update("rate_limit_rpm", 1).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.db.Model(&ModelRoute{}).Where("provider_id = ?", "prv_copilot_test").Update("provider_model", "claude-opus-5-6").Error; err != nil {
			t.Fatal(err)
		}
		store.AddRoute(ModelRoute{ModelName: "gpt-4.1-mini", ProviderID: "prv_copilot_test", ProviderResourceID: id, ProviderModel: "fallback", Status: StatusActive, Priority: 2, Weight: 100, Strategy: RouteStrategyPriorityOnly})
		s := New(store)
		t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
		s.adapterRegistry.Register("copilot_test", adapter, AdapterCapabilityChat, AdapterCapabilityChatStream)
		resp := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", map[string]any{"model": "gpt-4.1-mini", "stream": stream, "messages": []any{map[string]any{"role": "user", "content": "hi"}}, "reasoning_effort": "none"}, key)
		if resp.Code != 200 || !strings.Contains(resp.Body, "served") || calls.Load() != 1 || providerResourceRequestTotal(t, store, id) != 1 {
			t.Errorf("stream=%t status=%d calls=%d %.205s", stream, resp.Code, calls.Load(), resp.Body)
		}
	}
}
