package server

import "testing"

func TestBuildAnthropicRequestAddsPromptCacheBreakpointsForTranslatedResponses(t *testing.T) {
	request := ChatCompletionRequest{
		Model: "public-model",
		Messages: []ChatMessage{
			{Role: "system", Content: "system prompt"},
			{Role: "user", Content: "first question"},
			{Role: "assistant", Content: "previous answer"},
			{Role: "user", Content: "latest question"},
		},
		promptCaching: true,
	}
	payload, err := buildAnthropicRequest("claude-opus-5.5", request, nil)
	if err != nil {
		t.Fatal(err)
	}
	system, _ := anthropicBlocks(payload["system"])
	if len(system) != 1 || system[0]["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("system cache marker = %#v", payload["system"])
	}
	messages, _ := anthropicBlocks(payload["messages"])
	if len(messages) != 3 {
		t.Fatalf("messages = %#v", messages)
	}
	lastContent, _ := anthropicBlocks(messages[2]["content"])
	if len(lastContent) != 1 || lastContent[0]["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("rolling message cache marker = %#v", messages[2])
	}
	firstContent, _ := anthropicBlocks(messages[0]["content"])
	if _, marked := firstContent[0]["cache_control"]; marked {
		t.Fatalf("older message must not carry a rolling marker: %#v", firstContent[0])
	}
}

func TestBuildAnthropicRequestUsesToolsCacheFallbackWithoutSystem(t *testing.T) {
	request := ChatCompletionRequest{
		Model: "public-model",
		Messages: []ChatMessage{
			{Role: "user", Content: "hello"},
		},
		Tools: []any{
			map[string]any{"type": "function", "function": map[string]any{"name": "first", "parameters": map[string]any{"type": "object"}}},
			map[string]any{"type": "function", "function": map[string]any{"name": "second", "parameters": map[string]any{"type": "object"}}},
		},
		promptCaching: true,
	}
	payload, err := buildAnthropicRequest("claude-opus-5.5", request, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools, _ := anthropicBlocks(payload["tools"])
	if len(tools) != 2 {
		t.Fatalf("tools = %#v", payload["tools"])
	}
	if _, marked := tools[0]["cache_control"]; marked {
		t.Fatalf("non-final tool must not carry cache control: %#v", tools[0])
	}
	if tools[1]["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("final tool cache marker = %#v", tools[1])
	}
	messages, _ := anthropicBlocks(payload["messages"])
	content, _ := anthropicBlocks(messages[0]["content"])
	if content[0]["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("message cache marker = %#v", content[0])
	}
}

func TestBuildAnthropicRequestLeavesPlainChatWithoutCacheHintsUnchanged(t *testing.T) {
	request := ChatCompletionRequest{
		Model: "public-model",
		Messages: []ChatMessage{
			{Role: "system", Content: "system prompt"},
			{Role: "user", Content: "hello"},
		},
	}
	payload, err := buildAnthropicRequest("claude-opus-5.5", request, nil)
	if err != nil {
		t.Fatal(err)
	}
	system, _ := anthropicBlocks(payload["system"])
	if _, marked := system[0]["cache_control"]; marked {
		t.Fatalf("plain Chat request must not gain cache control: %#v", system[0])
	}
	messages, _ := anthropicBlocks(payload["messages"])
	content, _ := anthropicBlocks(messages[0]["content"])
	if _, marked := content[0]["cache_control"]; marked {
		t.Fatalf("plain Chat message must not gain cache control: %#v", content[0])
	}
}

func TestBuildAnthropicRequestUsesPromptCacheKeyAsCacheHint(t *testing.T) {
	request := ChatCompletionRequest{
		Model: "public-model",
		Messages: []ChatMessage{
			{Role: "system", Content: "system prompt"},
			{Role: "user", Content: "hello"},
		},
		PromptCacheKey: "session-cache-key",
	}
	payload, err := buildAnthropicRequest("claude-opus-5.5", request, nil)
	if err != nil {
		t.Fatal(err)
	}
	system, _ := anthropicBlocks(payload["system"])
	if system[0]["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("prompt_cache_key did not enable cache markers: %#v", system[0])
	}
}

func TestEnsureAnthropicPromptCacheSkipsTrailingThinkingAssistant(t *testing.T) {
	payload := map[string]any{
		"messages": []map[string]any{
			{"role": "user", "content": []map[string]any{{"type": "text", "text": "cached question"}}},
			{"role": "assistant", "content": []map[string]any{{"type": "thinking", "thinking": "private", "signature": "sig"}}},
		},
	}
	ensureAnthropicPromptCache(payload)
	messages, _ := anthropicBlocks(payload["messages"])
	userContent, _ := anthropicBlocks(messages[0]["content"])
	if userContent[0]["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("previous user message was not selected as rolling breakpoint: %#v", messages)
	}
	assistantContent, _ := anthropicBlocks(messages[1]["content"])
	if _, marked := assistantContent[0]["cache_control"]; marked {
		t.Fatalf("thinking block must not receive cache_control: %#v", assistantContent[0])
	}
}
