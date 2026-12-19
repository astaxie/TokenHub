package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func newProtocolTranslationGatewayServer(
	t *testing.T,
	upstreamURL string,
	providerType string,
	providerModel string,
	publicModel string,
	options map[string]string,
	modelMetadata map[string]string,
) (*Server, *GormStore, string) {
	t.Helper()
	store := NewMemoryStore()
	project := store.CreateProject(Project{Name: "Protocol Translation Project", Status: StatusActive})
	_, secret, err := store.CreateAPIKey(project.ID, APIKey{
		Name:    "protocol-translation-key",
		Allowed: []string{publicModel},
		Status:  StatusActive,
	}, "thk_protocol_translation")
	if err != nil {
		t.Fatal(err)
	}
	store.AddModel(Model{
		Name:                publicModel,
		Modality:            "chat",
		Capabilities:        []string{"chat", "tools", "reasoning"},
		SupportedParameters: []string{"max_tokens", "tools", "reasoning"},
		Status:              StatusActive,
		Metadata:            modelMetadata,
	})
	provider := store.AddProvider(Provider{
		ID:      "prv_protocol_translation",
		Name:    "Protocol Translation Provider",
		Type:    providerType,
		BaseURL: upstreamURL,
		APIKey:  "upstream-secret",
		Status:  StatusActive,
		Healthy: true,
		Options: options,
	})
	store.AddRoute(ModelRoute{
		ID:            "route_protocol_translation",
		ModelName:     publicModel,
		ProviderID:    provider.ID,
		ProviderModel: providerModel,
		Priority:      1,
		Weight:        100,
		Status:        StatusActive,
		Strategy:      RouteStrategyPriorityOnly,
	})
	server := New(store)
	t.Cleanup(func() { _ = server.Shutdown(context.Background()) })
	return server, store, secret
}

type capturedHTTPRequests struct {
	mu       sync.Mutex
	method   []string
	path     []string
	requests []map[string]any
}

func (c *capturedHTTPRequests) capture(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var body map[string]any
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		t.Errorf("decode upstream request: %v", err)
	}
	c.mu.Lock()
	c.method = append(c.method, r.Method)
	c.path = append(c.path, r.URL.Path)
	c.requests = append(c.requests, body)
	c.mu.Unlock()
	return body
}

func (c *capturedHTTPRequests) at(index int) (string, string, map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.method[index], c.path[index], c.requests[index]
}

func writeUpstreamJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("content-type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

func writeUpstreamSSE(w http.ResponseWriter, frames []string) {
	w.Header().Set("content-type", "text/event-stream")
	_, _ = io.WriteString(w, strings.Join(frames, ""))
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func decodeResponseBody(t *testing.T, body string) map[string]any {
	t.Helper()
	var decoded map[string]any
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("decode response %q: %v", body, err)
	}
	return decoded
}

func responsesSSEEvents(t *testing.T, body string) []map[string]any {
	t.Helper()
	events := newSSEDecoder(strings.NewReader(body))
	result := []map[string]any{}
	for {
		event, err := events.Next()
		if err == io.EOF {
			return result
		}
		if err != nil {
			t.Fatalf("read SSE: %v", err)
		}
		payload, err := decodeSSEData(event)
		if err != nil {
			t.Fatalf("decode SSE event %q: %v", event.Raw, err)
		}
		if payload != nil {
			result = append(result, payload)
		}
	}
}

func responseOutputTypes(response map[string]any) []string {
	output, _ := anySlice(response["output"])
	types := make([]string, 0, len(output))
	for _, rawItem := range output {
		item, _ := rawItem.(map[string]any)
		types = append(types, testMapString(item, "type"))
	}
	return types
}

func testMapString(values map[string]any, key string) string {
	if values == nil {
		return ""
	}
	value, _ := values[key].(string)
	return value
}

func TestResponsesToChatOnlyOpenAIUpstream(t *testing.T) {
	var captured capturedHTTPRequests
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := captured.capture(t, r)
		stream, _ := body["stream"].(bool)
		if stream {
			writeUpstreamSSE(w, []string{
				"data: {\"id\":\"chatcmpl_stream\",\"created\":1,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"streamed from chat\"}}]}\n\n",
				"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_stream\",\"type\":\"function\",\"function\":{\"name\":\"lookup\",\"arguments\":\"{\\\"q\\\":\\\"z\\\"}\"}}]}}]}\n\n",
				"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\n",
				"data: [DONE]\n\n",
			})
			return
		}
		writeUpstreamJSON(w, map[string]any{
			"id":      "chatcmpl_1",
			"object":  "chat.completion",
			"created": 1,
			"model":   "DeepSeek-V4.1-Flash-1214-TP4",
			"choices": []any{map[string]any{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": "hello from chat",
					"tool_calls": []any{map[string]any{
						"id":       "call_1",
						"type":     "function",
						"function": map[string]any{"name": "lookup", "arguments": `{"q":"x"}`},
					}},
				},
				"finish_reason": "tool_calls",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 3, "total_tokens": 13},
		})
	}))
	defer upstream.Close()

	server, _, secret := newProtocolTranslationGatewayServer(
		t,
		upstream.URL+"/v1",
		ProviderOpenAICompatible,
		"DeepSeek-V4.1-Flash-1214-TP4",
		"DeepSeek-V4.1-Flash-1214-TP4",
		map[string]string{"upstream_protocol": string(UpstreamProtocolOpenAIChat)},
		nil,
	)
	payload := map[string]any{
		"model":             "DeepSeek-V4.1-Flash-1214-TP4",
		"instructions":      "Be concise.",
		"input":             "Hello",
		"max_output_tokens": 64,
		"reasoning":         map[string]any{"effort": "high"},
		"tools": []any{map[string]any{
			"type":        "function",
			"name":        "lookup",
			"description": "Look up a value",
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{"q": map[string]any{"type": "string"}},
			},
		}},
	}

	result := doJSON(t, server.Handler(), http.MethodPost, "/v1/responses", payload, secret)
	if result.Code != http.StatusOK {
		t.Fatalf("non-stream status = %d body = %s", result.Code, result.Body)
	}
	response := decodeResponseBody(t, result.Body)
	if response["object"] != "response" || response["status"] != "completed" || response["output_text"] != "hello from chat" {
		t.Fatalf("unexpected Responses object: %s", result.Body)
	}
	outputTypes := responseOutputTypes(response)
	if strings.Join(outputTypes, ",") != "message,function_call" {
		t.Fatalf("output types = %v, body = %s", outputTypes, result.Body)
	}
	usage := response["usage"].(map[string]any)
	if int64FromAny(usage["total_tokens"]) != 13 {
		t.Fatalf("usage = %#v", usage)
	}
	method, path, upstreamBody := captured.at(0)
	if method != http.MethodPost || path != "/v1/chat/completions" {
		t.Fatalf("upstream request = %s %s", method, path)
	}
	if upstreamBody["model"] != "DeepSeek-V4.1-Flash-1214-TP4" || upstreamBody["reasoning_effort"] != "high" {
		t.Fatalf("upstream generation controls = %#v", upstreamBody)
	}
	if int64FromAny(upstreamBody["max_tokens"]) != 64 {
		t.Fatalf("max_tokens = %#v", upstreamBody["max_tokens"])
	}
	messages, _ := anySlice(upstreamBody["messages"])
	if len(messages) != 2 || messages[0].(map[string]any)["role"] != "system" || messages[1].(map[string]any)["content"] != "Hello" {
		t.Fatalf("upstream messages = %#v", upstreamBody["messages"])
	}
	tools, _ := anySlice(upstreamBody["tools"])
	if len(tools) != 1 || tools[0].(map[string]any)["function"].(map[string]any)["name"] != "lookup" {
		t.Fatalf("upstream tools = %#v", upstreamBody["tools"])
	}

	payload["stream"] = true
	streamed := postStream(t, server.Handler(), "/v1/responses", payload, secret)
	if streamed.Code != http.StatusOK {
		t.Fatalf("stream status = %d body = %s", streamed.Code, streamed.Body.String())
	}
	if streamed.Header().Get("content-type") != "text/event-stream" {
		t.Fatalf("stream content-type = %q", streamed.Header().Get("content-type"))
	}
	events := responsesSSEEvents(t, streamed.Body.String())
	eventTypes := map[string]int{}
	var completed map[string]any
	for _, event := range events {
		eventType := testMapString(event, "type")
		eventTypes[eventType]++
		if eventType == "response.completed" {
			completed, _ = event["response"].(map[string]any)
		}
	}
	for _, eventType := range []string{"response.created", "response.output_text.delta", "response.function_call_arguments.done", "response.completed"} {
		if eventTypes[eventType] == 0 {
			t.Fatalf("missing %s in %s", eventType, streamed.Body.String())
		}
	}
	if completed == nil || strings.Join(responseOutputTypes(completed), ",") != "message,function_call" {
		t.Fatalf("completed response = %#v", completed)
	}
	if int64FromAny(completed["usage"].(map[string]any)["total_tokens"]) != 5 {
		t.Fatalf("stream usage = %#v", completed["usage"])
	}
	_, streamPath, streamBody := captured.at(1)
	if streamPath != "/v1/chat/completions" || streamBody["stream"] != true {
		t.Fatalf("stream upstream request = %s %#v", streamPath, streamBody)
	}
	streamOptions, _ := streamBody["stream_options"].(map[string]any)
	if streamOptions["include_usage"] != true {
		t.Fatalf("stream_options = %#v", streamBody["stream_options"])
	}
}

func TestResponsesToAnthropicMessagesUpstream(t *testing.T) {
	var captured capturedHTTPRequests
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := captured.capture(t, r)
		stream, _ := body["stream"].(bool)
		if stream {
			writeUpstreamSSE(w, []string{
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_stream\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-opus-5.5\",\"content\":[],\"usage\":{\"input_tokens\":7,\"cache_read_input_tokens\":2,\"output_tokens\":0}}}\n\n",
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi from claude\"}}\n\n",
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_stream\",\"name\":\"lookup\",\"input\":{}}}\n\n",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"q\\\":\\\"z\\\"}\"}}\n\n",
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}\n\n",
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":2}}\n\n",
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
			})
			return
		}
		writeUpstreamJSON(w, map[string]any{
			"id":          "msg_1",
			"type":        "message",
			"role":        "assistant",
			"model":       "claude-opus-5.5",
			"content":     []any{map[string]any{"type": "text", "text": "hi from claude"}, map[string]any{"type": "tool_use", "id": "toolu_1", "name": "lookup", "input": map[string]any{"q": "y"}}},
			"stop_reason": "tool_use",
			"usage": map[string]any{
				"input_tokens":                12,
				"cache_creation_input_tokens": 2,
				"cache_read_input_tokens":     4,
				"output_tokens":               3,
			},
		})
	}))
	defer upstream.Close()

	server, _, secret := newProtocolTranslationGatewayServer(
		t,
		upstream.URL+"/anthropic",
		ProviderAnthropic,
		"claude-opus-5.5",
		"gemini-4-neon",
		map[string]string{"upstream_protocol": string(UpstreamProtocolAnthropicMessages)},
		map[string]string{"endpoints": "gemini"},
	)
	payload := map[string]any{
		"model":             "gemini-4-neon",
		"instructions":      "Be concise.",
		"input":             "Hello",
		"max_output_tokens": 64,
		"reasoning":         map[string]any{"effort": "high"},
		"tools": []any{map[string]any{
			"type": "function",
			"name": "lookup",
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{"q": map[string]any{"type": "string"}},
			},
		}},
	}

	result := doJSON(t, server.Handler(), http.MethodPost, "/v1/responses", payload, secret)
	if result.Code != http.StatusOK {
		t.Fatalf("non-stream status = %d body = %s", result.Code, result.Body)
	}
	response := decodeResponseBody(t, result.Body)
	if response["output_text"] != "hi from claude" || strings.Join(responseOutputTypes(response), ",") != "message,function_call" {
		t.Fatalf("unexpected Responses object: %s", result.Body)
	}
	usage := response["usage"].(map[string]any)
	inputDetails, _ := usage["input_tokens_details"].(map[string]any)
	if int64FromAny(inputDetails["cached_tokens"]) != 4 || int64FromAny(inputDetails["cache_write_tokens"]) != 2 || int64FromAny(usage["output_tokens"]) != 3 {
		t.Fatalf("cache usage = %#v", usage)
	}
	_, path, upstreamBody := captured.at(0)
	if path != "/anthropic/v1/messages" {
		t.Fatalf("upstream path = %s", path)
	}
	if upstreamBody["model"] != "claude-opus-5.5" || int64FromAny(upstreamBody["max_tokens"]) != 64 {
		t.Fatalf("upstream controls = %#v", upstreamBody)
	}
	messages, _ := anySlice(upstreamBody["messages"])
	if len(messages) != 1 || messages[0].(map[string]any)["role"] != "user" {
		t.Fatalf("upstream messages = %#v", upstreamBody["messages"])
	}
	system, _ := anySlice(upstreamBody["system"])
	if len(system) != 1 || system[0].(map[string]any)["text"] != "Be concise." {
		t.Fatalf("upstream system = %#v", upstreamBody["system"])
	}
	if system[0].(map[string]any)["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("upstream system cache_control = %#v", system[0])
	}
	messageContent := messages[0].(map[string]any)["content"].([]any)
	if messageContent[0].(map[string]any)["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("upstream message cache_control = %#v", messageContent[0])
	}
	tools, _ := anySlice(upstreamBody["tools"])
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "lookup" || tools[0].(map[string]any)["input_schema"] == nil {
		t.Fatalf("upstream tools = %#v", upstreamBody["tools"])
	}

	payload["stream"] = true
	streamed := postStream(t, server.Handler(), "/v1/responses", payload, secret)
	if streamed.Code != http.StatusOK {
		t.Fatalf("stream status = %d body = %s", streamed.Code, streamed.Body.String())
	}
	events := responsesSSEEvents(t, streamed.Body.String())
	eventTypes := map[string]int{}
	var completed map[string]any
	for _, event := range events {
		eventType := testMapString(event, "type")
		eventTypes[eventType]++
		if eventType == "response.completed" {
			completed, _ = event["response"].(map[string]any)
		}
	}
	for _, eventType := range []string{"response.created", "response.output_text.delta", "response.function_call_arguments.done", "response.completed"} {
		if eventTypes[eventType] == 0 {
			t.Fatalf("missing %s in %s", eventType, streamed.Body.String())
		}
	}
	if completed == nil || strings.Join(responseOutputTypes(completed), ",") != "message,function_call" {
		t.Fatalf("completed response = %#v", completed)
	}
	streamUsage := completed["usage"].(map[string]any)
	streamDetails, _ := streamUsage["input_tokens_details"].(map[string]any)
	if int64FromAny(streamDetails["cached_tokens"]) != 2 || int64FromAny(streamUsage["output_tokens"]) != 2 {
		t.Fatalf("stream cache usage = %#v", streamUsage)
	}
	_, streamPath, streamBody := captured.at(1)
	if streamPath != "/anthropic/v1/messages" || streamBody["stream"] != true {
		t.Fatalf("stream upstream request = %s %#v", streamPath, streamBody)
	}
}

func TestChatToOpenAIResponsesUpstream(t *testing.T) {
	var captured capturedHTTPRequests
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := captured.capture(t, r)
		stream, _ := body["stream"].(bool)
		if stream {
			writeUpstreamSSE(w, []string{
				"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stream\",\"status\":\"in_progress\",\"output\":[]}}\n\n",
				"data: {\"type\":\"response.output_text.delta\",\"delta\":\"streamed from responses\"}\n\n",
				"data: {\"type\":\"response.output_item.added\",\"output_index\":1,\"item\":{\"type\":\"function_call\",\"id\":\"fc_call_stream\",\"call_id\":\"call_stream\",\"name\":\"lookup\",\"arguments\":\"\"}}\n\n",
				"data: {\"type\":\"response.function_call_arguments.delta\",\"output_index\":1,\"item_id\":\"fc_call_stream\",\"delta\":\"{\\\"q\\\":\\\"z\\\"}\"}\n\n",
				"data: {\"type\":\"response.function_call_arguments.done\",\"output_index\":1,\"item_id\":\"fc_call_stream\",\"arguments\":\"{\\\"q\\\":\\\"z\\\"}\"}\n\n",
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_stream\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"streamed from responses\"}]},{\"type\":\"function_call\",\"call_id\":\"call_stream\",\"name\":\"lookup\",\"arguments\":\"{\\\"q\\\":\\\"z\\\"}\"}],\"usage\":{\"input_tokens\":3,\"output_tokens\":2,\"total_tokens\":5}}}\n\n",
			})
			return
		}
		writeUpstreamJSON(w, map[string]any{
			"id":     "resp_1",
			"object": "response",
			"status": "completed",
			"model":  "responses-upstream",
			"output": []any{
				map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "from responses"}}},
				map[string]any{"type": "function_call", "call_id": "call_1", "name": "lookup", "arguments": `{"q":"x"}`},
			},
			"usage": map[string]any{"input_tokens": 8, "output_tokens": 2, "total_tokens": 10},
		})
	}))
	defer upstream.Close()

	server, _, secret := newProtocolTranslationGatewayServer(
		t,
		upstream.URL+"/v1",
		ProviderOpenAICompatible,
		"responses-upstream",
		"public-model",
		map[string]string{"upstream_protocol": string(UpstreamProtocolOpenAIResponses)},
		nil,
	)
	payload := map[string]any{
		"model":            "public-model",
		"messages":         []any{map[string]any{"role": "user", "content": "Hello"}},
		"max_tokens":       32,
		"temperature":      0.1,
		"reasoning_effort": "high",
		"tools": []any{map[string]any{
			"type": "function",
			"function": map[string]any{
				"name": "lookup",
				"parameters": map[string]any{
					"type":       "object",
					"properties": map[string]any{"q": map[string]any{"type": "string"}},
				},
			},
		}},
	}

	result := doJSON(t, server.Handler(), http.MethodPost, "/v1/chat/completions", payload, secret)
	if result.Code != http.StatusOK {
		t.Fatalf("non-stream status = %d body = %s", result.Code, result.Body)
	}
	response := decodeResponseBody(t, result.Body)
	choices, _ := anySlice(response["choices"])
	message := choices[0].(map[string]any)["message"].(map[string]any)
	if message["content"] != "from responses" || len(message["tool_calls"].([]any)) != 1 {
		t.Fatalf("unexpected Chat response: %s", result.Body)
	}
	if int64FromAny(response["usage"].(map[string]any)["total_tokens"]) != 10 {
		t.Fatalf("usage = %#v", response["usage"])
	}
	_, path, upstreamBody := captured.at(0)
	if path != "/v1/responses" {
		t.Fatalf("upstream path = %s", path)
	}
	if upstreamBody["model"] != "responses-upstream" || int64FromAny(upstreamBody["max_output_tokens"]) != 32 || upstreamBody["store"] != false {
		t.Fatalf("upstream body = %#v", upstreamBody)
	}
	if fmt.Sprint(upstreamBody["temperature"]) != "0.1" || upstreamBody["reasoning"].(map[string]any)["effort"] != "high" {
		t.Fatalf("upstream controls = %#v", upstreamBody)
	}
	tools, _ := anySlice(upstreamBody["tools"])
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "lookup" {
		t.Fatalf("upstream tools = %#v", upstreamBody["tools"])
	}

	payload["stream"] = true
	payload["stream_options"] = map[string]any{"include_usage": true}
	streamed := postStream(t, server.Handler(), "/v1/chat/completions", payload, secret)
	if streamed.Code != http.StatusOK {
		t.Fatalf("stream status = %d body = %s", streamed.Code, streamed.Body.String())
	}
	body := streamed.Body.String()
	if !strings.Contains(body, "streamed from responses") || !strings.Contains(body, `"name":"lookup"`) || !strings.Contains(body, `"finish_reason":"tool_calls"`) || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("unexpected Chat stream: %s", body)
	}
	_, streamPath, streamBody := captured.at(1)
	if streamPath != "/v1/responses" || streamBody["stream"] != true || streamBody["model"] != "responses-upstream" {
		t.Fatalf("stream upstream request = %s %#v", streamPath, streamBody)
	}
}

func TestAnthropicToGeminiTranslation(t *testing.T) {
	var captured capturedHTTPRequests
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.capture(t, r)
		writeUpstreamJSON(w, map[string]any{
			"candidates": []any{map[string]any{
				"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": "gemini hi"}}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{"promptTokenCount": 5, "candidatesTokenCount": 2, "totalTokenCount": 7},
		})
	}))
	defer upstream.Close()

	server, _, secret := newProtocolTranslationGatewayServer(
		t,
		upstream.URL+"/v1beta",
		ProviderGemini,
		"gemini-4-neon",
		"public-model",
		map[string]string{"upstream_protocol": string(UpstreamProtocolGemini)},
		nil,
	)
	result := doJSON(t, server.Handler(), http.MethodPost, "/v1/messages", map[string]any{
		"model":      "public-model",
		"max_tokens": 64,
		"system":     "Be brief.",
		"messages":   []any{map[string]any{"role": "user", "content": "Hello"}},
	}, secret)
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", result.Code, result.Body)
	}
	response := decodeResponseBody(t, result.Body)
	if response["type"] != "message" || response["model"] != "public-model" {
		t.Fatalf("unexpected Anthropic response: %s", result.Body)
	}
	content, _ := anySlice(response["content"])
	if len(content) == 0 || content[0].(map[string]any)["text"] != "gemini hi" {
		t.Fatalf("Anthropic content = %#v", response["content"])
	}
	usage := response["usage"].(map[string]any)
	if int64FromAny(usage["input_tokens"]) != 5 || int64FromAny(usage["output_tokens"]) != 2 {
		t.Fatalf("Anthropic usage = %#v", usage)
	}
	_, path, upstreamBody := captured.at(0)
	if path != "/v1beta/models/gemini-4-neon:generateContent" {
		t.Fatalf("upstream path = %s", path)
	}
	contents, _ := anySlice(upstreamBody["contents"])
	if len(contents) != 1 || contents[0].(map[string]any)["role"] != "user" {
		t.Fatalf("Gemini contents = %#v", upstreamBody["contents"])
	}
	if upstreamBody["systemInstruction"] == nil {
		t.Fatalf("Gemini systemInstruction missing: %#v", upstreamBody)
	}
}

func TestAnthropicToOpenAIResponsesTranslation(t *testing.T) {
	var captured capturedHTTPRequests
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := captured.capture(t, r)
		if stream, _ := body["stream"].(bool); stream {
			writeUpstreamSSE(w, []string{
				"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stream\",\"status\":\"in_progress\",\"output\":[]}}\n\n",
				"data: {\"type\":\"response.output_text.delta\",\"delta\":\"responses stream\"}\n\n",
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_stream\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"responses stream\"}]}],\"usage\":{\"input_tokens\":6,\"output_tokens\":2,\"total_tokens\":8}}}\n\n",
			})
			return
		}
		writeUpstreamJSON(w, map[string]any{
			"id":     "resp_anthropic_in",
			"object": "response",
			"status": "completed",
			"output": []any{
				map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "responses hi"}}},
			},
			"usage": map[string]any{"input_tokens": 6, "output_tokens": 2, "total_tokens": 8},
		})
	}))
	defer upstream.Close()

	server, _, secret := newProtocolTranslationGatewayServer(
		t,
		upstream.URL+"/v1",
		ProviderOpenAICompatible,
		"responses-upstream",
		"public-model",
		map[string]string{"upstream_protocol": string(UpstreamProtocolOpenAIResponses)},
		nil,
	)
	result := doJSON(t, server.Handler(), http.MethodPost, "/v1/messages", map[string]any{
		"model":      "public-model",
		"max_tokens": 64,
		"messages":   []any{map[string]any{"role": "user", "content": "Hello"}},
	}, secret)
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", result.Code, result.Body)
	}
	response := decodeResponseBody(t, result.Body)
	if response["type"] != "message" {
		t.Fatalf("unexpected Anthropic response: %s", result.Body)
	}
	content, _ := anySlice(response["content"])
	if len(content) == 0 || content[0].(map[string]any)["text"] != "responses hi" {
		t.Fatalf("content = %#v", response["content"])
	}
	_, path, upstreamBody := captured.at(0)
	if path != "/v1/responses" || upstreamBody["model"] != "responses-upstream" || upstreamBody["store"] != false {
		t.Fatalf("upstream request = %s %#v", path, upstreamBody)
	}

	streamed := postStream(t, server.Handler(), "/v1/messages", map[string]any{
		"model":      "public-model",
		"max_tokens": 64,
		"stream":     true,
		"messages":   []any{map[string]any{"role": "user", "content": "Hello"}},
	}, secret)
	if streamed.Code != http.StatusOK {
		t.Fatalf("stream status = %d body = %s", streamed.Code, streamed.Body.String())
	}
	if body := streamed.Body.String(); !strings.Contains(body, "message_start") || !strings.Contains(body, "responses stream") || !strings.Contains(body, "message_stop") {
		t.Fatalf("unexpected Anthropic stream: %s", body)
	}
	_, streamPath, streamBody := captured.at(1)
	if streamPath != "/v1/responses" || streamBody["stream"] != true {
		t.Fatalf("stream upstream request = %s %#v", streamPath, streamBody)
	}
}

func TestGeminiInboundToOpenAIChatTranslation(t *testing.T) {
	var captured capturedHTTPRequests
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.capture(t, r)
		writeUpstreamJSON(w, map[string]any{
			"id":      "chatcmpl_gemini_in",
			"object":  "chat.completion",
			"created": 1,
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": "gemini via chat"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 4, "completion_tokens": 2, "total_tokens": 6},
		})
	}))
	defer upstream.Close()

	server, _, secret := newProtocolTranslationGatewayServer(
		t,
		upstream.URL+"/v1",
		ProviderOpenAICompatible,
		"deepseek-chat-only",
		"public-model",
		map[string]string{"upstream_protocol": string(UpstreamProtocolOpenAIChat)},
		nil,
	)
	result := doJSON(t, server.Handler(), http.MethodPost, "/v1beta/models/public-model:generateContent", map[string]any{
		"contents":         []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "Hello"}}}},
		"generationConfig": map[string]any{"maxOutputTokens": 32},
	}, secret)
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", result.Code, result.Body)
	}
	response := decodeResponseBody(t, result.Body)
	candidates, _ := anySlice(response["candidates"])
	if len(candidates) == 0 {
		t.Fatalf("Gemini response candidates = %#v", response)
	}
	parts, _ := anySlice(candidates[0].(map[string]any)["content"].(map[string]any)["parts"])
	if len(parts) == 0 || parts[0].(map[string]any)["text"] != "gemini via chat" {
		t.Fatalf("Gemini response parts = %#v", parts)
	}
	_, path, upstreamBody := captured.at(0)
	if path != "/v1/chat/completions" || upstreamBody["model"] != "deepseek-chat-only" {
		t.Fatalf("upstream request = %s %#v", path, upstreamBody)
	}
}
func TestCodexRequestTranslatesToChatOnlyOpenAIUpstream(t *testing.T) {
	var captured capturedHTTPRequests
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.capture(t, r)
		writeUpstreamJSON(w, map[string]any{
			"id":      "chatcmpl_codex_shape",
			"object":  "chat.completion",
			"created": 1,
			"choices": []any{map[string]any{
				"index": 0,
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []any{map[string]any{
						"id":   "call_spawn",
						"type": "function",
						"function": map[string]any{
							"name":      "multi_agent_v1__spawn_agent",
							"arguments": `{"agent":"worker"}`,
						},
					}},
				},
				"finish_reason": "tool_calls",
			}},
			"usage": map[string]any{"prompt_tokens": 9, "completion_tokens": 3, "total_tokens": 12},
		})
	}))
	defer upstream.Close()

	server, _, secret := newProtocolTranslationGatewayServer(
		t,
		upstream.URL+"/v1",
		ProviderOpenAICompatible,
		"deepseek-chat-only",
		"public-model",
		map[string]string{"upstream_protocol": string(UpstreamProtocolOpenAIChat)},
		nil,
	)
	payload := map[string]any{
		"model":        "public-model",
		"instructions": "You are Codex.",
		"input": []any{
			map[string]any{
				"type":    "message",
				"role":    "developer",
				"content": []any{map[string]any{"type": "input_text", "text": "Workspace context."}},
			},
			map[string]any{
				"type":    "message",
				"role":    "user",
				"content": []any{map[string]any{"type": "input_text", "text": "Spawn a worker."}},
			},
		},
		"tools": []any{
			map[string]any{
				"type":       "function",
				"name":       "exec_command",
				"strict":     false,
				"parameters": map[string]any{"type": "object", "properties": map[string]any{}},
			},
			map[string]any{
				"type": "namespace",
				"name": "multi_agent_v1",
				"tools": []any{map[string]any{
					"type":       "function",
					"name":       "spawn_agent",
					"strict":     false,
					"parameters": map[string]any{"type": "object", "properties": map[string]any{}},
				}},
			},
			map[string]any{"type": "web_search", "external_web_access": false},
		},
		"tool_choice":         "auto",
		"parallel_tool_calls": true,
		"store":               false,
		"prompt_cache_key":    "codex-session",
		"reasoning":           map[string]any{"summary": "auto"},
	}
	result := doJSON(t, server.Handler(), http.MethodPost, "/v1/responses", payload, secret)
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", result.Code, result.Body)
	}
	response := decodeResponseBody(t, result.Body)
	output, _ := anySlice(response["output"])
	if len(output) != 1 {
		t.Fatalf("output = %#v", output)
	}
	call := output[0].(map[string]any)
	if call["type"] != "function_call" || call["call_id"] != "call_spawn" || call["name"] != "spawn_agent" || call["namespace"] != "multi_agent_v1" {
		t.Fatalf("namespaced function call = %#v", call)
	}

	_, path, upstreamBody := captured.at(0)
	if path != "/v1/chat/completions" || upstreamBody["model"] != "deepseek-chat-only" {
		t.Fatalf("upstream request = %s %#v", path, upstreamBody)
	}
	messages, _ := anySlice(upstreamBody["messages"])
	roles := make([]string, 0, len(messages))
	for _, rawMessage := range messages {
		roles = append(roles, testMapString(rawMessage.(map[string]any), "role"))
	}
	if strings.Join(roles, ",") != "system,system,user" {
		t.Fatalf("upstream message roles = %v", roles)
	}
	tools, _ := anySlice(upstreamBody["tools"])
	if len(tools) != 2 {
		t.Fatalf("upstream tools = %#v", upstreamBody["tools"])
	}
	toolNames := make([]string, 0, len(tools))
	for _, rawTool := range tools {
		tool := rawTool.(map[string]any)
		toolNames = append(toolNames, tool["function"].(map[string]any)["name"].(string))
	}
	if strings.Join(toolNames, ",") != "exec_command,multi_agent_v1__spawn_agent" {
		t.Fatalf("upstream tool names = %v", toolNames)
	}
	if upstreamBody["tool_choice"] != "auto" || upstreamBody["parallel_tool_calls"] != true {
		t.Fatalf("upstream tool controls = %#v", upstreamBody)
	}
}
