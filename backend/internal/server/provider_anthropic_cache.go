package server

import "strings"

const anthropicEphemeralCacheType = "ephemeral"

// ensureAnthropicPromptCache adds explicit rolling cache breakpoints when a
// request reaches Anthropic Messages through a translated entrypoint. Anthropic
// caches only through cache_control markers; OpenAI-style prompt_cache_key hints
// alone do not enable prompt caching on a native Messages upstream.
func ensureAnthropicPromptCache(payload map[string]any) {
	if payload == nil {
		return
	}
	if !markAnthropicSystemCache(payload) {
		markAnthropicToolsCache(payload)
	}
	markAnthropicMessagesCache(payload)
}

func anthropicCacheControl() map[string]any {
	return map[string]any{"type": anthropicEphemeralCacheType}
}

func markAnthropicSystemCache(payload map[string]any) bool {
	blocks, ok := anthropicBlocks(payload["system"])
	if !ok {
		return false
	}
	for index := len(blocks) - 1; index >= 0; index-- {
		block := blocks[index]
		if block == nil {
			continue
		}
		if text, _ := block["text"].(string); strings.TrimSpace(text) == "" {
			continue
		}
		block["cache_control"] = anthropicCacheControl()
		return true
	}
	return false
}

func markAnthropicToolsCache(payload map[string]any) bool {
	tools, ok := anthropicBlocks(payload["tools"])
	if !ok {
		return false
	}
	for index := len(tools) - 1; index >= 0; index-- {
		tool := tools[index]
		if tool == nil {
			continue
		}
		if deferred, _ := tool["defer_loading"].(bool); deferred {
			continue
		}
		tool["cache_control"] = anthropicCacheControl()
		return true
	}
	return false
}

func markAnthropicMessagesCache(payload map[string]any) bool {
	messages, ok := anthropicBlocks(payload["messages"])
	if !ok {
		return false
	}
	for index := len(messages) - 1; index >= 0; index-- {
		message := messages[index]
		if message == nil {
			continue
		}
		role, _ := message["role"].(string)
		switch content := message["content"].(type) {
		case string:
			if strings.TrimSpace(content) == "" {
				continue
			}
			message["content"] = []map[string]any{{
				"type":          "text",
				"text":          content,
				"cache_control": anthropicCacheControl(),
			}}
			return true
		case []map[string]any:
			if markAnthropicMessageBlocksCache(content, role) {
				return true
			}
		case []any:
			blocks := make([]map[string]any, 0, len(content))
			for _, rawBlock := range content {
				block, _ := rawBlock.(map[string]any)
				blocks = append(blocks, block)
			}
			if markAnthropicMessageBlocksCache(blocks, role) {
				message["content"] = blocks
				return true
			}
		}
	}
	return false
}

func markAnthropicMessageBlocksCache(blocks []map[string]any, role string) bool {
	for index := len(blocks) - 1; index >= 0; index-- {
		block := blocks[index]
		if block == nil {
			continue
		}
		switch blockType, _ := block["type"].(string); blockType {
		case "text":
			if text, _ := block["text"].(string); strings.TrimSpace(text) == "" {
				continue
			}
		case "thinking", "redacted_thinking":
			if role == "assistant" {
				return false
			}
			continue
		}
		block["cache_control"] = anthropicCacheControl()
		return true
	}
	return false
}

func anthropicBlocks(value any) ([]map[string]any, bool) {
	switch typed := value.(type) {
	case []map[string]any:
		return typed, true
	case []any:
		blocks := make([]map[string]any, 0, len(typed))
		for _, raw := range typed {
			block, _ := raw.(map[string]any)
			blocks = append(blocks, block)
		}
		return blocks, true
	default:
		return nil, false
	}
}
