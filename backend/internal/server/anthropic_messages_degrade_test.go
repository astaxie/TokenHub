package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestAnthropicMessagesDegradesUnrepresentableBlocksForOpenAI(t *testing.T) {
	// Claude Code returns a document block after reading a PDF. An
	// OpenAI-compatible upstream cannot carry one, and rejecting the request
	// would leave the block in history so every later turn fails too.
	const pdfData = "JVBERi0xLjQKJcOkw7zDtsOfCg=="
	var mu sync.Mutex
	var upstreamRequests []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if err := decoder.Decode(&payload); err != nil {
			t.Errorf("decode upstream request: %v", err)
			return
		}
		mu.Lock()
		upstreamRequests = append(upstreamRequests, payload)
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		_, _ = io.WriteString(w, `{
			"id":"chatcmpl_degraded",
			"choices":[{"index":0,"message":{"role":"assistant","content":"The PDF was not readable."},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}
		}`)
	}))
	defer upstream.Close()

	handler, _, secret := newAnthropicGateway(t, upstream.URL, ProviderOpenAICompatible)
	resp := doAnthropicRequest(t, handler, "/v1/messages", map[string]any{
		"model":      "claude-tokenhub-test",
		"max_tokens": 1024,
		"messages": []any{
			map[string]any{"role": "user", "content": "Read the attached report."},
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "tool_use", "id": "toolu_pdf", "name": "Read", "input": map[string]any{"file_path": "report.pdf"}},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{
						"type":        "tool_result",
						"tool_use_id": "toolu_pdf",
						"content": []any{
							map[string]any{"type": "document", "source": map[string]any{"type": "base64", "media_type": "application/pdf", "data": pdfData}},
						},
					},
					map[string]any{"type": "document", "source": map[string]any{"type": "base64", "media_type": "application/pdf", "data": pdfData}},
				},
			},
		},
	}, "Bearer "+secret, "")
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.Code, resp.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(upstreamRequests) != 1 {
		t.Fatalf("expected one upstream request, got %d", len(upstreamRequests))
	}
	messages, _ := upstreamRequests[0]["messages"].([]any)
	if len(messages) != 4 {
		t.Fatalf("expected user, assistant, tool and user messages, got %#v", messages)
	}
	toolMessage, _ := messages[2].(map[string]any)
	if toolMessage["role"] != "tool" || toolMessage["tool_call_id"] != "toolu_pdf" {
		t.Fatalf("expected the tool result to stay a tool message, got %#v", toolMessage)
	}
	toolContent, _ := toolMessage["content"].(string)
	if !strings.Contains(toolContent, "document block omitted") {
		t.Fatalf("expected an omission marker in the tool result, got %q", toolContent)
	}
	userMessage, _ := messages[3].(map[string]any)
	userContent, _ := userMessage["content"].(string)
	if !strings.Contains(userContent, "document block omitted") {
		t.Fatalf("expected an omission marker in the user message, got %q", userContent)
	}
	encoded, err := json.Marshal(upstreamRequests[0])
	if err != nil {
		t.Fatalf("marshal upstream request: %v", err)
	}
	if strings.Contains(string(encoded), pdfData) {
		t.Fatalf("degraded payload must not forward the original document bytes: %s", encoded)
	}
}

func TestAnthropicMessagesDegradesNonTextSystemBlocksForOpenAI(t *testing.T) {
	// Claude Code's memory hooks inject non-text system blocks after context
	// compaction. A 400 here rejects the whole turn and, because the block stays
	// in the conversation, every later turn fails at the same place too.
	var mu sync.Mutex
	var upstreamRequests []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if err := decoder.Decode(&payload); err != nil {
			t.Errorf("decode upstream request: %v", err)
			return
		}
		mu.Lock()
		upstreamRequests = append(upstreamRequests, payload)
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		_, _ = io.WriteString(w, `{
			"id":"chatcmpl_system",
			"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}
		}`)
	}))
	defer upstream.Close()

	handler, _, secret := newAnthropicGateway(t, upstream.URL, ProviderOpenAICompatible)
	resp := doAnthropicRequest(t, handler, "/v1/messages", map[string]any{
		"model":      "claude-tokenhub-test",
		"max_tokens": 1024,
		"system": []any{
			map[string]any{"type": "text", "text": "You are a helpful assistant."},
			map[string]any{"type": "document", "source": map[string]any{"type": "text", "data": "JVBERi0xLjQKJcOkw7zDtsOfCg"}},
		},
		"messages": []any{
			map[string]any{"role": "user", "content": "hello"},
		},
	}, "Bearer "+secret, "")
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.Code, resp.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(upstreamRequests) != 1 {
		t.Fatalf("expected one upstream request, got %d", len(upstreamRequests))
	}
	messages, _ := upstreamRequests[0]["messages"].([]any)
	if len(messages) == 0 {
		t.Fatalf("expected a system message upstream, got %#v", messages)
	}
	systemMessage, _ := messages[0].(map[string]any)
	systemContent, _ := systemMessage["content"].(string)
	if !strings.Contains(systemContent, "You are a helpful assistant.") {
		t.Fatalf("expected the text system block to survive, got %q", systemContent)
	}
	if !strings.Contains(systemContent, "document block omitted") {
		t.Fatalf("expected an omission marker for the non-text block, got %q", systemContent)
	}
}

func TestAnthropicMessagesRejectsMalformedContentBlockTypes(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("malformed content must not reach the upstream")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	handler, _, secret := newAnthropicGateway(t, upstream.URL, ProviderOpenAICompatible)

	for _, tc := range []struct {
		name  string
		block map[string]any
	}{
		{"missing", map[string]any{}},
		{"non-string", map[string]any{"type": 42}},
		{"empty", map[string]any{"type": ""}},
		{"whitespace", map[string]any{"type": " \t\n"}},
	} {
		for _, path := range []string{"system", "user", "tool_result"} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				request := map[string]any{
					"model": "claude-tokenhub-test", "max_tokens": 1024,
					"messages": []any{map[string]any{"role": "user", "content": "hello"}},
				}
				switch path {
				case "system":
					request["system"] = []any{tc.block}
				case "user":
					request["messages"] = []any{map[string]any{"role": "user", "content": []any{tc.block}}}
				case "tool_result":
					request["messages"] = []any{map[string]any{"role": "user", "content": []any{
						map[string]any{"type": "tool_result", "tool_use_id": "toolu_test", "content": []any{tc.block}},
					}}}
				}
				resp := doAnthropicRequest(t, handler, "/v1/messages", request, "Bearer "+secret, "")
				if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), `"code":"invalid_content_block"`) {
					t.Fatalf("expected invalid_content_block HTTP 400, got %d: %s", resp.Code, resp.Body.String())
				}
			})
		}
	}
}
