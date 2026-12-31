package server

import (
	"context"
	"io"
	"net/http"
	"strings"
)

const (
	codexBridgeProtocolAnthropic = "anthropic_messages"
	codexBridgeProtocolChat      = "chat_completions"
)

func (s *Server) executeCodexAnthropicMessages(
	ctx context.Context,
	route RouteSelection,
	req anthropicMessagesRequest,
	headers http.Header,
) (map[string]any, Usage, error) {
	upstream, err := anthropicToBridgedResponsesRequest(route.Provider.Type, req)
	if err != nil {
		return nil, Usage{}, err
	}
	applyClaudeCodeCodexToolConstraints(&upstream, headers)
	resp, usage, err := s.invokeResponsesAdapter(ctx, route, upstream, codexAnthropicCompatibilityHeaders(headers, req.Raw))
	if providerResourceModelUnsupportedError(err) {
		s.removeProviderResourceModel(ctx, route)
	}
	if err != nil {
		return nil, usage, err
	}
	body, ok := resp.(map[string]any)
	if !ok {
		return nil, usage, NewHTTPError(http.StatusBadGateway, "provider_invalid_response", "Codex returned an invalid Responses payload")
	}
	converted, err := codexResponsesToAnthropic(body, req, usage)
	return converted, usage, err
}

// Claude Code can execute many Bash calls from one assistant turn at once. A
// Codex subscription account usually has a much smaller concurrency allowance,
// so that fan-out immediately exhausts the shared resource and causes every
// child request to retry. Keep API clients' normal Anthropic semantics, but ask
// the Codex model to emit one tool call per turn for the Claude Code CLI.
func applyClaudeCodeCodexToolConstraints(request *ResponsesRequest, headers http.Header) {
	if request == nil || request.raw == nil {
		return
	}
	userAgent := strings.ToLower(strings.TrimSpace(headers.Get("user-agent")))
	if !strings.HasPrefix(userAgent, "claude-cli/") {
		return
	}
	if _, hasTools := request.raw["parallel_tool_calls"]; !hasTools {
		return
	}
	request.raw = cloneRawJSON(request.raw, 0)
	setRawJSONField(request.raw, "parallel_tool_calls", false, true)
}

func (s *Server) executeRoutedChat(
	r *http.Request,
	routed RoutedCall,
	req ChatCompletionRequest,
) (any, RouteSelection, Usage, []RouteAttempt, error) {
	allowEffortFallback := normalizedReasoningEffort(req.ReasoningEffort) != nil
	return executeRoutedWithStore(r.Context(), s.store, routed, allowEffortFallback, func(ctx context.Context, route RouteSelection, omitReasoningEffort bool, _ int) (any, Usage, error) {
		route, err := s.prepareRouteForUpstream(ctx, route)
		if err != nil {
			return nil, Usage{}, err
		}
		upstreamReq := req
		if omitReasoningEffort {
			upstreamReq.ReasoningEffort = nil
		}
		if transformErr := s.runGatewayChatRequestTransformHooks(ctx, routed.Call, route, &upstreamReq); transformErr != nil {
			return nil, Usage{}, transformErr
		}
		if resp, usage, handled, err := s.runGatewayProviderCallHooks(ctx, routed.Call, route, upstreamReq, providerRouteProtocolChatCompletions); err != nil || handled {
			return resp, usage, err
		}
		return s.executeChatRoute(ctx, route, upstreamReq, r.Header)
	})
}

func (s *Server) executeChatRoute(
	ctx context.Context,
	route RouteSelection,
	req ChatCompletionRequest,
	headers http.Header,
) (any, Usage, error) {
	if bridge, ok := s.chatRouteBridge(route); ok {
		return bridge.ExecuteChat(s, ctx, route, req, headers)
	}
	adapter, err := s.adapterForRoute(route)
	if err != nil {
		return nil, Usage{}, err
	}
	return adapter.Chat(ctx, route.Provider, route.ProviderModel, req)
}

func (s *Server) executeCodexChatRoute(
	ctx context.Context,
	route RouteSelection,
	req ChatCompletionRequest,
	headers http.Header,
) (any, Usage, error) {
	upstream, err := chatToBridgedResponsesRequest(route.Provider.Type, req)
	if err != nil {
		return nil, Usage{}, err
	}
	resp, usage, err := s.invokeResponsesAdapter(ctx, route, upstream, codexChatCompatibilityHeaders(headers, req))
	if providerResourceModelUnsupportedError(err) {
		s.removeProviderResourceModel(ctx, route)
	}
	if err != nil {
		return nil, usage, err
	}
	body, ok := resp.(map[string]any)
	if !ok {
		return nil, usage, NewHTTPError(http.StatusBadGateway, "provider_invalid_response", "Codex returned an invalid Responses payload")
	}
	converted, err := codexResponsesToChat(body, req, usage)
	return converted, usage, err
}

func (s *Server) streamChatRoute(
	ctx context.Context,
	route RouteSelection,
	req ChatCompletionRequest,
	headers http.Header,
	writer io.Writer,
) (Usage, error) {
	if bridge, ok := s.streamChatRouteBridge(route); ok {
		return bridge.StreamChat(s, ctx, route, req, headers, writer)
	}
	adapter, err := s.adapterForRoute(route)
	if err != nil {
		return Usage{}, err
	}
	return adapter.ChatStream(ctx, route.Provider, route.ProviderModel, req, writer)
}

func (s *Server) canAdaptChatRequest(call CallContext, route RouteSelection, stream bool) bool {
	const protocol = providerRouteProtocolChatCompletions
	call.Stream = stream
	return s.canTransformProviderRequest(call, route, protocol) || s.hasGatewayProviderCallHookForRoute(call, route, protocol)
}

// Filter incompatible native routes before reserving capacity or recording
// an attempt. A matching plugin can change or handle the request itself.
func (s *Server) nativeChatRouteCompatibility(call CallContext, route RouteSelection, req ChatCompletionRequest) error {
	adapter, err := s.adapterForRoute(route)
	if err != nil {
		return nil
	}
	if s.canAdaptChatRequest(call, route, req.Stream) {
		switch adapter.(type) {
		case AnthropicAdapter, *AnthropicAdapter:
			choice, err := parseChatToolChoice(req.ToolChoice)
			if err != nil {
				return err
			}
			return validateAnthropicForcedTools(choice, req.Tools)
		}
		return nil
	}
	stream := req.Stream
	switch a := adapter.(type) {
	case AnthropicAdapter:
		return a.chatRouteCompatibility(route.ProviderModel, req)
	case *AnthropicAdapter:
		return a.chatRouteCompatibility(route.ProviderModel, req)
	case GeminiAdapter, *GeminiAdapter:
	case *GoogleSubscriptionAdapter:
		// The subscription transport always uses streamGenerateContent.
		stream = true
	default:
		return nil
	}
	modelID := geminiModelID(route.ProviderModel)
	contract := geminiContractFor(modelID)
	return contract.validate(modelID, req, contract.outputLimit(stream))
}

func (s *Server) compatibleChatRoutes(routed RoutedCall, req ChatCompletionRequest) (RoutedCall, error) {
	compatible := routed
	compatible.Routes = make([]RouteSelection, 0, len(routed.Routes))
	var firstErr error
	capability := AdapterCapabilityChat
	if req.Stream {
		capability = AdapterCapabilityChatStream
	}
	for _, route := range routed.Routes {
		bridge, ok := s.chatRouteBridge(route)
		if req.Stream {
			bridge, ok = s.streamChatRouteBridge(route)
		}
		var err error
		if ok && bridge.ChatCompatible != nil {
			err = bridge.ChatCompatible(req)
		} else if !ok && !s.routeSupportsAdapterCapabilityOrProviderCall(routed.Call, route, capability, providerRouteProtocolChatCompletions) {
			err = NewHTTPError(http.StatusNotImplemented, "provider_capability_not_supported", "Provider does not support the requested Chat Completions mode")
		} else if !ok {
			err = s.nativeChatRouteCompatibility(routed.Call, route, req)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		compatible.Routes = append(compatible.Routes, route)
	}
	if len(compatible.Routes) == 0 {
		if firstErr == nil {
			firstErr = ErrProviderMissing
		}
		return compatible, firstErr
	}
	return s.bindClaudeSubscriptionContinuation(compatible, claudeSubscriptionChatResultIDs(req))
}

func (s *Server) anthropicGatewayAffinity(
	apiKeyID string,
	model string,
	headers http.Header,
	raw map[string]any,
	routes []RouteSelection,
) (*RequestAffinity, error) {
	identifier, scope := anthropicSessionIdentifier(headers, raw)
	if scope == sessionScopeSession {
		if adapterType := s.firstRouteAdapterTypeWithCapability(routes, AdapterCapabilityAffinity); adapterType != "" {
			return resolveProviderBridgeAffinityWithPolicy(s.config.SecretKey, apiKeyID, adapterType, adapterSessionAffinityPolicy(s.adapterRegistry, adapterType), codexBridgeProtocolAnthropic, identifier)
		}
	}
	return s.anthropicCacheLocalityAffinity(apiKeyID, model, headers, raw)
}

func (s *Server) chatGatewayAffinity(
	apiKeyID string,
	headers http.Header,
	request ChatCompletionRequest,
	routes []RouteSelection,
) (*RequestAffinity, error) {
	identifier, scope := chatCompletionSessionIdentifier(headers, request)
	if scope == sessionScopeSession {
		if adapterType := s.firstRouteAdapterTypeWithCapability(routes, AdapterCapabilityAffinity); adapterType != "" {
			return resolveProviderBridgeAffinityWithPolicy(s.config.SecretKey, apiKeyID, adapterType, adapterSessionAffinityPolicy(s.adapterRegistry, adapterType), codexBridgeProtocolChat, identifier)
		}
	}
	return s.chatCacheLocalityAffinity(apiKeyID, headers, request)
}

func resolveProviderBridgeAffinity(
	secret string,
	apiKeyID string,
	adapterType string,
	affinityKind string,
	protocol string,
	identifier string,
) (*RequestAffinity, error) {
	return resolveProviderBridgeAffinityWithPolicy(secret, apiKeyID, adapterType, providerSessionAffinityPolicy{Kind: affinityKind}, protocol, identifier)
}

func resolveProviderBridgeAffinityWithPolicy(
	secret string,
	apiKeyID string,
	adapterType string,
	policy providerSessionAffinityPolicy,
	protocol string,
	identifier string,
) (*RequestAffinity, error) {
	policy = normalizedProviderSessionAffinityPolicy(policy)
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil, nil
	}
	if err := validateSessionIdentifier(identifier, "session_id_invalid", "Session identifier"); err != nil {
		return nil, err
	}
	adapterType = strings.TrimSpace(adapterType)
	if adapterType == "" {
		return nil, nil
	}
	return &RequestAffinity{
		AdapterType: adapterType,
		Kind:        policy.Kind,
		KeyHash:     deriveSessionAffinityKey(secret, apiKeyID, protocol+"\x00"+identifier),
	}, nil
}

func codexCompatibilityHeaders(source http.Header) http.Header {
	headers := source.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	if value := boundedHeaderValue(headers.Get("session-id")); value != "" {
		headers.Set("session-id", codexShortIdentifier(value))
	} else {
		for _, key := range []string{"x-tokenhub-session-id", "x-claude-code-session-id"} {
			if value := boundedHeaderValue(headers.Get(key)); value != "" {
				headers.Set("session-id", codexShortIdentifier(value))
				break
			}
		}
	}
	return headers
}

func codexAnthropicCompatibilityHeaders(source http.Header, raw map[string]any) http.Header {
	headers := codexCompatibilityHeaders(source)
	if identifier, scope := anthropicSessionIdentifier(source, raw); scope == sessionScopeSession {
		if identifier = boundedHeaderValue(identifier); identifier != "" {
			headers.Set("session-id", codexShortIdentifier(identifier))
		}
	}
	return headers
}

func codexChatCompatibilityHeaders(source http.Header, request ChatCompletionRequest) http.Header {
	headers := codexCompatibilityHeaders(source)
	if identifier, scope := chatCompletionSessionIdentifier(source, request); scope == sessionScopeSession {
		if identifier = boundedHeaderValue(identifier); identifier != "" {
			headers.Set("session-id", codexShortIdentifier(identifier))
		}
	}
	return headers
}
