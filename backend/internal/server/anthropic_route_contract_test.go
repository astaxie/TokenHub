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
)

func TestAnthropicLocalContractSkipsRoute(t *testing.T) {
	for _, tc := range []struct{ controls, code string }{
		{`"max_tokens":128001`, "model_output_limit_exceeded"},
		{`"max_completion_tokens":128001`, "model_output_limit_exceeded"},
		{`"thinking":{"type":"disabled"}`, "unsupported_reasoning_effort"},
		{`"reasoning":{"effort":"low"}`, "unsupported_reasoning_effort"},
		{`"reasoning_effort":"none"`, "unsupported_reasoning_effort"},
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
			addRoute := func(model string, priority int) string {
				t.Helper()
				resource, err := store.AddProviderResource(ProviderResource{ID: model, Name: model, ProviderID: provider.ID, ResourceType: ProviderResourceAPIKey, APIKey: "synthetic", Healthy: true, Status: StatusActive})
				if err != nil {
					t.Fatal(err)
				}
				store.AddRoute(ModelRoute{ModelName: "claude-alias", ProviderID: provider.ID, ProviderResourceID: resource.ID, ProviderModel: model, Status: StatusActive, Priority: priority, Weight: 100, Strategy: RouteStrategyPriorityOnly})
				return resource.ID
			}
			primary := addRoute("claude-opus-5-6", 1)
			s := NewWithConfig(store, Config{})
			t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
			checkHealth := func() {
				t.Helper()
				if after, ok := store.GetProviderResource(primary); !ok || !after.Healthy || after.FailureCount != 0 {
					t.Errorf("local validation changed primary health: healthy=%t failures=%d", after.Healthy, after.FailureCount)
				}
			}
			req := ChatCompletionRequest{Model: "claude-alias", Stream: stream, MaxTokens: 128001, Messages: []ChatMessage{{Role: "user", Content: "hello"}}}
			rejected := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", req, token)
			if rejected.Code != http.StatusBadRequest || !strings.Contains(rejected.Body, "model_output_limit_exceeded") || calls.Load() != 0 {
				t.Fatalf("expected local rejection without dispatch: %d %s calls=%d", rejected.Code, rejected.Body, calls.Load())
			}
			checkHealth()
			addRoute("claude-haiku-5-5", 2)
			req.MaxTokens = 512
			req.ToolChoice = "required"
			req.Tools = []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}}}
			ok := doJSON(t, s.Handler(), http.MethodPost, "/v1/chat/completions", req, token)
			checkHealth()
			if ok.Code != http.StatusOK || !strings.Contains(ok.Body, "fallback") || calls.Load() != 1 || (stream && !strings.Contains(ok.Body, "[DONE]")) {
				t.Fatalf("expected one compatible fallback: %d %s calls=%d", ok.Code, ok.Body, calls.Load())
			}
		})
	}
}
