package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRequestInputLimitConfig(t *testing.T) {
	const key = "TOKENHUB_MAX_REQUEST_INPUT_TOKENS"
	for _, tc := range []struct {
		value string
		want  int
	}{
		{"unset", 0}, {"0", 0}, {"123", 123}, {"-1", 0}, {"bad", 0},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv(key, tc.value)
			if tc.value == "unset" {
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}
			if got := ConfigFromEnv().MaxRequestInputTokens; got != tc.want {
				t.Fatalf("limit = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestEstimateRequestInputTokens(t *testing.T) {
	widePadding := strings.Repeat("\u3000", 256)
	media := strings.Repeat("AAAA", 1024)
	parts := `[{"type":"input_text","text":"four"},{"type":"input_image","image_url":"data:image/png;base64,` + media + `"},{"type":"input_audio","input_audio":{"data":"` + media + `","format":"wav"}}]`
	chatParts := strings.NewReplacer("input_text", "text", "input_image", "image_url").Replace(parts)
	for _, tc := range []struct {
		name string
		body string
		want int64
	}{
		{"empty", `{"input":""}`, 0},
		{"spaces", `{"input":"  "}`, 1},
		{"padded ascii", `{"input":"    a    "}`, 3},
		{"leading wide padding", `{"input":"` + widePadding + `Q"}`, 257},
		{"trailing wide padding", `{"input":"Q` + widePadding + `"}`, 257},
		{"ascii", `{"input":"abcde"}`, 2},
		{"words", `{"input":"a b c"}`, 3},
		{"wide", `{"input":"中文测试"}`, 4},
		{"fullwidth", `{"input":"ＡＢＣ"}`, 3},
		{"mixed", `{"input":"a中b文cd"}`, 3},
		{"instructions", `{"instructions":"four","input":"test","max_output_tokens":999999}`, 2},
		{"functions", `{"input":[{"type":"function_call","arguments":"12345"},{"type":"function_call_output","output":"result"}]}`, 4},
		{"tools", `{"tools":[{"type":"function","name":"test"}]}`, 9},
		{"schema", `{"text":{"format":{"type":"json_schema"}}}`, 9},
		{"media", `{"input":[{"role":"user","content":` + parts + `}]}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req ResponsesRequest
			var compact map[string]json.RawMessage
			for _, target := range []any{&req, &compact} {
				if err := json.Unmarshal([]byte(tc.body), target); err != nil {
					t.Fatal(err)
				}
			}
			for _, request := range []any{req, compact} {
				if got := estimateRequestInputTokens(request); got != tc.want {
					t.Fatalf("%T estimate = %d, want %d", request, got, tc.want)
				}
			}
		})
	}
	for _, tc := range []struct {
		body string
		want int64
	}{
		{`{"messages":[{"role":"user","content":` + chatParts + `}],"max_completion_tokens":999999}`, 1},
		{`{"messages":[{"role":"tool","content":"result"}],"max_tokens":999999}`, 2},
		{`{"messages":[{"role":"assistant","content":null,"refusal":"` + strings.Repeat("中", 256) + `"}]}`, 256},
		{`{"messages":[{"role":"assistant","content":null,"refusal":"` + strings.Repeat(`\u4e2d`, 256) + `"}]}`, 256},
		{`{"messages":[{"role":"assistant","content":"four","refusal":null}]}`, 1},
		{`{"messages":[{"role":"assistant","tool_calls":[{"function":{"arguments":"12345"}}]}]}`, 9},
		{`{"tools":[{"type":"function","name":"test"}]}`, 9},
		{`{"functions":[{"name":"test"}]}`, 5},
		{`{"functions":[{"name":"test"}],"function_call":{"name":"test"}}`, 9},
		{`{"response_format":{"type":"json_schema"}}`, 6},
	} {
		var req ChatCompletionRequest
		if err := json.Unmarshal([]byte(tc.body), &req); err != nil {
			t.Fatal(err)
		}
		if got := estimateRequestInputTokens(req); got != tc.want {
			t.Errorf("chat estimate = %d, want %d", got, tc.want)
		}
	}
}

func TestEstimateRequestInputTokensSkipsInlineFiles(t *testing.T) {
	fileData := `"data:application/pdf;base64,` + strings.Repeat("JVBERi0xLjQK", 342) + `"`
	responses := `{"input":[{"role":"user","content":[{"type":"input_text","text":"hi"},{"type":"input_file","filename":"test.pdf","file_data":` + fileData + `}]}]}`
	chat := `{"messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"file","file":{"filename":"test.pdf","file_data":` + fileData + `}}]}]}`
	var responsesReq ResponsesRequest
	var compact map[string]json.RawMessage
	var chatReq ChatCompletionRequest
	for _, tc := range []struct {
		body   string
		target any
	}{{responses, &responsesReq}, {responses, &compact}, {chat, &chatReq}} {
		if err := json.Unmarshal([]byte(tc.body), tc.target); err != nil {
			t.Fatal(err)
		}
	}
	for _, request := range []any{responsesReq, compact, chatReq} {
		if got := estimateRequestInputTokens(request); got != 1 {
			t.Errorf("%T estimate = %d, want 1 for the text part only", request, got)
		}
	}
}

func TestRequestInputLimitBeforeRouting(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "upstream-model-0" {
			t.Errorf("expected primary route, model=%q err=%v", req.Model, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-ok","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	server, secret := newMetricsFailoverGateway(t, upstream.URL, upstream.URL)
	server.config.MaxRequestInputTokens = 2
	store := server.store.(*GormStore)
	store.failureThreshold = 2
	handler := server.Handler()
	const chat = "/v1/chat/completions"
	const responses = "/v1/responses"
	const prefix = `{"model":"metrics-failover-model",`
	const oversized = prefix + `"messages":[{"role":"user","content":"sensitive"}]`
	const input = prefix + `"input":"sensitive"`
	const short = prefix + `"messages":[{"role":"user","content":"hi"}],`
	const schema = `{"name":"lookup","description":"sensitive ` + "中文" + `","parameters":{"type":"object"}}`
	for _, tc := range []struct {
		path string
		body string
		code string
	}{
		{chat, oversized + `}`, "input_tokens_exceeded"},
		{chat, oversized + `,"stream":true}`, "input_tokens_exceeded"},
		{responses, input + `}`, "input_tokens_exceeded"},
		{responses, input + `,"stream":true}`, "input_tokens_exceeded"},
		{responses, input + `,"background":true}`, "input_tokens_exceeded"},
		{responses + "/compact", input + `}`, "input_tokens_exceeded"},
		{chat, short + `"tools":[{"type":"function","function":` + schema + `}]}`, "input_tokens_exceeded"},
		{chat, short + `"functions":[` + schema + `]}`, "input_tokens_exceeded"},
		{chat, `{"messages":[{"content":"sensitive"}]}`, "missing_model"},
		{responses, `{"input":"sensitive"}`, "missing_model"},
		{responses + "/compact", `{"input":"sensitive"}`, "missing_model"},
		{chat, oversized, "invalid_request"},
	} {
		attempts := 1
		if tc.code == "input_tokens_exceeded" {
			attempts = int(store.failureThreshold) + 1
		}
		for range attempts {
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer "+secret)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			var result struct {
				Error struct{ Code, Message string }
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 400 || result.Error.Code != tc.code {
				t.Fatalf("%s expected %s, got %d %s", tc.path, tc.code, w.Code, w.Body)
			}
			msg := result.Error.Message
			if tc.code == "input_tokens_exceeded" && (!strings.Contains(msg, "limit of 2 tokens") || strings.Contains(msg, "sensitive")) {
				t.Fatalf("unexpected limit message %q", msg)
			}
		}
	}
	var jobs int64
	if err := store.db.Model(&ResponseJob{}).Count(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	if logs := store.ListRequestLogs(); calls.Load() != 0 || jobs != 0 || len(logs) != 0 {
		t.Fatalf("unexpected calls=%d jobs=%d logs=%d", calls.Load(), jobs, len(logs))
	}
	resource := findResource(t, store, "rsrc_metrics_0")
	if resource.FailureCount != 0 || resource.CooldownUntil != nil || !resource.Healthy {
		t.Fatalf("breaker changed: failures=%d cooldown=%v healthy=%v", resource.FailureCount, resource.CooldownUntil, resource.Healthy)
	}
	atLimit := prefix + `"messages":[{"role":"user","content":"12345678"}],"max_tokens":8192}`
	resp := doJSON(t, handler, http.MethodPost, chat, json.RawMessage(atLimit), secret)
	if resp.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("at limit: %d %s, calls=%d", resp.Code, resp.Body, calls.Load())
	}
	// A Chat file part's inline data is not text, so only "hi" counts toward the limit.
	fileData := `"data:application/pdf;base64,` + strings.Repeat("JVBERi0xLjQK", 342) + `"`
	withFile := prefix + `"messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"file","file":{"filename":"test.pdf","file_data":` + fileData + `}}]}]}`
	resp = doJSON(t, handler, http.MethodPost, chat, json.RawMessage(withFile), secret)
	if resp.Code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("chat file: %d %s, calls=%d", resp.Code, resp.Body, calls.Load())
	}
	server.config.MaxRequestInputTokens = 0
	resp = doJSON(t, handler, http.MethodPost, chat, json.RawMessage(oversized+`}`), secret)
	if resp.Code != http.StatusOK || calls.Load() != 3 {
		t.Fatalf("disabled: %d %s, calls=%d", resp.Code, resp.Body, calls.Load())
	}
}

func TestEstimateRequestInputTokensDecodesEscapedSchemas(t *testing.T) {
	description := strings.Repeat("中", 512)
	escaped := strings.Repeat(`\u4e2d`, 512)
	body := func(text string) string {
		return `{"input":"hi","tools":[{"type":"function","name":"lookup","description":"` + text + `","parameters":{"type":"object"}}],` +
			`"text":{"format":{"type":"json_schema","name":"` + text + `"}}}`
	}
	estimates := map[string]int64{}
	for name, raw := range map[string]string{"literal": body(description), "escaped": body(escaped)} {
		var req ResponsesRequest
		var compact map[string]json.RawMessage
		for _, target := range []any{&req, &compact} {
			if err := json.Unmarshal([]byte(raw), target); err != nil {
				t.Fatal(err)
			}
		}
		for _, request := range []any{req, compact} {
			key := fmt.Sprintf("%s/%T", name, request)
			estimates[key] = estimateRequestInputTokens(request)
		}
	}
	want := estimates["literal/server.ResponsesRequest"]
	if want == 0 {
		t.Fatalf("missing literal estimate: %v", estimates)
	}
	for key, got := range estimates {
		if got != want {
			t.Fatalf("%s estimate = %d, want %d (all: %v)", key, got, want, estimates)
		}
	}
}

func TestRequestInputLimitEscapedResponsesSchemas(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-ok","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	server, secret := newMetricsFailoverGateway(t, upstream.URL, upstream.URL)
	server.config.MaxRequestInputTokens = 600
	handler := server.Handler()
	for _, text := range []string{strings.Repeat("中", 512), strings.Repeat(`\u4e2d`, 512)} {
		body := `{"model":"metrics-failover-model","input":"hi","tools":[{"type":"function","name":"lookup","description":"` + text + `","parameters":{"type":"object"}}]}`
		for _, path := range []string{"/v1/responses", "/v1/responses/compact"} {
			r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+secret)
			r.Header.Set("Content-Type", "application/json")
			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, r)
			if strings.Contains(resp.Body.String(), "input_tokens_exceeded") {
				t.Fatalf("%s rejected equivalent schema: %d %s", path, resp.Code, resp.Body)
			}
		}
	}
	server.config.MaxRequestInputTokens = 500
	for _, text := range []string{strings.Repeat("中", 512), strings.Repeat(`\u4e2d`, 512)} {
		body := `{"model":"metrics-failover-model","input":"hi","tools":[{"type":"function","name":"lookup","description":"` + text + `","parameters":{"type":"object"}}]}`
		for _, path := range []string{"/v1/responses", "/v1/responses/compact"} {
			r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+secret)
			r.Header.Set("Content-Type", "application/json")
			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, r)
			if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "input_tokens_exceeded") {
				t.Fatalf("%s expected input_tokens_exceeded: %d %s", path, resp.Code, resp.Body)
			}
		}
	}
}

func TestRequestInputLimitCountsPadding(t *testing.T) {
	var calls atomic.Int32
	var received atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 1 {
			t.Errorf("unexpected upstream request: messages=%d err=%v", len(req.Messages), err)
		} else if content, ok := req.Messages[0].Content.(string); ok {
			received.Store(content)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-ok","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	server, secret := newMetricsFailoverGateway(t, upstream.URL, upstream.URL)
	handler := server.Handler()
	padding := strings.Repeat("\u3000", 256)
	for _, content := range []string{padding + "Q", "Q" + padding} {
		body := json.RawMessage(`{"model":"metrics-failover-model","messages":[{"role":"user","content":"` + content + `"}]}`)
		before := calls.Load()
		for _, limit := range []int{32, 256} {
			server.config.MaxRequestInputTokens = limit
			resp := doJSON(t, handler, http.MethodPost, "/v1/chat/completions", body, secret)
			if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body, `"input_tokens_exceeded"`) || calls.Load() != before {
				t.Fatalf("limit %d: got %d calls=%d %s", limit, resp.Code, calls.Load()-before, resp.Body)
			}
		}
		server.config.MaxRequestInputTokens = 257
		resp := doJSON(t, handler, http.MethodPost, "/v1/chat/completions", body, secret)
		if resp.Code != http.StatusOK || calls.Load() != before+1 {
			t.Fatalf("limit 257: got %d calls=%d %s", resp.Code, calls.Load()-before, resp.Body)
		}
		if got, _ := received.Load().(string); got != content {
			t.Fatalf("upstream received %d bytes, want %d unchanged", len(got), len(content))
		}
	}
}

func TestRequestInputLimitCountsAssistantRefusal(t *testing.T) {
	var calls atomic.Int32
	var received atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Messages []struct{ Refusal string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 3 {
			t.Errorf("unexpected upstream request: messages=%d err=%v", len(req.Messages), err)
		} else {
			received.Store(req.Messages[1].Refusal)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-ok","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	server, secret := newMetricsFailoverGateway(t, upstream.URL, upstream.URL)
	handler := server.Handler()
	refusal := strings.Repeat("中", 256)
	body := json.RawMessage(`{"model":"metrics-failover-model","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":null,"refusal":"` + refusal + `"},{"role":"user","content":"why"}]}`)
	// The two short user turns add one token each.
	for _, limit := range []int{32, 257} {
		server.config.MaxRequestInputTokens = limit
		resp := doJSON(t, handler, http.MethodPost, "/v1/chat/completions", body, secret)
		if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body, `"input_tokens_exceeded"`) || calls.Load() != 0 {
			t.Fatalf("limit %d: got %d calls=%d %s", limit, resp.Code, calls.Load(), resp.Body)
		}
	}
	server.config.MaxRequestInputTokens = 258
	resp := doJSON(t, handler, http.MethodPost, "/v1/chat/completions", body, secret)
	if resp.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("limit 258: got %d calls=%d %s", resp.Code, calls.Load(), resp.Body)
	}
	if got, _ := received.Load().(string); got != refusal {
		t.Fatalf("upstream received a %d byte refusal, want %d", len(got), len(refusal))
	}
}
