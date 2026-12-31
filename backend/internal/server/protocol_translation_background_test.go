package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBackgroundResponsesTranslatesToChatOnlyUpstream(t *testing.T) {
	var captured capturedHTTPRequests
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			writeUpstreamJSON(w, map[string]any{"data": []any{}})
			return
		}
		captured.capture(t, r)
		writeUpstreamJSON(w, map[string]any{
			"id":      "chatcmpl_background",
			"object":  "chat.completion",
			"created": 1,
			"model":   "DeepSeek-V4.1-Flash-1214-TP4",
			"choices": []any{map[string]any{
				"index":         0,
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "translated background reply"},
			}},
			"usage": map[string]any{"prompt_tokens": 3, "completion_tokens": 4, "total_tokens": 7},
		})
	}))
	defer upstream.Close()

	config := responseJobTestConfig()
	store := NewMemoryStoreWithConfig(config)
	project := store.CreateProject(Project{Name: "Background Protocol Translation", Status: StatusActive})
	_, secret, err := store.CreateAPIKey(project.ID, APIKey{
		Name:    "background-protocol-key",
		Allowed: []string{"deepseek-background"},
		Status:  StatusActive,
	}, "thk_background_protocol_translation")
	if err != nil {
		t.Fatal(err)
	}
	store.AddModel(Model{
		Name:         "deepseek-background",
		Modality:     "chat",
		Capabilities: []string{"chat", "tools"},
		Status:       StatusActive,
	})
	provider := store.AddProvider(Provider{
		ID:      "prv_background_translation",
		Name:    "Chat-only DeepSeek",
		Type:    ProviderOpenAICompatible,
		BaseURL: upstream.URL + "/v1",
		APIKey:  "upstream-secret",
		Status:  StatusActive,
		Healthy: true,
		Options: map[string]string{"upstream_protocol": string(UpstreamProtocolOpenAIChat)},
	})
	store.AddRoute(ModelRoute{
		ID:            "route_background_translation",
		ModelName:     "deepseek-background",
		ProviderID:    provider.ID,
		ProviderModel: "DeepSeek-V4.1-Flash-1214-TP4",
		Priority:      1,
		Weight:        100,
		Status:        StatusActive,
		Strategy:      RouteStrategyPriorityOnly,
	})

	server := NewWithConfig(store, config)
	t.Cleanup(func() { _ = server.Shutdown(context.Background()) })

	response := doJSON(t, server.Handler(), http.MethodPost, "/v1/responses", map[string]any{
		"model":      "deepseek-background",
		"input":      "translate this in the background",
		"background": true,
	}, secret)
	if response.Code != http.StatusOK {
		t.Fatalf("background submission failed: %d %s", response.Code, response.Body)
	}
	submitted := decodeResponseBody(t, response.Body)
	id, _ := submitted["id"].(string)
	if id == "" {
		t.Fatalf("background submission returned no id: %s", response.Body)
	}

	completed := waitForResponseJobStatus(t, server.Handler(), secret, id, "completed")
	if completed["output_text"] != "translated background reply" {
		t.Fatalf("background translation lost output: %#v", completed)
	}
	usage, _ := completed["usage"].(map[string]any)
	if int64FromAny(usage["total_tokens"]) != 7 {
		t.Fatalf("background translation usage = %#v", usage)
	}

	captured.mu.Lock()
	requestCount := len(captured.requests)
	if requestCount == 0 {
		captured.mu.Unlock()
		t.Fatal("background translation did not call the Chat Completions upstream")
	}
	method := captured.method[0]
	path := captured.path[0]
	body := captured.requests[0]
	captured.mu.Unlock()
	if method != http.MethodPost || path != "/v1/chat/completions" {
		t.Fatalf("upstream request = %s %s", method, path)
	}
	if body["model"] != "DeepSeek-V4.1-Flash-1214-TP4" {
		t.Fatalf("upstream model = %#v", body["model"])
	}
	messages, _ := anySlice(body["messages"])
	if len(messages) != 1 || messages[0].(map[string]any)["content"] != "translate this in the background" {
		t.Fatalf("upstream messages = %#v", body["messages"])
	}
}
