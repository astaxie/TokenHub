package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestResponsesRequestToChatPreservesMessagesToolsAndControls(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{
		"model":        "public-model",
		"instructions": "Be terse.",
		"input": []any{
			map[string]any{
				"type": "message",
				"role": "user",
				"content": []any{
					map[string]any{"type": "input_text", "text": "Inspect this "},
					map[string]any{"type": "input_image", "image_url": "https://example.com/a.png"},
				},
			},
			map[string]any{
				"type":              "reasoning",
				"summary":           []any{map[string]any{"type": "summary_text", "text": "Need a lookup."}},
				"encrypted_content": "anthropic:opaque",
			},
			map[string]any{
				"type":    "message",
				"role":    "assistant",
				"content": "I will call the tool.",
			},
			map[string]any{
				"type":      "function_call",
				"call_id":   "call_1",
				"name":      "lookup",
				"arguments": `{"q":"x"}`,
			},
			map[string]any{
				"type":    "function_call_output",
				"call_id": "call_1",
				"output":  "result",
			},
			map[string]any{
				"type":    "custom_tool_call",
				"call_id": "call_2",
				"name":    "apply_patch",
				"input":   "*** Begin Patch\n*** End Patch",
			},
			map[string]any{
				"type":    "custom_tool_call_output",
				"call_id": "call_2",
				"output":  "patched",
			},
		},
		"tools": []any{
			map[string]any{
				"type":        "function",
				"name":        "lookup",
				"description": "Look up a value",
				"parameters": map[string]any{
					"type":       "object",
					"properties": map[string]any{"q": map[string]any{"type": "string"}},
				},
			},
			map[string]any{
				"type":        "custom",
				"name":        "apply_patch",
				"description": "Apply a patch",
			},
		},
		"tool_choice":         map[string]any{"type": "function", "name": "lookup"},
		"parallel_tool_calls": false,
		"max_output_tokens":   256,
		"temperature":         0.2,
		"top_p":               0.9,
		"reasoning":           map[string]any{"effort": "high"},
		"text": map[string]any{"format": map[string]any{
			"type":   "json_schema",
			"name":   "answer",
			"strict": true,
			"schema": map[string]any{"type": "object"},
		}},
		"metadata":         map[string]any{"trace": "x"},
		"prompt_cache_key": "cache-1",
		"user":             "user-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	chatRequest, err := responsesRequestToChatCompletion(request)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}
	if chatRequest.Model != "public-model" || chatRequest.MaxTokens != 256 || chatRequest.Temperature == nil || *chatRequest.Temperature != 0.2 {
		t.Fatalf("generation controls were not preserved: %#v", chatRequest)
	}
	if chatRequest.ReasoningEffort == nil || *chatRequest.ReasoningEffort != "high" {
		t.Fatalf("reasoning effort = %#v", chatRequest.ReasoningEffort)
	}
	if chatRequest.ParallelToolCalls == nil || *chatRequest.ParallelToolCalls {
		t.Fatalf("parallel_tool_calls was not preserved: %#v", chatRequest.ParallelToolCalls)
	}
	if chatRequest.Metadata["trace"] != "x" || chatRequest.PromptCacheKey != "cache-1" || chatRequest.User != "user-1" {
		t.Fatalf("routing metadata was not preserved: %#v", chatRequest)
	}
	if len(chatRequest.Messages) != 6 {
		t.Fatalf("message count = %d, want 6: %#v", len(chatRequest.Messages), chatRequest.Messages)
	}
	if chatRequest.Messages[0].Role != "system" || chatRequest.Messages[0].Content != "Be terse." {
		t.Fatalf("instructions were not mapped to system: %#v", chatRequest.Messages[0])
	}
	parts, ok := anySlice(chatRequest.Messages[1].Content)
	if !ok || len(parts) != 2 {
		t.Fatalf("user multimodal content = %#v", chatRequest.Messages[1].Content)
	}
	assistant := chatRequest.Messages[2]
	if assistant.Role != "assistant" || assistant.Content != "I will call the tool." || assistant.ReasoningContent != "Need a lookup." || assistant.ReasoningSignature != "anthropic:opaque" {
		t.Fatalf("assistant continuation was not preserved: %#v", assistant)
	}
	calls, ok := anySlice(assistant.ToolCalls)
	if !ok || len(calls) != 1 {
		t.Fatalf("assistant tool calls = %#v", assistant.ToolCalls)
	}
	if chatRequest.Messages[3].Role != "tool" || chatRequest.Messages[3].ToolCallID != "call_1" || chatRequest.Messages[3].Content != "result" {
		t.Fatalf("function result was not preserved: %#v", chatRequest.Messages[3])
	}
	customAssistant := chatRequest.Messages[4]
	customCalls, _ := anySlice(customAssistant.ToolCalls)
	if len(customCalls) != 1 {
		t.Fatalf("custom tool call was not translated: %#v", customAssistant)
	}
	customCall := customCalls[0].(map[string]any)
	function := customCall["function"].(map[string]any)
	if function["name"] != "apply_patch" || function["arguments"] != `{"input":"*** Begin Patch\n*** End Patch"}` {
		t.Fatalf("custom tool wrapper = %#v", function)
	}
	if chatRequest.Messages[5].Role != "tool" || chatRequest.Messages[5].ToolCallID != "call_2" || chatRequest.Messages[5].Content != "patched" {
		t.Fatalf("custom tool result was not preserved: %#v", chatRequest.Messages[5])
	}
	tools, ok := anySlice(chatRequest.Tools)
	if !ok || len(tools) != 2 {
		t.Fatalf("translated tools = %#v", chatRequest.Tools)
	}
	secondTool := tools[1].(map[string]any)["function"].(map[string]any)
	required, _ := anySlice(secondTool["parameters"].(map[string]any)["required"])
	if len(required) != 1 || required[0] != "input" {
		t.Fatalf("custom tool input schema = %#v", secondTool["parameters"])
	}
	choice := chatRequest.ToolChoice.(map[string]any)
	if choice["type"] != "function" || choice["function"].(map[string]any)["name"] != "lookup" {
		t.Fatalf("tool choice was not converted: %#v", chatRequest.ToolChoice)
	}
	format := chatRequest.ResponseFormat.(map[string]any)
	if format["type"] != "json_schema" || format["json_schema"].(map[string]any)["name"] != "answer" {
		t.Fatalf("response format was not converted: %#v", chatRequest.ResponseFormat)
	}
}

func TestResponsesRequestToChatRejectsUnrepresentableState(t *testing.T) {
	cases := []struct {
		name string
		body map[string]any
		code string
	}{
		{"background", map[string]any{"model": "m", "input": "hi", "background": true}, "responses_background_unsupported"},
		{"store", map[string]any{"model": "m", "input": "hi", "store": true}, "responses_store_unsupported"},
		{"previous", map[string]any{"model": "m", "input": "hi", "previous_response_id": "resp_1"}, "responses_state_unsupported"},
		{"conversation", map[string]any{"model": "m", "input": "hi", "conversation": "conv_1"}, "responses_state_unsupported"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			request, err := responsesRequestFromMap(test.body)
			if err != nil {
				t.Fatal(err)
			}
			_, err = responsesRequestToChatCompletion(request)
			if err == nil || AsHTTPError(err).Code != test.code {
				t.Fatalf("error = %v, want %s", err, test.code)
			}
		})
	}
}

func TestChatResponseToResponsesPreservesReasoningToolKindsAndUsage(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{
		"model": "public-model",
		"input": "hi",
		"tools": []any{
			map[string]any{"type": "function", "name": "lookup"},
			map[string]any{"type": "custom", "name": "apply_patch"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"id": "chatcmpl_1",
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role":                "assistant",
				"content":             "Done",
				"reasoning_content":   "Planned the work",
				"reasoning_signature": "anthropic:opaque",
				"tool_calls": []any{
					map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "lookup", "arguments": `{"q":"x"}`}},
					map[string]any{"id": "call_2", "type": "function", "function": map[string]any{"name": "apply_patch", "arguments": `{"input":"*** Begin Patch"}`}},
				},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4, "total_tokens": 14},
	}

	response, err := chatResponseToResponses(body, request, Usage{})
	if err != nil {
		t.Fatal(err)
	}
	if response["object"] != "response" || response["status"] != "completed" || response["model"] != "public-model" {
		t.Fatalf("response envelope = %#v", response)
	}
	output, _ := anySlice(response["output"])
	if len(output) != 4 {
		t.Fatalf("output item count = %d, want 4: %#v", len(output), output)
	}
	types := make([]string, 0, len(output))
	for _, raw := range output {
		types = append(types, raw.(map[string]any)["type"].(string))
	}
	if got := strings.Join(types, ","); got != "reasoning,message,function_call,custom_tool_call" {
		t.Fatalf("output types = %s", got)
	}
	reasoning := output[0].(map[string]any)
	if reasoning["encrypted_content"] != "anthropic:opaque" {
		t.Fatalf("reasoning continuation lost: %#v", reasoning)
	}
	custom := output[3].(map[string]any)
	if custom["call_id"] != "call_2" || custom["input"] != "*** Begin Patch" || custom["name"] != "apply_patch" {
		t.Fatalf("custom tool item = %#v", custom)
	}
	usage := response["usage"].(map[string]any)
	if usage["input_tokens"] != int64(10) || usage["output_tokens"] != int64(4) || usage["total_tokens"] != int64(14) {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestChatSSEStreamBridgeProducesResponsesEvents(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{
		"model": "public-model",
		"input": "hi",
		"tools": []any{
			map[string]any{"type": "function", "name": "lookup"},
			map[string]any{"type": "custom", "name": "apply_patch"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	chunks := []any{
		map[string]any{"id": "chatcmpl_1", "created": 123, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "reasoning_content": "thi"}}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"reasoning_content": "nk"}}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"reasoning_signature": "anthropic:sig"}}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "Hel"}}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "lo"}}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_1", "type": "function", "function": map[string]any{"name": "lookup", "arguments": `{"q":`}}}}}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_1", "type": "function", "function": map[string]any{"name": "lookup", "arguments": `"x"}`}}}}}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 1, "id": "call_2", "type": "function", "function": map[string]any{"name": "apply_patch", "arguments": `{"input":"*** Begin Patch"}`}}}}}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}},
	}
	var wire strings.Builder
	for _, chunk := range chunks {
		encoded, err := json.Marshal(chunk)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&wire, "data: %s\n\n", encoded)
	}
	wire.WriteString("data: [DONE]\n\n")

	tools, err := responsesToolRegistryFor(request)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	sink := newResponsesSSEStreamSink(&output, "public-model", tools)
	bridge := newChatSSEStreamBridge(sink, "public-model")
	raw := []byte(wire.String())
	for len(raw) > 0 {
		size := 11
		if size > len(raw) {
			size = len(raw)
		}
		if _, err := bridge.Write(raw[:size]); err != nil {
			t.Fatalf("write chunk: %v", err)
		}
		raw = raw[size:]
	}
	usage, err := bridge.Finish(Usage{})
	if err != nil {
		t.Fatalf("finish bridge: %v", err)
	}
	if usage.TotalTokens != 15 {
		t.Fatalf("stream usage = %#v", usage)
	}

	eventTypes := map[string]int{}
	var reasoningSummary strings.Builder
	var completed map[string]any
	events := newSSEDecoder(strings.NewReader(output.String()))
	for {
		event, err := events.Next()
		if err != nil {
			break
		}
		payload, err := decodeSSEData(event)
		if err != nil || payload == nil {
			t.Fatalf("decode emitted event %q: %v", event.Raw, err)
		}
		eventType, _ := payload["type"].(string)
		eventTypes[eventType]++
		if eventType == "response.reasoning_summary_text.delta" {
			reasoningSummary.WriteString(mapStringValue(payload, "delta"))
		}
		if eventType == "response.completed" {
			completed, _ = payload["response"].(map[string]any)
		}
	}
	for _, eventType := range []string{
		"response.created",
		"response.reasoning_summary_text.delta",
		"response.output_text.delta",
		"response.function_call_arguments.delta",
		"response.function_call_arguments.done",
		"response.custom_tool_call_input.done",
		"response.completed",
	} {
		if eventTypes[eventType] == 0 {
			t.Fatalf("missing %s event in %s", eventType, output.String())
		}
	}
	if reasoningSummary.String() != "think" {
		t.Fatalf("reasoning summary deltas = %q", reasoningSummary.String())
	}
	if eventTypes["response.completed"] != 1 {
		t.Fatalf("completed event count = %d", eventTypes["response.completed"])
	}
	if completed == nil || completed["status"] != "completed" {
		t.Fatalf("completed response = %#v", completed)
	}
	items, _ := anySlice(completed["output"])
	if len(items) != 4 {
		t.Fatalf("completed output = %#v", items)
	}
	reasoning := items[0].(map[string]any)
	if reasoning["type"] != "reasoning" || reasoning["encrypted_content"] != "anthropic:sig" {
		t.Fatalf("completed reasoning item = %#v", reasoning)
	}
	functionCall := items[2].(map[string]any)
	if functionCall["type"] != "function_call" || functionCall["call_id"] != "call_1" || functionCall["name"] != "lookup" {
		t.Fatalf("completed function tool item = %#v", functionCall)
	}
	custom := items[3].(map[string]any)
	if custom["type"] != "custom_tool_call" || custom["input"] != "*** Begin Patch" {
		t.Fatalf("completed custom tool item = %#v", custom)
	}
}

func TestResponsesRequestToChatPreservesCodexNamespacesAndDropsHostedTools(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{
		"model":        "public-model",
		"instructions": "Be helpful.",
		"input": []any{
			map[string]any{
				"type": "additional_tools",
				"tools": []any{map[string]any{
					"type":       "function",
					"name":       "discovered_tool",
					"parameters": map[string]any{"type": "object", "properties": map[string]any{}},
				}},
			},
			map[string]any{
				"type":    "message",
				"role":    "developer",
				"content": []any{map[string]any{"type": "input_text", "text": "Developer context."}},
			},
			map[string]any{
				"type":    "message",
				"role":    "user",
				"content": []any{map[string]any{"type": "input_text", "text": "Spawn a worker."}},
			},
			map[string]any{
				"type":      "function_call",
				"namespace": "multi_agent_v1",
				"name":      "spawn_agent",
				"call_id":   "call_ns",
				"arguments": `{"agent":"worker"}`,
			},
			map[string]any{
				"type":    "function_call_output",
				"call_id": "call_ns",
				"output":  "spawned",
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
				"tools": []any{
					map[string]any{
						"type":        "function",
						"name":        "spawn_agent",
						"description": "Spawn a worker.",
						"strict":      false,
						"parameters":  map[string]any{"type": "object", "properties": map[string]any{}},
					},
				},
			},
			map[string]any{"type": "web_search", "external_web_access": false},
		},
		"tool_choice":         map[string]any{"type": "function", "namespace": "multi_agent_v1", "name": "spawn_agent"},
		"parallel_tool_calls": true,
		"prompt_cache_key":    "cache-session",
	})
	if err != nil {
		t.Fatal(err)
	}
	chatRequest, err := responsesRequestToChatCompletion(request)
	if err != nil {
		t.Fatalf("convert Codex request: %v", err)
	}
	if !chatRequest.promptCaching {
		t.Fatal("translated Responses request must enable provider cache breakpoints")
	}
	if len(chatRequest.Messages) != 5 {
		t.Fatalf("messages = %#v", chatRequest.Messages)
	}
	if chatRequest.Messages[0].Role != "system" || chatRequest.Messages[1].Role != "system" {
		t.Fatalf("instructions and developer role must map to system: %#v", chatRequest.Messages[:2])
	}
	if chatRequest.Messages[2].Role != "user" || chatRequest.Messages[3].Role != "assistant" || chatRequest.Messages[4].Role != "tool" {
		t.Fatalf("message ordering = %#v", chatRequest.Messages)
	}
	calls, _ := anySlice(chatRequest.Messages[3].ToolCalls)
	if len(calls) != 1 {
		t.Fatalf("assistant tool calls = %#v", chatRequest.Messages[3].ToolCalls)
	}
	call := calls[0].(map[string]any)
	if call["function"].(map[string]any)["name"] != "multi_agent_v1__spawn_agent" {
		t.Fatalf("namespaced replay tool name = %#v", call)
	}
	tools, _ := anySlice(chatRequest.Tools)
	if len(tools) != 3 {
		t.Fatalf("Chat tools = %#v, want function tools only", chatRequest.Tools)
	}
	names := []string{}
	for _, rawTool := range tools {
		tool := rawTool.(map[string]any)
		names = append(names, tool["function"].(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "exec_command,multi_agent_v1__spawn_agent,discovered_tool" {
		t.Fatalf("flattened tool names = %v", names)
	}
	choice, _ := chatRequest.ToolChoice.(map[string]any)
	if choice["function"].(map[string]any)["name"] != "multi_agent_v1__spawn_agent" {
		t.Fatalf("tool_choice = %#v", chatRequest.ToolChoice)
	}
	if chatRequest.ParallelToolCalls == nil || !*chatRequest.ParallelToolCalls {
		t.Fatalf("parallel_tool_calls = %#v", chatRequest.ParallelToolCalls)
	}
}

func TestResponsesRequestToChatAllowsOnlyHostedTools(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{
		"model":       "public-model",
		"input":       "hello",
		"tools":       []any{map[string]any{"type": "web_search"}},
		"tool_choice": "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	chatRequest, err := responsesRequestToChatCompletion(request)
	if err != nil {
		t.Fatalf("convert request with hosted tools: %v", err)
	}
	if chatRequest.Tools != nil || chatRequest.ToolChoice != nil || chatRequest.ParallelToolCalls != nil {
		t.Fatalf("hosted-only tools must be omitted from Chat request: %#v", chatRequest)
	}
}

func TestChatResponseToResponsesRestoresNamespacedToolIdentities(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{
		"model": "public-model",
		"input": "hello",
		"tools": []any{
			map[string]any{
				"type": "namespace",
				"name": "editor",
				"tools": []any{
					map[string]any{"type": "custom", "name": "apply_patch"},
				},
			},
			map[string]any{
				"type": "namespace",
				"name": "multi_agent_v1",
				"tools": []any{
					map[string]any{"type": "function", "name": "spawn_agent", "parameters": map[string]any{"type": "object"}},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []any{
					map[string]any{"id": "call_patch", "type": "function", "function": map[string]any{"name": "editor__apply_patch", "arguments": `{"input":"*** Begin Patch"}`}},
					map[string]any{"id": "call_spawn", "type": "function", "function": map[string]any{"name": "multi_agent_v1__spawn_agent", "arguments": `{}`}},
				},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5},
	}
	response, err := chatResponseToResponses(body, request, Usage{})
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	output, _ := anySlice(response["output"])
	if len(output) != 2 {
		t.Fatalf("output = %#v", output)
	}
	custom := output[0].(map[string]any)
	if custom["type"] != "custom_tool_call" || custom["name"] != "apply_patch" || custom["namespace"] != "editor" || custom["input"] != "*** Begin Patch" {
		t.Fatalf("custom namespace item = %#v", custom)
	}
	function := output[1].(map[string]any)
	if function["type"] != "function_call" || function["name"] != "spawn_agent" || function["namespace"] != "multi_agent_v1" {
		t.Fatalf("function namespace item = %#v", function)
	}
}

func TestChatSSEStreamRestoresNamespaceCustomToolCall(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{
		"model": "public-model",
		"input": "patch it",
		"tools": []any{
			map[string]any{
				"type":  "namespace",
				"name":  "editor",
				"tools": []any{map[string]any{"type": "custom", "name": "apply_patch"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tools, err := responsesToolRegistryFor(request)
	if err != nil {
		t.Fatal(err)
	}
	chunks := []any{
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_patch", "type": "function", "function": map[string]any{"name": "editor__apply_patch", "arguments": `{"input":"*** Begin`}}}}}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_patch", "function": map[string]any{"name": "editor__apply_patch", "arguments": ` Patch"}`}}}}}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}},
	}
	var wire strings.Builder
	for _, chunk := range chunks {
		encoded, err := json.Marshal(chunk)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&wire, "data: %s\n\n", encoded)
	}
	wire.WriteString("data: [DONE]\n\n")
	var output bytes.Buffer
	sink := newResponsesSSEStreamSink(&output, "public-model", tools)
	bridge := newChatSSEStreamBridge(sink, "public-model")
	if _, err := bridge.Write([]byte(wire.String())); err != nil {
		t.Fatalf("write stream: %v", err)
	}
	if _, err := bridge.Finish(Usage{}); err != nil {
		t.Fatalf("finish stream: %v", err)
	}
	events := responsesSSEEvents(t, output.String())
	var done map[string]any
	for _, event := range events {
		if event["type"] == "response.output_item.done" {
			done, _ = event["item"].(map[string]any)
		}
	}
	if done == nil || done["type"] != "custom_tool_call" || done["name"] != "apply_patch" || done["namespace"] != "editor" || done["call_id"] != "call_patch" || done["input"] != "*** Begin Patch" {
		t.Fatalf("streamed namespace custom tool = %#v\n%s", done, output.String())
	}
}
