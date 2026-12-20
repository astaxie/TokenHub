package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func responsesWebSearchRequest(t *testing.T, tool map[string]any, toolChoice any) (ResponsesRequest, ChatCompletionRequest) {
	t.Helper()
	request, err := responsesRequestFromMap(map[string]any{
		"model":        "public-model",
		"instructions": "Use search when useful.",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "What is new?"}}},
		},
		"tools": []any{
			map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}},
			tool,
		},
		"tool_choice": toolChoice,
	})
	if err != nil {
		t.Fatal(err)
	}
	chatRequest, err := responsesRequestToChatCompletion(request)
	if err != nil {
		t.Fatalf("responsesRequestToChatCompletion: %v", err)
	}
	return request, chatRequest
}

func TestResponsesWebSearchTranslatesToAnthropicAndReplays(t *testing.T) {
	request, chatRequest := responsesWebSearchRequest(t, map[string]any{
		"type":                "web_search",
		"external_web_access": true,
		"filters":             map[string]any{"allowed_domains": []any{"example.com", "docs.example.com"}},
		"user_location":       map[string]any{"type": "approximate", "city": "Shanghai"},
	}, "auto")
	if len(chatRequest.hostedTools) != 1 {
		t.Fatalf("hosted tools = %#v", chatRequest.hostedTools)
	}
	payload, err := buildAnthropicRequest("claude-opus-5.5", chatRequest, nil)
	if err != nil {
		t.Fatalf("buildAnthropicRequest: %v", err)
	}
	tools, _ := anySlice(payload["tools"])
	var webTool map[string]any
	for _, rawTool := range tools {
		tool, _ := rawTool.(map[string]any)
		if mapStringValue(tool, "type") == anthropicWebSearchToolType {
			webTool = tool
		}
	}
	if webTool == nil {
		t.Fatalf("Anthropic web search tool missing: %#v", tools)
	}
	if webTool["name"] != "web_search" {
		t.Fatalf("web search tool name = %#v", webTool["name"])
	}
	if domains := stringListValue(webTool["allowed_domains"]); strings.Join(domains, ",") != "example.com,docs.example.com" {
		t.Fatalf("allowed_domains = %#v", webTool["allowed_domains"])
	}
	if location, _ := webTool["user_location"].(map[string]any); location["city"] != "Shanghai" {
		t.Fatalf("user_location = %#v", webTool["user_location"])
	}

	body := map[string]any{
		"content": []any{
			map[string]any{"type": "server_tool_use", "id": "srvtoolu_abc", "name": "web_search", "input": map[string]any{"query": "latest news"}},
			map[string]any{
				"type":        "web_search_tool_result",
				"tool_use_id": "srvtoolu_abc",
				"content": []any{map[string]any{
					"type": "web_search_result", "url": "https://example.com/news", "title": "News", "encrypted_content": "ENC_1",
				}},
			},
			map[string]any{"type": "text", "text": "Here is the answer."},
		},
		"stop_reason": "end_turn",
	}
	converted, err := anthropicChatResponseForRequest(body, chatRequest, Usage{})
	if err != nil {
		t.Fatalf("anthropicChatResponseForRequest: %v", err)
	}
	responses, err := chatResponseToResponses(converted, request, Usage{})
	if err != nil {
		t.Fatalf("chatResponseToResponses: %v", err)
	}
	output, _ := anySlice(responses["output"])
	if got := strings.Join(responseOutputTypes(responses), ","); got != "web_search_call,message" {
		t.Fatalf("Responses output types = %s, output = %#v", got, output)
	}
	search := output[0].(map[string]any)
	if search["type"] != "web_search_call" || search["status"] != "completed" || responsesWebSearchQuery(search) != "latest news" {
		t.Fatalf("web_search_call = %#v", search)
	}
	results, _ := anySlice(search["results"])
	if len(results) != 1 || results[0].(map[string]any)["encrypted_content"] != "ENC_1" {
		t.Fatalf("web_search_call results = %#v", search["results"])
	}

	// Replaying the assistant turn must restore Anthropic's paired server-tool blocks.
	replayRequest, err := responsesRequestFromMap(map[string]any{
		"model": "public-model",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "What is new?"},
			output[0],
			output[1],
			map[string]any{"type": "message", "role": "user", "content": "Summarize it."},
		},
		"tools": []any{
			map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}},
			map[string]any{"type": "web_search", "external_web_access": true},
		},
		"tool_choice": "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	replayChat, err := responsesRequestToChatCompletion(replayRequest)
	if err != nil {
		t.Fatalf("replay conversion: %v", err)
	}
	if len(replayChat.Messages) != 3 || len(replayChat.Messages[1].HostedToolCalls) != 1 {
		t.Fatalf("replay messages = %#v", replayChat.Messages)
	}
	encodedMessage, err := json.Marshal(replayChat.Messages[1])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encodedMessage), chatHostedToolCallsField) {
		t.Fatalf("internal hosted-tool field leaked into Chat JSON: %s", encodedMessage)
	}
	replayPayload, err := buildAnthropicRequest("claude-opus-5.5", replayChat, nil)
	if err != nil {
		t.Fatalf("replay buildAnthropicRequest: %v", err)
	}
	messages, _ := replayPayload["messages"].([]map[string]any)
	assistantBlocks, _ := messages[1]["content"].([]map[string]any)
	blockTypes := make([]string, 0, len(assistantBlocks))
	for _, block := range assistantBlocks {
		blockTypes = append(blockTypes, mapStringValue(block, "type"))
	}
	if strings.Join(blockTypes, ",") != "server_tool_use,web_search_tool_result,text" {
		t.Fatalf("replayed Anthropic blocks = %v (%#v)", blockTypes, assistantBlocks)
	}
	if assistantBlocks[0]["id"] != "srvtoolu_abc" || assistantBlocks[0]["input"].(map[string]any)["query"] != "latest news" {
		t.Fatalf("replayed server_tool_use = %#v", assistantBlocks[0])
	}
	resultBlocks, _ := anySlice(assistantBlocks[1]["content"])
	if len(resultBlocks) != 1 || resultBlocks[0].(map[string]any)["encrypted_content"] != "ENC_1" {
		t.Fatalf("replayed web_search_tool_result = %#v", assistantBlocks[1])
	}
}

func TestResponsesWebSearchDisabledDoesNotEnableProviderSearch(t *testing.T) {
	_, chatRequest := responsesWebSearchRequest(t, map[string]any{
		"type":                "web_search",
		"external_web_access": false,
	}, "auto")
	anthropicPayload, err := buildAnthropicRequest("claude-opus-5.5", chatRequest, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, rawTool := range anySliceMust(anthropicPayload["tools"]) {
		if mapStringValue(rawTool.(map[string]any), "type") == anthropicWebSearchToolType {
			t.Fatalf("external_web_access:false enabled Anthropic search: %#v", anthropicPayload["tools"])
		}
	}
	geminiPayload, err := buildGeminiRequest("gemini-test", chatRequest)
	if err != nil {
		t.Fatal(err)
	}
	for _, rawTool := range anySliceMust(geminiPayload["tools"]) {
		if _, exists := rawTool.(map[string]any)["googleSearch"]; exists {
			t.Fatalf("external_web_access:false enabled Gemini search: %#v", geminiPayload["tools"])
		}
	}
}

func TestAnthropicWebSearchStreamsThroughResponsesSink(t *testing.T) {
	request, _ := responsesWebSearchRequest(t, map[string]any{
		"type":                "web_search",
		"external_web_access": true,
	}, "auto")
	tools, err := responsesToolRegistryFor(request)
	if err != nil {
		t.Fatal(err)
	}
	anthropicSSE := strings.Join([]string{
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_ws\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-opus-5.5\",\"content\":[],\"usage\":{\"input_tokens\":8,\"output_tokens\":0}}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"server_tool_use\",\"id\":\"srvtoolu_stream\",\"name\":\"web_search\",\"input\":{}}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"query\\\":\\\"latest news\\\"}\"}}\n\n",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"web_search_tool_result\",\"tool_use_id\":\"srvtoolu_stream\",\"content\":[{\"type\":\"web_search_result\",\"title\":\"Example\",\"url\":\"https://example.com/news\",\"encrypted_content\":\"ENC_STREAM\"}]}}\n\n",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"text_delta\",\"text\":\"answer\"}}\n\n",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":2}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	}, "")
	var chatWire bytes.Buffer
	encoder := newOpenAIChatStreamEncoder(&chatWire, "public-model", true)
	if _, err := streamAnthropicChatForProviderWithHosted(strings.NewReader(anthropicSSE), encoder, Provider{}, true); err != nil {
		t.Fatalf("stream Anthropic: %v", err)
	}
	if !strings.Contains(chatWire.String(), `"hosted_tool_calls"`) || !strings.Contains(chatWire.String(), `"web_search_call"`) {
		t.Fatalf("Chat stream omitted hosted search call: %s", chatWire.String())
	}
	var responsesWire bytes.Buffer
	sink := newResponsesSSEStreamSink(&responsesWire, "public-model", tools)
	bridge := newChatSSEStreamBridge(sink, "public-model")
	if _, err := bridge.Write(chatWire.Bytes()); err != nil {
		t.Fatalf("bridge write: %v", err)
	}
	if _, err := bridge.Finish(Usage{}); err != nil {
		t.Fatalf("bridge finish: %v", err)
	}
	events := responsesSSEEvents(t, responsesWire.String())
	var completed map[string]any
	searchEvents := 0
	for _, event := range events {
		if event["type"] == "response.completed" {
			completed, _ = event["response"].(map[string]any)
		}
		if event["type"] == "response.output_item.done" {
			if item, _ := event["item"].(map[string]any); mapStringValue(item, "type") == "web_search_call" {
				searchEvents++
			}
		}
	}
	if completed == nil || searchEvents != 1 {
		t.Fatalf("completed=%#v searchEvents=%d wire=%s", completed, searchEvents, responsesWire.String())
	}
	output, _ := anySlice(completed["output"])
	if got := strings.Join(responseOutputTypes(completed), ","); got != "web_search_call,message" {
		t.Fatalf("output types = %s", got)
	}
	search := output[0].(map[string]any)
	if responsesWebSearchQuery(search) != "latest news" || search["status"] != "completed" {
		t.Fatalf("streamed search item = %#v", search)
	}
	resultBlocks, _ := anySlice(search["results"])
	if len(resultBlocks) != 1 || resultBlocks[0].(map[string]any)["encrypted_content"] != "ENC_STREAM" {
		t.Fatalf("streamed search results = %#v", search["results"])
	}
}

func TestGeminiWebSearchRequestAndResponseTranslation(t *testing.T) {
	request, chatRequest := responsesWebSearchRequest(t, map[string]any{
		"type":                "web_search",
		"external_web_access": true,
		"filters":             map[string]any{"allowed_domains": []any{"example.com"}},
	}, "auto")
	payload, err := buildGeminiRequest("gemini-test", chatRequest)
	if err != nil {
		t.Fatalf("buildGeminiRequest: %v", err)
	}
	geminiTools, _ := anySlice(payload["tools"])
	foundGoogleSearch := false
	for _, rawTool := range geminiTools {
		tool, _ := rawTool.(map[string]any)
		if googleSearch, ok := tool["googleSearch"].(map[string]any); ok {
			foundGoogleSearch = true
			if domains := stringListValue(googleSearch["includedDomains"]); len(domains) != 1 || domains[0] != "example.com" {
				t.Fatalf("googleSearch includedDomains = %#v", googleSearch["includedDomains"])
			}
		}
	}
	if !foundGoogleSearch {
		t.Fatalf("googleSearch tool missing: %#v", geminiTools)
	}

	body := map[string]any{
		"candidates": []any{map[string]any{
			"content": map[string]any{"role": "model", "parts": []any{map[string]any{"text": "Grounded answer"}}},
			"groundingMetadata": map[string]any{
				"webSearchQueries": []any{"latest news"},
				"groundingChunks":  []any{map[string]any{"web": map[string]any{"uri": "https://example.com/news", "title": "News"}}},
			},
			"finishReason": "STOP",
		}},
	}
	converted, err := geminiChatResponseForRequest(body, chatRequest, Usage{})
	if err != nil {
		t.Fatalf("geminiChatResponseForRequest: %v", err)
	}
	responses, err := chatResponseToResponses(converted, request, Usage{})
	if err != nil {
		t.Fatalf("chatResponseToResponses: %v", err)
	}
	if got := strings.Join(responseOutputTypes(responses), ","); got != "web_search_call,message" {
		t.Fatalf("Responses output types = %s (%#v)", got, responses)
	}
	search := anySliceMust(responses["output"])[0].(map[string]any)
	if responsesWebSearchQuery(search) != "latest news" || search["status"] != "completed" {
		t.Fatalf("search item = %#v", search)
	}
	action := search["action"].(map[string]any)
	sources, _ := anySlice(action["sources"])
	if len(sources) != 1 || sources[0].(map[string]any)["url"] != "https://example.com/news" {
		t.Fatalf("search sources = %#v", action["sources"])
	}

	_, noneRequest := responsesWebSearchRequest(t, map[string]any{
		"type":                "web_search",
		"external_web_access": true,
	}, "none")
	nonePayload, err := buildGeminiRequest("gemini-test", noneRequest)
	if err != nil {
		t.Fatal(err)
	}
	for _, rawTool := range anySliceMust(nonePayload["tools"]) {
		if _, exists := rawTool.(map[string]any)["googleSearch"]; exists {
			t.Fatalf("tool_choice=none must suppress googleSearch: %#v", nonePayload)
		}
	}
}

func TestGeminiWebSearchStreamsThroughResponsesSink(t *testing.T) {
	request, _ := responsesWebSearchRequest(t, map[string]any{
		"type":                "web_search",
		"external_web_access": true,
	}, "auto")
	tools, err := responsesToolRegistryFor(request)
	if err != nil {
		t.Fatal(err)
	}
	geminiSSE := strings.Join([]string{
		"data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Grounded \"}]}}]}\n\n",
		"data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"answer\"}]},\"finishReason\":\"STOP\",\"groundingMetadata\":{\"webSearchQueries\":[\"latest news\"],\"groundingChunks\":[{\"web\":{\"uri\":\"https://example.com/news\",\"title\":\"News\"}}]}}],\"usageMetadata\":{\"promptTokenCount\":4,\"candidatesTokenCount\":2,\"totalTokenCount\":6}}\n\n",
	}, "")
	var chatWire bytes.Buffer
	encoder := newOpenAIChatStreamEncoder(&chatWire, "public-model", true)
	if _, err := streamGeminiChatForProviderWithHosted(strings.NewReader(geminiSSE), encoder, Provider{}, true); err != nil {
		t.Fatalf("stream Gemini: %v", err)
	}
	var responsesWire bytes.Buffer
	sink := newResponsesSSEStreamSink(&responsesWire, "public-model", tools)
	bridge := newChatSSEStreamBridge(sink, "public-model")
	if _, err := bridge.Write(chatWire.Bytes()); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.Finish(Usage{}); err != nil {
		t.Fatal(err)
	}
	events := responsesSSEEvents(t, responsesWire.String())
	var completed map[string]any
	for _, event := range events {
		if event["type"] == "response.completed" {
			completed, _ = event["response"].(map[string]any)
		}
	}
	if completed == nil {
		t.Fatalf("missing completed event: %s", responsesWire.String())
	}
	output, _ := anySlice(completed["output"])
	var search map[string]any
	for _, rawItem := range output {
		item, _ := rawItem.(map[string]any)
		if item["type"] == "web_search_call" {
			search = item
		}
	}
	if search == nil || responsesWebSearchQuery(search) != "latest news" || search["status"] != "completed" {
		t.Fatalf("streamed Gemini search item = %#v", search)
	}
}

func TestResponsesToAnthropicUpstreamSupportsWebSearch(t *testing.T) {
	var captured map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode upstream body: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"id":"msg_ws","type":"message","role":"assistant","model":"claude-opus-5.5","content":[{"type":"server_tool_use","id":"srvtoolu_gateway","name":"web_search","input":{"query":"latest news"}},{"type":"web_search_tool_result","tool_use_id":"srvtoolu_gateway","content":[{"type":"web_search_result","title":"Example","url":"https://example.com/news","encrypted_content":"ENC_GATEWAY"}]},{"type":"text","text":"answer"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`)
	}))
	defer upstream.Close()
	server, _, secret := newProtocolTranslationGatewayServer(
		t,
		upstream.URL+"/anthropic",
		ProviderAnthropic,
		"claude-opus-5.5",
		"public-model",
		map[string]string{"upstream_protocol": string(UpstreamProtocolAnthropicMessages)},
		nil,
	)
	result := doJSON(t, server.Handler(), http.MethodPost, "/v1/responses", map[string]any{
		"model": "public-model",
		"input": "What is new?",
		"tools": []any{
			map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}},
			map[string]any{"type": "web_search", "external_web_access": true},
		},
		"tool_choice": "auto",
	}, secret)
	if result.Code != http.StatusOK {
		t.Fatalf("gateway status = %d body = %s", result.Code, result.Body)
	}
	upstreamTools, _ := anySlice(captured["tools"])
	found := false
	for _, rawTool := range upstreamTools {
		tool, _ := rawTool.(map[string]any)
		if mapStringValue(tool, "type") == anthropicWebSearchToolType {
			found = true
		}
	}
	if !found {
		t.Fatalf("upstream tools = %#v", upstreamTools)
	}
	response := decodeResponseBody(t, result.Body)
	if got := strings.Join(responseOutputTypes(response), ","); got != "web_search_call,message" {
		t.Fatalf("gateway output types = %s body = %s", got, result.Body)
	}
}

func TestResponsesAllowedToolsFiltersWebSearch(t *testing.T) {
	build := func(choice any) (ChatCompletionRequest, error) {
		request, err := responsesRequestFromMap(map[string]any{
			"model": "public-model",
			"input": "Search or look up.",
			"tools": []any{
				map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}},
				map[string]any{"type": "web_search", "external_web_access": true},
			},
			"tool_choice": choice,
		})
		if err != nil {
			t.Fatal(err)
		}
		return responsesRequestToChatCompletion(request)
	}

	hostedOnly, err := build(map[string]any{
		"type":  "allowed_tools",
		"mode":  "auto",
		"tools": []any{map[string]any{"type": "web_search"}},
	})
	if err != nil {
		t.Fatalf("hosted-only auto: %v", err)
	}
	if hostedOnly.Tools != nil || len(hostedOnly.hostedTools) != 1 {
		t.Fatalf("hosted-only auto = tools:%#v hosted:%#v", hostedOnly.Tools, hostedOnly.hostedTools)
	}

	mixed, err := build(map[string]any{
		"type": "allowed_tools",
		"mode": "auto",
		"tools": []any{
			map[string]any{"type": "function", "name": "lookup"},
			map[string]any{"type": "web_search"},
		},
	})
	if err != nil {
		t.Fatalf("mixed auto: %v", err)
	}
	if len(anySliceMust(mixed.Tools)) != 1 || len(mixed.hostedTools) != 1 {
		t.Fatalf("mixed auto = tools:%#v hosted:%#v", mixed.Tools, mixed.hostedTools)
	}

	clientOnly, err := build(map[string]any{
		"type":  "allowed_tools",
		"mode":  "auto",
		"tools": []any{map[string]any{"type": "function", "name": "lookup"}},
	})
	if err != nil {
		t.Fatalf("client-only auto: %v", err)
	}
	if len(anySliceMust(clientOnly.Tools)) != 1 || len(clientOnly.hostedTools) != 0 {
		t.Fatalf("client-only auto = tools:%#v hosted:%#v", clientOnly.Tools, clientOnly.hostedTools)
	}

	_, err = build(map[string]any{
		"type":  "allowed_tools",
		"mode":  "required",
		"tools": []any{map[string]any{"type": "web_search"}},
	})
	if err == nil || AsHTTPError(err).Code != "unsupported_tool_choice" {
		t.Fatalf("required hosted-only error = %v", err)
	}

	hostedOnlyRequest, err := responsesRequestFromMap(map[string]any{
		"model":       "public-model",
		"input":       "Search.",
		"tools":       []any{map[string]any{"type": "web_search", "external_web_access": true}},
		"tool_choice": "required",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = responsesRequestToChatCompletion(hostedOnlyRequest)
	if err == nil || AsHTTPError(err).Code != "unsupported_tool_choice" {
		t.Fatalf("required hosted-only tool_choice error = %v", err)
	}
}

func anySliceMust(value any) []any {
	items, ok := anySlice(value)
	if !ok {
		panic(fmt.Sprintf("expected slice, got %#v", value))
	}
	return items
}
