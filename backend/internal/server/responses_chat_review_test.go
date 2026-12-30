package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func reviewChatSSEFrame(t *testing.T, payload map[string]any) string {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("data: %s\n\n", encoded)
}

func runReviewChatSSEStream(t *testing.T, request ResponsesRequest, wire string) (string, Usage, error) {
	t.Helper()
	tools, err := responsesToolRegistryFor(request)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	sink := newResponsesSSEStreamSink(&output, request.Model, tools)
	bridge := newChatSSEStreamBridgeWithTools(sink, request.Model, tools)
	if _, err := bridge.Write([]byte(wire)); err != nil {
		t.Fatalf("write Chat SSE: %v", err)
	}
	usage, err := bridge.Finish(Usage{})
	return output.String(), usage, err
}

func TestChatSSEStreamBridgeRejectsTruncatedChatStream(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{"model": "public-model", "input": "hi"})
	if err != nil {
		t.Fatal(err)
	}
	wire := reviewChatSSEFrame(t, map[string]any{
		"id":      "chatcmpl_truncated",
		"created": 1,
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"role": "assistant", "content": "partial"},
		}},
	})
	output, _, finishErr := runReviewChatSSEStream(t, request, wire)
	if finishErr == nil {
		t.Fatalf("truncated Chat stream was finalized: %s", output)
	}
	httpErr := AsHTTPError(finishErr)
	if httpErr.Status != http.StatusBadGateway || httpErr.Code != "provider_stream_error" {
		t.Fatalf("truncated stream error = %d/%q, want 502/provider_stream_error", httpErr.Status, httpErr.Code)
	}
	if !strings.Contains(output, `"delta":"partial"`) {
		t.Fatalf("partial output was not streamed before EOF: %s", output)
	}
	for _, terminal := range []string{"response.completed", "response.output_text.done", "response.output_item.done"} {
		if strings.Contains(output, terminal) {
			t.Fatalf("truncated stream emitted %s: %s", terminal, output)
		}
	}
}

func TestChatSSEStreamBridgeAcceptsDoneWithoutFinishReason(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{"model": "public-model", "input": "hi"})
	if err != nil {
		t.Fatal(err)
	}
	wire := reviewChatSSEFrame(t, map[string]any{
		"id":      "chatcmpl_done",
		"created": 1,
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"role": "assistant", "content": "complete"},
		}},
	}) + "data: [DONE]\n\n"
	output, _, err := runReviewChatSSEStream(t, request, wire)
	if err != nil {
		t.Fatalf("normal [DONE] stream failed: %v", err)
	}
	if !strings.Contains(output, "response.completed") || !strings.Contains(output, `"status":"completed"`) {
		t.Fatalf("normal stream did not complete: %s", output)
	}
}

func TestChatSSEStreamBridgeAssemblesFragmentedToolName(t *testing.T) {
	cases := []struct {
		name      string
		toolNames []string
		wanted    string
		fragments []string
	}{
		{"prefix and suffix fragments", []string{"get_weather"}, "get_weather", []string{"get_", "weather"}},
		{"repeated character at fragment boundary", []string{"get_all"}, "get_all", []string{"get_al", "l"}},
		{"fragment starts with its own prefix", []string{"llm_call"}, "llm_call", []string{"l", "lm_call"}},
		{"repeated fragment composes declared name", []string{"haha"}, "haha", []string{"ha", "ha"}},
		{"repeated prefix character across fragments", []string{"llm_call"}, "llm_call", []string{"l", "l", "m_call"}},
		{"provider repeats complete name", []string{"get_weather"}, "get_weather", []string{"get_weather", "get_weather"}},
		{"cumulative snapshots", []string{"get_weather"}, "get_weather", []string{"get_", "get_w", "get_weather"}},
		{"declared suffix also matches fragment", []string{"get_weather", "weather"}, "get_weather", []string{"get_", "weather"}},
		{"cumulative snapshot over declared fragment", []string{"get_weather", "weather"}, "get_weather", []string{"get_", "get_weather"}},
		{"repeated complete name beside declared fragment", []string{"get_weather", "weather"}, "get_weather", []string{"get_weather", "get_weather"}},
		{"fragment suffix matches another declared tool", []string{"llm_call", "lm_call"}, "llm_call", []string{"l", "lm_call"}},
		{"repeated short complete name", []string{"llm_call", "l"}, "l", []string{"l", "l"}},
		{"repeated partial fragments", []string{"get_weather"}, "get_weather", []string{"get_", "get_", "weather"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			tools := make([]any, 0, len(testCase.toolNames))
			for _, toolName := range testCase.toolNames {
				tools = append(tools, map[string]any{
					"type":       "function",
					"name":       toolName,
					"parameters": map[string]any{"type": "object", "properties": map[string]any{}},
				})
			}
			request, err := responsesRequestFromMap(map[string]any{
				"model": "public-model",
				"input": "weather",
				"tools": tools,
			})
			if err != nil {
				t.Fatal(err)
			}
			var wire strings.Builder
			for index, fragment := range testCase.fragments {
				function := map[string]any{"name": fragment, "arguments": ""}
				if index == len(testCase.fragments)-1 {
					function["arguments"] = "{}"
				}
				call := map[string]any{"index": 0, "function": function}
				if index == 0 {
					call["id"] = "call_1"
					call["type"] = "function"
				}
				wire.WriteString(reviewChatSSEFrame(t, map[string]any{
					"choices": []any{map[string]any{
						"index": 0,
						"delta": map[string]any{"tool_calls": []any{call}},
					}},
				}))
			}
			wire.WriteString(reviewChatSSEFrame(t, map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}},
			}))
			wire.WriteString("data: [DONE]\n\n")

			output, _, err := runReviewChatSSEStream(t, request, wire.String())
			if err != nil {
				t.Fatalf("fragmented tool stream failed: %v", err)
			}
			var addedName, doneName, argumentsDoneName, completedName string
			for _, event := range responsesSSEEvents(t, output) {
				switch mapStringValue(event, "type") {
				case "response.output_item.added":
					item, _ := event["item"].(map[string]any)
					if mapStringValue(item, "type") == "function_call" {
						addedName = mapStringValue(item, "name")
					}
				case "response.output_item.done":
					item, _ := event["item"].(map[string]any)
					if mapStringValue(item, "type") == "function_call" {
						doneName = mapStringValue(item, "name")
						if mapStringValue(item, "call_id") != "call_1" || mapStringValue(item, "arguments") != "{}" {
							t.Fatalf("completed tool item = %#v", item)
						}
					}
				case "response.function_call_arguments.done":
					argumentsDoneName = mapStringValue(event, "name")
				case "response.completed":
					response, _ := event["response"].(map[string]any)
					output, _ := anySlice(response["output"])
					for _, rawItem := range output {
						item, _ := rawItem.(map[string]any)
						if mapStringValue(item, "type") == "function_call" {
							completedName = mapStringValue(item, "name")
						}
					}
				}
			}
			if addedName != testCase.wanted || doneName != testCase.wanted || argumentsDoneName != testCase.wanted || completedName != testCase.wanted {
				t.Fatalf("fragmented tool names = added %q, done %q, arguments.done %q, final %q, want %q\n%s", addedName, doneName, argumentsDoneName, completedName, testCase.wanted, output)
			}
		})
	}
}

func TestChatSSEStreamBridgeBuffersArgumentsUntilToolNameResolves(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{
		"model": "public-model",
		"input": "weather",
		"tools": []any{
			map[string]any{"type": "function", "name": "get_weather", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}},
			map[string]any{"type": "function", "name": "weather", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	firstFrame := reviewChatSSEFrame(t, map[string]any{
		"choices": []any{
			map[string]any{
				"index": 0,
				"delta": map[string]any{
					"tool_calls": []any{
						map[string]any{
							"index": 0, "id": "call_1", "type": "function",
							"function": map[string]any{"name": "get_", "arguments": `{"q":`},
						},
					},
				},
			},
		},
	})
	secondFrame := reviewChatSSEFrame(t, map[string]any{
		"choices": []any{
			map[string]any{
				"index": 0,
				"delta": map[string]any{
					"tool_calls": []any{
						map[string]any{
							"index":    0,
							"function": map[string]any{"name": "weather", "arguments": `"x"}`},
						},
					},
				},
			},
		},
	})
	finishFrame := reviewChatSSEFrame(t, map[string]any{
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}},
	})
	wire := firstFrame + secondFrame + finishFrame + "data: [DONE]\n\n"

	output, _, err := runReviewChatSSEStream(t, request, wire)
	if err != nil {
		t.Fatalf("interleaved tool stream failed: %v", err)
	}
	var addedNames []string
	var argumentsDelta, doneArguments string
	for _, event := range responsesSSEEvents(t, output) {
		switch mapStringValue(event, "type") {
		case "response.output_item.added":
			item, _ := event["item"].(map[string]any)
			if mapStringValue(item, "type") == "function_call" {
				addedNames = append(addedNames, mapStringValue(item, "name"))
			}
		case "response.function_call_arguments.delta":
			argumentsDelta += mapStringValue(event, "delta")
		case "response.function_call_arguments.done":
			doneArguments = mapStringValue(event, "arguments")
			if mapStringValue(event, "name") != "get_weather" {
				t.Fatalf("arguments.done name = %q, want get_weather", mapStringValue(event, "name"))
			}
		}
	}
	if len(addedNames) != 1 || addedNames[0] != "get_weather" {
		t.Fatalf("function_call added names = %#v, want [get_weather]\n%s", addedNames, output)
	}
	if argumentsDelta != `{"q":"x"}` || doneArguments != `{"q":"x"}` {
		t.Fatalf("tool arguments delta = %q, done = %q, want %q\n%s", argumentsDelta, doneArguments, `{"q":"x"}`, output)
	}
}

func TestChatResponseToResponsesRefusalAndMalformedChoices(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{
		"model": "public-model",
		"input": "no",
		"tools": []any{map[string]any{"type": "function", "name": "lookup"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	refusalBody := map[string]any{
		"id": "chatcmpl_refusal",
		"choices": []any{map[string]any{
			"index":         0,
			"finish_reason": "stop",
			"message":       map[string]any{"role": "assistant", "content": nil, "refusal": "No, thanks."},
		}},
		"usage": map[string]any{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5},
	}
	response, err := chatResponseToResponses(refusalBody, request, Usage{})
	if err != nil {
		t.Fatalf("refusal translation failed: %v", err)
	}
	output, _ := anySlice(response["output"])
	if len(output) != 1 {
		t.Fatalf("refusal output = %#v", output)
	}
	message, _ := output[0].(map[string]any)
	if mapStringValue(message, "type") != "message" {
		t.Fatalf("refusal item = %#v", message)
	}
	parts, _ := anySlice(message["content"])
	if len(parts) != 1 {
		t.Fatalf("refusal content parts = %#v", parts)
	}
	part, _ := parts[0].(map[string]any)
	if mapStringValue(part, "type") != "refusal" || mapStringValue(part, "refusal") != "No, thanks." {
		t.Fatalf("refusal content part = %#v", part)
	}
	if response["output_text"] != "" {
		t.Fatalf("output_text should not include refusal text: %#v", response["output_text"])
	}

	for _, testCase := range []struct {
		name string
		body map[string]any
	}{
		{"empty choices", map[string]any{"choices": []any{}}},
		{"missing message", map[string]any{"choices": []any{map[string]any{"index": 0, "finish_reason": "stop"}}}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := chatResponseToResponses(testCase.body, request, Usage{})
			if err == nil || AsHTTPError(err).Code != "provider_invalid_response" {
				t.Fatalf("malformed Chat response error = %v, want provider_invalid_response", err)
			}
		})
	}

	toolOnlyBody := map[string]any{
		"choices": []any{map[string]any{
			"index":         0,
			"finish_reason": "tool_calls",
			"message": map[string]any{
				"role":    "assistant",
				"content": nil,
				"tool_calls": []any{map[string]any{
					"id": "call_1", "type": "function",
					"function": map[string]any{"name": "lookup", "arguments": `{"q":"x"}`},
				}},
			},
		}},
	}
	toolResponse, err := chatResponseToResponses(toolOnlyBody, request, Usage{})
	if err != nil {
		t.Fatalf("tool-only Chat response was rejected: %v", err)
	}
	if got := strings.Join(responseOutputTypes(toolResponse), ","); got != "function_call" {
		t.Fatalf("tool-only output types = %q, want function_call", got)
	}
}

func TestChatToOpenAIResponsesRejectsUnsupportedControls(t *testing.T) {
	var providerCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			writeUpstreamJSON(w, map[string]any{"data": []any{}})
			return
		}
		providerCalls.Add(1)
		writeUpstreamJSON(w, map[string]any{
			"id": "resp_should_not_run", "object": "response", "status": "completed",
			"output": []any{}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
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

	for _, stream := range []bool{false, true} {
		for _, testCase := range []struct {
			name    string
			control map[string]any
			want    string
		}{
			{"n greater than one", map[string]any{"n": 2}, "chat_n_unsupported"},
			{"stop sequences", map[string]any{"stop": []any{"END"}}, "chat_stop_unsupported"},
			{"stop whitespace string", map[string]any{"stop": "\n\n"}, "chat_stop_unsupported"},
			{"stop whitespace array", map[string]any{"stop": []any{"\n\n"}}, "chat_stop_unsupported"},
			{"stop single space", map[string]any{"stop": " "}, "chat_stop_unsupported"},
		} {
			t.Run(fmt.Sprintf("%s-stream=%v", testCase.name, stream), func(t *testing.T) {
				payload := map[string]any{
					"model":    "public-model",
					"messages": []any{map[string]any{"role": "user", "content": "hello"}},
					"stream":   stream,
				}
				for key, value := range testCase.control {
					payload[key] = value
				}
				response := doJSON(t, server.Handler(), http.MethodPost, "/v1/chat/completions", payload, secret)
				if response.Code != http.StatusBadRequest || !strings.Contains(response.Body, testCase.want) {
					t.Fatalf("response = %d %s, want 400 %s", response.Code, response.Body, testCase.want)
				}
			})
		}
	}
	if calls := providerCalls.Load(); calls != 0 {
		t.Fatalf("unsupported controls reached upstream %d times", calls)
	}
}

func TestChatUpstreamRefusalTranslatesToResponses(t *testing.T) {
	streamRefusalOne := reviewChatSSEFrame(t, map[string]any{
		"id": "chatcmpl_refusal_stream", "created": 1,
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "refusal": "No, "}}},
	})
	streamRefusalTwo := reviewChatSSEFrame(t, map[string]any{
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"refusal": "thanks."}, "finish_reason": "stop"}},
	})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode upstream request: %v", err)
			return
		}
		if stream, _ := body["stream"].(bool); stream {
			writeUpstreamSSE(w, []string{streamRefusalOne, streamRefusalTwo, "data: [DONE]\n\n"})
			return
		}
		writeUpstreamJSON(w, map[string]any{
			"id": "chatcmpl_refusal", "object": "chat.completion", "created": 1,
			"choices": []any{map[string]any{
				"index": 0, "finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": nil, "refusal": "No, thanks."},
			}},
			"usage": map[string]any{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5},
		})
	}))
	defer upstream.Close()
	server, _, secret := newProtocolTranslationGatewayServer(
		t,
		upstream.URL+"/v1",
		ProviderOpenAICompatible,
		"chat-upstream",
		"public-model",
		map[string]string{"upstream_protocol": string(UpstreamProtocolOpenAIChat)},
		nil,
	)

	payload := map[string]any{"model": "public-model", "input": "please decline", "stream": false}
	nonStream := doJSON(t, server.Handler(), http.MethodPost, "/v1/responses", payload, secret)
	if nonStream.Code != http.StatusOK {
		t.Fatalf("non-stream refusal status = %d body = %s", nonStream.Code, nonStream.Body)
	}
	nonStreamResponse := decodeResponseBody(t, nonStream.Body)
	assertResponsesRefusal(t, nonStreamResponse, "No, thanks.")

	payload["stream"] = true
	streamed := postStream(t, server.Handler(), "/v1/responses", payload, secret)
	if streamed.Code != http.StatusOK {
		t.Fatalf("stream refusal status = %d body = %s", streamed.Code, streamed.Body.String())
	}
	var deltas strings.Builder
	var doneRefusal string
	var completed map[string]any
	var contentPartDone map[string]any
	for _, event := range responsesSSEEvents(t, streamed.Body.String()) {
		switch mapStringValue(event, "type") {
		case "response.refusal.delta":
			deltas.WriteString(mapStringValue(event, "delta"))
		case "response.refusal.done":
			doneRefusal = mapStringValue(event, "refusal")
		case "response.content_part.done":
			contentPartDone, _ = event["part"].(map[string]any)
		case "response.completed":
			completed, _ = event["response"].(map[string]any)
		}
	}
	if deltas.String() != "No, thanks." || doneRefusal != "No, thanks." {
		t.Fatalf("stream refusal deltas=%q done=%q body=%s", deltas.String(), doneRefusal, streamed.Body.String())
	}
	if mapStringValue(contentPartDone, "type") != "refusal" || mapStringValue(contentPartDone, "refusal") != "No, thanks." {
		t.Fatalf("stream refusal content_part.done = %#v", contentPartDone)
	}
	if completed == nil {
		t.Fatalf("stream refusal did not emit response.completed: %s", streamed.Body.String())
	}
	assertResponsesRefusal(t, completed, "No, thanks.")
}

func assertResponsesRefusal(t *testing.T, response map[string]any, want string) {
	t.Helper()
	output, _ := anySlice(response["output"])
	for _, rawItem := range output {
		item, _ := rawItem.(map[string]any)
		if mapStringValue(item, "type") != "message" {
			continue
		}
		parts, _ := anySlice(item["content"])
		for _, rawPart := range parts {
			part, _ := rawPart.(map[string]any)
			if mapStringValue(part, "type") == "refusal" && mapStringValue(part, "refusal") == want {
				return
			}
		}
	}
	t.Fatalf("Responses output has no refusal %q: %#v", want, response)
}

func TestResponsesGatewayDoesNotCompleteTruncatedChatStream(t *testing.T) {
	truncated := reviewChatSSEFrame(t, map[string]any{
		"id": "chatcmpl_truncated", "created": 1,
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": "partial"}}},
	})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			writeUpstreamJSON(w, map[string]any{"data": []any{}})
			return
		}
		writeUpstreamSSE(w, []string{truncated})
	}))
	defer upstream.Close()
	server, _, secret := newProtocolTranslationGatewayServer(
		t,
		upstream.URL+"/v1",
		ProviderOpenAICompatible,
		"chat-upstream",
		"public-model",
		map[string]string{"upstream_protocol": string(UpstreamProtocolOpenAIChat)},
		nil,
	)
	streamed := postStream(t, server.Handler(), "/v1/responses", map[string]any{
		"model": "public-model", "input": "hi", "stream": true,
	}, secret)
	body := streamed.Body.String()
	if !strings.Contains(body, `"delta":"partial"`) {
		t.Fatalf("truncated stream did not forward partial output: %s", body)
	}
	for _, terminal := range []string{"response.completed", "response.output_text.done", "response.output_item.done"} {
		if strings.Contains(body, terminal) {
			t.Fatalf("truncated gateway stream emitted %s: %s", terminal, body)
		}
	}
}
