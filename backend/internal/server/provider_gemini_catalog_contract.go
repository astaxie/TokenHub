package server

import (
	"fmt"
	"net/http"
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
		return geminiRouteIncompatible("model_output_limit_exceeded",
			fmt.Sprintf("%s supports at most %d output tokens per request through this adapter", modelID, outputLimit))
	}
	if raw := req.raw["reasoning"]; c.rejectNestedReasoning && len(raw) > 0 && string(raw) != "null" {
		return geminiRouteIncompatible("unsupported_reasoning_effort",
			fmt.Sprintf("%s requires reasoning_effort instead of nested reasoning", modelID))
	}
	if effort := normalizedReasoningEffort(req.ReasoningEffort); effort != nil && !slices.Contains(c.levels, *effort) {
		return geminiRouteIncompatible("unsupported_reasoning_effort",
			fmt.Sprintf("%s supports these thinking levels: %s", modelID, strings.Join(c.levels, ", ")))
	}
	return nil
}

// Rejections from local model checks do not indicate an upstream failure.
func geminiRouteIncompatible(code, message string) error {
	return &ProviderInvocationError{
		Err:         NewHTTPError(http.StatusBadRequest, code, message),
		Disposition: ProviderErrorRouteSkipped,
	}
}

// Fast admission avoids acquiring provider capacity for a request the native
// adapter will reject. A matching plugin can change or handle that request.
func (s *Server) geminiChatRouteCompatibility(call CallContext, route RouteSelection, req ChatCompletionRequest) error {
	modelID := geminiModelID(route.ProviderModel)
	contract := geminiContractFor(modelID)
	if contract.nonStreamLimit == 0 {
		return nil
	}
	adapter, err := s.adapterForRoute(route)
	if err != nil {
		return nil
	}
	stream := req.Stream
	switch adapter.(type) {
	case GeminiAdapter, *GeminiAdapter:
	case *GoogleSubscriptionAdapter:
		// The subscription transport always uses streamGenerateContent.
		stream = true
	default:
		return nil
	}
	const protocol = providerRouteProtocolChatCompletions
	if len(s.gatewayRequestTransformHooksForRoute(route, protocol)) > 0 ||
		len(s.gatewayProviderCallHooksForRoute(call, route, protocol, req.Stream)) > 0 {
		return nil
	}
	return contract.validate(modelID, req, contract.outputLimit(stream))
}
