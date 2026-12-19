package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestResponsesRequestReplaysGeminiToolSignatureCarrier(t *testing.T) {
	carrier := geminiToolSignatureReasoningItem(map[string]string{"call_1": "opaque-gem"})
	request, err := responsesRequestFromMap(map[string]any{
		"model": "public-model",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "Look it up."},
			carrier,
			map[string]any{"type": "function_call", "call_id": "call_1", "name": "lookup", "arguments": `{"q":"x"}`},
			map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "ok"},
		},
		"tools": []any{map[string]any{
			"type":       "function",
			"name":       "lookup",
			"parameters": map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	chatRequest, err := responsesRequestToChatCompletion(request)
	if err != nil {
		t.Fatalf("convert Responses request: %v", err)
	}
	if len(chatRequest.Messages) != 3 {
		t.Fatalf("messages = %#v, want user, assistant, tool", chatRequest.Messages)
	}
	calls, _ := anySlice(chatRequest.Messages[1].ToolCalls)
	if len(calls) != 1 {
		t.Fatalf("assistant tool calls = %#v", chatRequest.Messages[1].ToolCalls)
	}
	call := calls[0].(map[string]any)
	if call["thought_signature"] != "gemini:opaque-gem" {
		t.Fatalf("tool call thought_signature = %#v", call["thought_signature"])
	}
	geminiPayload, err := buildGeminiRequest("gemini-test", chatRequest)
	if err != nil {
		t.Fatalf("build Gemini request: %v", err)
	}
	contents, _ := anySlice(geminiPayload["contents"])
	var replayed string
	for _, rawContent := range contents {
		content, _ := rawContent.(map[string]any)
		if content["role"] != "model" {
			continue
		}
		parts, _ := anySlice(content["parts"])
		for _, rawPart := range parts {
			part, _ := rawPart.(map[string]any)
			if _, ok := part["functionCall"].(map[string]any); ok {
				replayed, _ = part["thoughtSignature"].(string)
			}
		}
	}
	if replayed != "opaque-gem" {
		t.Fatalf("replayed Gemini thoughtSignature = %q, payload = %#v", replayed, geminiPayload)
	}
}

func TestChatResponseToResponsesCarriesGeminiToolSignature(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{
		"model": "public-model",
		"input": "Look it up.",
		"tools": []any{map[string]any{"type": "function", "name": "lookup"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []any{map[string]any{
					"id":                "call_1",
					"type":              "function",
					"thought_signature": "gemini:opaque-gem",
					"function":          map[string]any{"name": "lookup", "arguments": `{"q":"x"}`},
				}},
			},
			"finish_reason": "tool_calls",
		}},
	}
	response, err := chatResponseToResponses(body, request, Usage{})
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	output, _ := anySlice(response["output"])
	var carrier, functionCall map[string]any
	for _, rawItem := range output {
		item, _ := rawItem.(map[string]any)
		switch item["type"] {
		case "reasoning":
			carrier = item
		case "function_call":
			functionCall = item
		}
	}
	if carrier == nil || functionCall == nil {
		t.Fatalf("output = %#v, want function_call and opaque reasoning carrier", output)
	}
	decoded, ok := decodeGeminiToolSignatureCarrierEither(mapStringValue(carrier, "encrypted_content"))
	if !ok || decoded["call_1"] != "opaque-gem" {
		t.Fatalf("carrier = %#v, decoded = %#v", carrier, decoded)
	}
	if _, leaked := functionCall["thought_signature"]; leaked {
		t.Fatalf("nonstandard thought_signature leaked onto function_call: %#v", functionCall)
	}
}

func TestChatSSEStreamBridgeCarriesGeminiToolSignatureToResponses(t *testing.T) {
	request, err := responsesRequestFromMap(map[string]any{
		"model": "public-model",
		"input": "Look it up.",
		"tools": []any{map[string]any{"type": "function", "name": "lookup"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tools, err := responsesToolRegistryFor(request)
	if err != nil {
		t.Fatal(err)
	}
	wire := geminiToolSignatureChatSSE()
	var output bytes.Buffer
	sink := newResponsesSSEStreamSink(&output, "public-model", tools)
	bridge := newChatSSEStreamBridge(sink, "public-model")
	if _, err := bridge.Write([]byte(wire)); err != nil {
		t.Fatalf("write stream: %v", err)
	}
	if _, err := bridge.Finish(Usage{}); err != nil {
		t.Fatalf("finish stream: %v", err)
	}
	events := responsesSSEEvents(t, output.String())
	var completed map[string]any
	carrierID := ""
	for _, event := range events {
		if event["type"] == "response.completed" {
			completed, _ = event["response"].(map[string]any)
		}
	}
	if completed == nil {
		t.Fatalf("missing response.completed in %s", output.String())
	}
	items, _ := anySlice(completed["output"])
	var carrier map[string]any
	for _, rawItem := range items {
		item, _ := rawItem.(map[string]any)
		if item["type"] == "reasoning" {
			carrier = item
		}
	}
	if carrier == nil {
		t.Fatalf("completed output = %#v, want signature carrier", items)
	}
	carrierID, _ = carrier["id"].(string)
	decoded, ok := decodeGeminiToolSignatureCarrierEither(mapStringValue(carrier, "encrypted_content"))
	if !ok || decoded["call_1"] != "opaque-gem" {
		t.Fatalf("carrier = %#v, decoded = %#v", carrier, decoded)
	}
	added, done := 0, 0
	for _, event := range events {
		item, _ := event["item"].(map[string]any)
		if mapStringValue(item, "id") != carrierID || mapStringValue(item, "type") != "reasoning" {
			continue
		}
		switch event["type"] {
		case "response.output_item.added":
			added++
		case "response.output_item.done":
			done++
		}
	}
	if added != 1 || done != 1 {
		t.Fatalf("carrier events: added=%d done=%d\n%s", added, done, output.String())
	}
}

func TestCodexGeminiStreamSinkUsesPerToolSignature(t *testing.T) {
	var output bytes.Buffer
	sink := newCodexGeminiStreamSink(&output, "gemini-test", nil)
	bridge := newChatSSEStreamBridge(sink, "gemini-test")
	if _, err := bridge.Write([]byte(geminiToolSignatureChatSSE())); err != nil {
		t.Fatalf("write stream: %v", err)
	}
	if _, err := bridge.Finish(Usage{}); err != nil {
		t.Fatalf("finish stream: %v", err)
	}
	events := newSSEDecoder(strings.NewReader(output.String()))
	var signature string
	for {
		event, err := events.Next()
		if err != nil {
			break
		}
		payload, err := decodeSSEData(event)
		if err != nil {
			t.Fatalf("decode event: %v", err)
		}
		candidates, _ := anySlice(payload["candidates"])
		for _, rawCandidate := range candidates {
			candidate, _ := rawCandidate.(map[string]any)
			content, _ := candidate["content"].(map[string]any)
			parts, _ := anySlice(content["parts"])
			for _, rawPart := range parts {
				part, _ := rawPart.(map[string]any)
				if _, ok := part["functionCall"].(map[string]any); ok {
					signature, _ = part["thoughtSignature"].(string)
				}
			}
		}
	}
	if signature != "opaque-gem" {
		t.Fatalf("streamed Gemini thoughtSignature = %q, output = %s", signature, output.String())
	}
}

func TestGeminiNativeRequestPreservesRawToolSignatureThroughCarrier(t *testing.T) {
	payload := map[string]any{
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "Inspect."}}},
			map[string]any{"role": "model", "parts": []any{map[string]any{
				"functionCall":     map[string]any{"id": "call_raw", "name": "lookup", "args": map[string]any{"q": "x"}},
				"thoughtSignature": "opaque-native",
			}}},
			map[string]any{"role": "user", "parts": []any{map[string]any{
				"functionResponse": map[string]any{"id": "call_raw", "name": "lookup", "response": map[string]any{"result": "ok"}},
			}}},
		},
		"tools": []any{map[string]any{"functionDeclarations": []any{map[string]any{
			"name": "lookup", "parameters": map[string]any{"type": "object"},
		}}}},
	}
	request, _, err := geminiToResponsesRequest("public-model", payload, false)
	if err != nil {
		t.Fatalf("geminiToResponsesRequest: %v", err)
	}
	input, _ := anySlice(request.Input)
	var carrier map[string]any
	for _, rawItem := range input {
		item, _ := rawItem.(map[string]any)
		if item["type"] == "reasoning" {
			if decoded, ok := decodeGeminiToolSignatureCarrierEither(mapStringValue(item, "encrypted_content")); ok {
				if decoded["call_raw"] == "opaque-native" {
					carrier = item
				}
			}
		}
	}
	if carrier == nil {
		t.Fatalf("gemini request did not create a signature carrier: %#v", input)
	}
	chatRequest, err := responsesRequestToChatCompletion(request)
	if err != nil {
		t.Fatalf("responsesRequestToChatCompletion: %v", err)
	}
	var replayed string
	for _, message := range chatRequest.Messages {
		calls, _ := anySlice(message.ToolCalls)
		for _, rawCall := range calls {
			call, _ := rawCall.(map[string]any)
			if call["id"] == "call_raw" {
				replayed, _ = call["thought_signature"].(string)
			}
		}
	}
	if replayed != "gemini:opaque-native" {
		t.Fatalf("translated tool signature = %q, messages = %#v", replayed, chatRequest.Messages)
	}
	geminiPayload, err := buildGeminiRequest("gemini-test", chatRequest)
	if err != nil {
		t.Fatalf("buildGeminiRequest: %v", err)
	}
	if !strings.Contains(fmt.Sprint(geminiPayload), "opaque-native") {
		t.Fatalf("raw Gemini signature was not replayed: %#v", geminiPayload)
	}
}

func TestCodexResponsesToGeminiUsesCarrierSignature(t *testing.T) {
	body := map[string]any{
		"id": "resp_sig",
		"output": []any{
			map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "answer"}}},
			map[string]any{"type": "function_call", "call_id": "call_1", "name": "lookup", "arguments": `{"q":"x"}`},
			geminiToolSignatureReasoningItem(map[string]string{"call_1": "opaque-gem"}),
		},
	}
	converted, err := codexResponsesToGemini(body, "gemini-test", Usage{}, nil)
	if err != nil {
		t.Fatalf("codexResponsesToGemini: %v", err)
	}
	candidates, _ := anySlice(converted["candidates"])
	candidate, _ := candidates[0].(map[string]any)
	content, _ := candidate["content"].(map[string]any)
	parts, _ := anySlice(content["parts"])
	found := false
	for _, rawPart := range parts {
		part, _ := rawPart.(map[string]any)
		if call, ok := part["functionCall"].(map[string]any); ok {
			if call["name"] != "lookup" || part["thoughtSignature"] != "opaque-gem" {
				t.Fatalf("functionCall part = %#v", part)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("missing functionCall part: %#v", parts)
	}
}

func geminiToolSignatureChatSSE() string {
	chunks := []map[string]any{
		{"id": "chatcmpl_sig", "created": 1, "choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "id": "call_1", "type": "function",
				"function": map[string]any{"name": "lookup", "arguments": `{"q":`},
			}}},
		}}},
		{"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "thought_signature": "gemini:opaque-gem",
			}}},
		}}},
		{"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "function": map[string]any{"arguments": `"x"}`},
			}}},
		}}},
		{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}},
	}
	var wire strings.Builder
	for _, chunk := range chunks {
		encoded, err := json.Marshal(chunk)
		if err != nil {
			panic(err)
		}
		fmt.Fprintf(&wire, "data: %s\n\n", encoded)
	}
	wire.WriteString("data: [DONE]\n\n")
	return wire.String()
}
