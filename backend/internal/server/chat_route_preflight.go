package server

import "context"

// A plugin may implement custom tools even when the native converter cannot.
// Check forced references against the original declarations before a transform
// can remove them. Tool type is part of the identity.
func validateDelegatedChatTools(req ChatCompletionRequest) error {
	if choice, ok := req.ToolChoice.(map[string]any); ok && choice["type"] == "allowed_tools" {
		return validateAllowedChatTools(req.Tools, choice["allowed_tools"])
	}
	choice, err := parseChatToolChoiceWithCustom(req.ToolChoice, true)
	if err != nil {
		return err
	}
	return validateForcedChatTools(choice, req.Tools, true)
}

// Chat Completions represents an allowed subset with nested tool references.
// Validate it without changing the original payload passed to the plugin.
func validateAllowedChatTools(raw, subset any) error {
	allowed, _ := subset.(map[string]any)
	mode, _ := allowed["mode"].(string)
	refs, _ := allowed["tools"].([]any)
	if (mode != "auto" && mode != "required") || len(refs) == 0 {
		return modelRouteIncompatible("unsupported_tool_choice", "allowed_tools requires mode auto or required and a nonempty tools array")
	}
	tools, err := parseChatToolsWithCustom(raw, true)
	if err != nil {
		return err
	}
	declared := make(map[chatToolChoice]bool, len(tools))
	for _, tool := range tools {
		declared[chatToolChoice{Mode: tool.Kind, Name: tool.Name}] = true
	}
	for _, ref := range refs {
		choice, err := parseChatToolChoiceWithCustom(ref, true)
		if err != nil || !declared[choice] {
			return modelRouteIncompatible("unsupported_tool_choice", "Every allowed tool must be declared in tools")
		}
	}
	return nil
}

// Text-only adapters cannot honor a forced choice or an explicit subset.
func checkTextOnlyToolChoice(req ChatCompletionRequest) error {
	if req.ToolChoice != nil && req.ToolChoice != "auto" && req.ToolChoice != "none" {
		return modelRouteIncompatible("unsupported_tool_choice", "This provider cannot enforce tool choice")
	}
	return nil
}

// Use the same set of native converters before delegation and after rewriting.
// Other providers may accept their own tool types on the wire.
func hasNativeChatContract(adapter ProviderAdapter) bool {
	switch adapter.(type) {
	case AnthropicAdapter, *AnthropicAdapter, GeminiAdapter, *GeminiAdapter, *GoogleSubscriptionAdapter,
		DifyAdapter, *DifyAdapter, MockAdapter, *MockAdapter:
		return true
	default:
		return false
	}
}

func (s *Server) preflightChatCandidate(ctx context.Context, call CallContext, route RouteSelection, req ChatCompletionRequest, playground bool) (*ChatCompletionRequest, error) {
	const protocol = providerRouteProtocolChatCompletions
	rewrite := s.canTransformProviderRequest(call, route, protocol)
	if !playground && !rewrite {
		// The public endpoint already filtered the original request before routing.
		return nil, nil
	}
	adapter, err := s.adapterForRoute(route)
	if err != nil {
		return nil, nil
	}
	if !hasNativeChatContract(adapter) {
		return nil, nil
	}
	if !playground {
		_, bridge := s.chatRouteBridge(route)
		if req.Stream {
			_, bridge = s.streamChatRouteBridge(route)
		}
		if bridge {
			return nil, nil
		}
	} else if err := s.nativeChatRouteCompatibility(call, route, req); err != nil {
		return nil, err
	}
	call.Stream = req.Stream
	if !rewrite || s.hasGatewayProviderCallHookForRoute(call, route, protocol) {
		return nil, nil
	}
	// An account transform may need freshly issued credentials. Refresh and
	// its failures belong to the leased attempt, including breaker accounting.
	if route.Resource != nil {
		if checker, ok := s.store.(providerNativeCredentialRefreshSupportChecker); ok && checker.SupportsNativeProviderResourceCredentialRefresh(*route.Resource) {
			return nil, nil
		}
		route = s.bindUpstreamResource(route)
	}
	if err := s.runGatewayChatRequestTransformHooks(ctx, call, route, &req); err != nil {
		return nil, err
	}
	if err := validateNativeChatRoute(adapter, route, req); err != nil {
		return nil, err
	}
	return &req, nil
}

// Prepare candidates lazily, in failover order. A staged request belongs to
// just this candidate and the first attempt. An effort retry needs a new patch.
func executeChatWithPreflight[T any](
	ctx context.Context, s *Server, routed RoutedCall, req ChatCompletionRequest, playground bool,
	invoke func(context.Context, RouteSelection, ChatCompletionRequest, bool, int) (T, Usage, error),
) (T, RouteSelection, Usage, []RouteAttempt, error) {
	allowFallback := normalizedReasoningEffort(req.ReasoningEffort) != nil
	prepare := func(ctx context.Context, candidate RouteSelection) (routedAttempt[T], error) {
		responses := playground && routeSupportsProviderProtocol(s.adapterRegistry, candidate, providerRouteProtocolCodexResponses)
		var staged *ChatCompletionRequest
		if responses {
			// Playground converts only messages and instructions. The public
			// Chat bridge separately translates and preserves function calls.
			if err := checkTextOnlyToolChoice(req); err != nil {
				return nil, err
			}
		} else {
			var err error
			staged, err = s.preflightChatCandidate(ctx, routed.Call, candidate, req, playground)
			if err != nil {
				return nil, err
			}
		}
		return func(ctx context.Context, route RouteSelection, omit bool, attempt int) (T, Usage, error) {
			var zero T
			prepared, err := s.prepareRouteForUpstream(ctx, route)
			if err != nil {
				return zero, Usage{}, err
			}
			if staged != nil && !omit {
				return invoke(ctx, prepared, *staged, omit, attempt)
			}
			upstream := req
			if omit {
				upstream.ReasoningEffort = nil
			}
			if !responses {
				if err := s.runGatewayChatRequestTransformHooks(ctx, routed.Call, prepared, &upstream); err != nil {
					return zero, Usage{}, err
				}
			}
			return invoke(ctx, prepared, upstream, omit, attempt)
		}, nil
	}
	return executeRoutedWithPreflight(ctx, s.store, routed, allowFallback, prepare)
}
