package server

import (
	"net/http"
	"strings"
)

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

func validateCurrentAnthropicToolChoice(model string, choice chatToolChoice) error {
	family := currentAnthropicModelContract(model)
	if family != "" && family != "claude-haiku-5-5" {
		if choice.Mode == "required" || choice.Mode == "function" {
			return NewHTTPError(http.StatusBadRequest, "unsupported_tool_choice", "This model supports auto or none tool choice, but not forced tool use")
		}
	}
	return nil
}
