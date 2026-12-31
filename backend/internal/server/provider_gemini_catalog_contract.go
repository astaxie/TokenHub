package server

import (
	"fmt"
	"slices"
	"strings"
)

type geminiCatalogContract struct {
	levels                []string
	nonStreamLimit        int64
	uppercaseLevels       bool
	rejectNestedReasoning bool
}

func geminiContractFor(modelID string) geminiCatalogContract {
	switch modelID {
	case "gemini-helium":
		return geminiCatalogContract{levels: []string{"minimal", "low", "medium", "high", "xhigh"},
			nonStreamLimit: 65536, uppercaseLevels: true, rejectNestedReasoning: true}
	case "gemini-4-hydrogen", "gemini-4-neon":
		return geminiCatalogContract{levels: []string{"low", "medium", "high", "xhigh"}, nonStreamLimit: 65536}
	case "gemini-4-carbon", "gemini-4-argon":
		// Non-streaming calls require continuation after 32K. The adapter makes one request.
		return geminiCatalogContract{levels: []string{"low", "medium", "high"}, nonStreamLimit: 32768}
	default:
		return geminiCatalogContract{}
	}
}

func (c geminiCatalogContract) outputLimit(stream bool) int64 {
	if stream && c.nonStreamLimit != 0 {
		return 65536
	}
	return c.nonStreamLimit
}

func (c geminiCatalogContract) validate(modelID string, req ChatCompletionRequest, outputLimit int64) error {
	if outputLimit == 0 {
		return nil
	}
	if req.requestedMaxTokens() > outputLimit {
		return modelRouteIncompatible("model_output_limit_exceeded",
			fmt.Sprintf("%s supports at most %d output tokens per request through this adapter", modelID, outputLimit))
	}
	if raw := req.raw["reasoning"]; c.rejectNestedReasoning && len(raw) > 0 && string(raw) != "null" {
		return modelRouteIncompatible("unsupported_reasoning_effort",
			fmt.Sprintf("%s requires reasoning_effort instead of nested reasoning", modelID))
	}
	if effort := normalizedReasoningEffort(req.ReasoningEffort); effort != nil && !slices.Contains(c.levels, *effort) {
		return modelRouteIncompatible("unsupported_reasoning_effort",
			fmt.Sprintf("%s supports these thinking levels: %s", modelID, strings.Join(c.levels, ", ")))
	}
	return nil
}
