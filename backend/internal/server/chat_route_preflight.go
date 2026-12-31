package server

import (
	"context"
	"errors"
)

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

// Only explicit local validation before adapter dispatch can return this
// marker. A hook error, usage evidence or an upstream rejection cannot.
type unsentChatRequest struct{ error }

func (e *unsentChatRequest) Unwrap() error { return e.error }

// A delegated hook may have reported billable usage before a subscription
// resolves its wire protocol and rejects conversion. Retain that evidence.
type chatHookUsageKey struct{}
type chatHookUsage struct {
	reported bool
	usage    Usage
}

// Keep preflight side-effect free. Transforms and provider calls run only
// after the store grants capacity, on a fresh copy for each attempt.
func executeChatWithPreflight[T any](
	ctx context.Context, s *Server, routed RoutedCall, req ChatCompletionRequest, playground bool,
	invoke func(context.Context, RouteSelection, ChatCompletionRequest, bool, int) (T, Usage, error),
) (T, RouteSelection, Usage, []RouteAttempt, error) {
	allowFallback := normalizedReasoningEffort(req.ReasoningEffort) != nil
	prepare := func(_ context.Context, candidate RouteSelection) (routedAttempt[T], error) {
		responses := playground && routeSupportsProviderProtocol(s.adapterRegistry, candidate, providerRouteProtocolCodexResponses)
		if responses {
			// Playground converts only messages and instructions. The public
			// Chat bridge separately translates and preserves function calls.
			if err := checkTextOnlyToolChoice(req); err != nil {
				return nil, err
			}
		} else if playground {
			if err := s.nativeChatRouteCompatibility(routed.Call, candidate, req); err != nil {
				return nil, err
			}
		}
		return func(ctx context.Context, route RouteSelection, omit bool, attempt int) (T, Usage, error) {
			var zero T
			prepared, err := s.prepareRouteForUpstream(ctx, route)
			if err != nil {
				return zero, Usage{}, err
			}
			upstream := req
			if omit {
				upstream.ReasoningEffort = nil
			}
			if !responses {
				if err := s.runGatewayChatRequestTransformHooks(ctx, routed.Call, prepared, &upstream); err != nil {
					// A transform can explicitly skip this candidate before any
					// provider hook or native adapter has been invoked.
					if providerErrorDisposition(err) == ProviderErrorRouteSkipped {
						return zero, Usage{}, &unsentChatRequest{err}
					}
					return zero, Usage{}, err
				}
			}
			if !responses && len(s.gatewayProviderCallHooksForRoute(routed.Call, prepared, providerRouteProtocolChatCompletions, upstream.Stream)) > 0 {
				var evidence chatHookUsage
				result, usage, err := invoke(context.WithValue(ctx, chatHookUsageKey{}, &evidence), prepared, upstream, omit, attempt)
				var local *unsentChatRequest
				if evidence.reported && errors.As(err, &local) {
					return result, evidence.usage, local.error
				}
				return result, usage, err
			}
			return invoke(ctx, prepared, upstream, omit, attempt)
		}, nil
	}
	return executeRoutedWithPreflight(ctx, s.store, routed, allowFallback, prepare)
}

func (s *Server) validateChatAfterHooks(call CallContext, route RouteSelection, req ChatCompletionRequest, stream bool) error {
	// The public bridge has already checked the original input. Recheck
	// only when a scoped writer could have changed the conversion.
	if s.canTransformProviderRequest(call, route, providerRouteProtocolChatCompletions) {
		bridge, ok := s.chatRouteBridge(route)
		if stream {
			bridge, ok = s.streamChatRouteBridge(route)
		}
		if ok && bridge.ChatCompatible != nil {
			return bridge.ChatCompatible(req)
		}
	}
	adapter, err := s.adapterForRoute(route)
	if err != nil || !hasNativeChatContract(adapter) {
		return nil
	}
	return validateNativeChatRoute(adapter, route, req)
}
