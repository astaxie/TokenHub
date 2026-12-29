package server

// anthropicUsageFromRawMap reads one Anthropic usage snapshot. Anthropic reports
// the three input classes disjointly, so prompt tokens are their sum.
// Cache-creation tokens are also surfaced on their own field: they bill at a
// premium over base input, and folding them into the total alone would lose the
// distinction. A nil snapshot yields a zero usage.
func anthropicUsageFromRawMap(raw map[string]any) Usage {
	uncachedInputTokens := int64FromAny(raw["input_tokens"])
	cacheCreationInputTokens := int64FromAny(raw["cache_creation_input_tokens"])
	cachedInputTokens := int64FromAny(raw["cache_read_input_tokens"])
	cacheCreation, _ := raw["cache_creation"].(map[string]any)
	cacheCreation5mInputTokens := int64FromAny(cacheCreation["ephemeral_5m_input_tokens"])
	cacheCreation1hInputTokens := int64FromAny(cacheCreation["ephemeral_1h_input_tokens"])
	toolCalls, toolCallsOK := serverToolUseCounts(raw)
	usage := Usage{
		PromptTokens:            uncachedInputTokens + cacheCreationInputTokens + cachedInputTokens,
		CachedInputTokens:       cachedInputTokens,
		CacheWriteInputTokens:   cacheCreationInputTokens,
		CacheWrite5mInputTokens: cacheCreation5mInputTokens,
		CacheWrite1hInputTokens: cacheCreation1hInputTokens,
		CompletionTokens:        int64FromAny(raw["output_tokens"]),
		ToolCalls:               toolCalls,
		MeteringInvalid:         !toolCallsOK,
	}
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	return usage
}

// anthropicUsage reads the snapshot off a complete non-streaming response body.
func anthropicUsage(body map[string]any) Usage {
	usageMap, _ := body["usage"].(map[string]any)
	return anthropicUsageFromRawMap(usageMap)
}
