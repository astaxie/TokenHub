package server

import "strings"

func currentAnthropicModelContract(model string) string {
	normalized := strings.ToLower(strings.TrimSpace(model))
	bestFamily := ""
	bestIndex := -1
	for _, family := range []string{
		"claude-fable-5-2",
		"claude-fable-5-1",
		"claude-opus-5-6",
		"claude-opus-5-5",
		"claude-sonnet-5-6",
		"claude-sonnet-5-5",
		"claude-haiku-5-5",
	} {
		index := strings.LastIndex(normalized, family)
		if index > bestIndex && anthropicModelBoundary(normalized, index-1) && anthropicModelBoundary(normalized, index+len(family)) {
			bestFamily = family
			bestIndex = index
		}
	}
	return bestFamily
}

// Preflight and conversion both use request copies. Omit legacy sampling
// defaults on newer Claude models without altering another route's request.
func prepareAnthropicControls(providerModel string, req *ChatCompletionRequest) (chatToolChoice, error) {
	family := currentAnthropicModelContract(providerModel)
	switch family {
	case "claude-opus-5-6", "claude-sonnet-5-6", "claude-fable-5-2":
		if req.requestedMaxTokens() > 128000 {
			return chatToolChoice{}, modelRouteIncompatible("model_output_limit_exceeded", "This model supports up to 128000 output tokens")
		}
		for _, key := range []string{"thinking", "reasoning"} {
			if v := req.raw[key]; len(v) > 0 && string(v) != "null" {
				return chatToolChoice{}, modelRouteIncompatible("unsupported_reasoning_effort", "This chat adapter accepts reasoning_effort for adaptive thinking")
			}
		}

		if req.TopK != nil || (req.Temperature != nil && req.TopP != nil) ||
			(req.Temperature != nil && *req.Temperature != 1) || (req.TopP != nil && *req.TopP != 0.99) {
			return chatToolChoice{}, modelRouteIncompatible("unsupported_sampling", "This model does not support custom sampling parameters")
		}
		req.Temperature, req.TopP = nil, nil
	}
	choice, err := parseChatToolChoice(req.ToolChoice)
	if err != nil {
		return chatToolChoice{}, err
	}
	if choice.Mode == "required" || choice.Mode == "function" {
		if family != "" && family != "claude-haiku-5-5" {
			return chatToolChoice{}, modelRouteIncompatible("unsupported_tool_choice", "This model supports auto or none tool choice, but not forced tool use")
		}
	}
	return choice, validateForcedChatTools(choice, req.Tools, false)
}

func (a AnthropicAdapter) chatRouteCompatibility(model string, req ChatCompletionRequest) error {
	if _, err := a.chatReasoningEffort(model, req); err != nil {
		return err
	}
	choice, err := prepareAnthropicControls(model, &req)
	if err == nil && (choice.Mode == "auto" || choice.Mode == "none") {
		// Even an optional tool must be representable on the native wire.
		_, err = parseChatTools(req.Tools)
	}
	return err
}
