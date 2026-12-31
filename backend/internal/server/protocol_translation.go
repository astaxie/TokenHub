package server

import (
	"fmt"
	"net/http"
	"strings"
)

const providerUpstreamProtocolOption = "upstream_protocol"

// UpstreamProtocol is the wire protocol TokenHub uses to talk to a provider.
// It is intentionally separate from the inbound protocol used by a client and
// from the provider's authentication preset.
type UpstreamProtocol string

const (
	UpstreamProtocolOpenAIChat        UpstreamProtocol = "openai_chat"
	UpstreamProtocolOpenAIResponses   UpstreamProtocol = "openai_responses"
	UpstreamProtocolAnthropicMessages UpstreamProtocol = "anthropic_messages"
	UpstreamProtocolGemini            UpstreamProtocol = "gemini"
)

func normalizeUpstreamProtocol(value string) (UpstreamProtocol, bool) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	normalized = strings.ReplaceAll(normalized, "-", "_")
	switch UpstreamProtocol(normalized) {
	case UpstreamProtocolOpenAIChat,
		UpstreamProtocolOpenAIResponses,
		UpstreamProtocolAnthropicMessages,
		UpstreamProtocolGemini:
		return UpstreamProtocol(normalized), true
	default:
		return "", false
	}
}

// providerConfiguredUpstreamProtocol returns only an explicit operator choice.
// An empty value means the provider keeps its legacy protocol selection.
func providerConfiguredUpstreamProtocol(provider Provider) UpstreamProtocol {
	if provider.Options == nil {
		return ""
	}
	protocol, ok := normalizeUpstreamProtocol(provider.Options[providerUpstreamProtocolOption])
	if !ok || !upstreamProtocolAllowedForProviderType(provider.Type, protocol) {
		return ""
	}
	return protocol
}

func upstreamProtocolAllowedForProviderType(providerType string, protocol UpstreamProtocol) bool {
	switch protocol {
	case UpstreamProtocolOpenAIChat, UpstreamProtocolOpenAIResponses:
		return openAICompatibleProtocolProviderType(providerType)
	case UpstreamProtocolAnthropicMessages:
		return strings.EqualFold(strings.TrimSpace(providerType), ProviderAnthropic)
	case UpstreamProtocolGemini:
		return strings.EqualFold(strings.TrimSpace(providerType), ProviderGemini)
	default:
		return false
	}
}

// providerUpstreamProtocol resolves the effective upstream protocol. Anthropic
// and Gemini transports have one unambiguous wire format even without an
// explicit option; OpenAI-compatible providers remain in legacy auto mode until
// the operator selects Chat Completions or Responses.
func providerUpstreamProtocol(provider Provider) UpstreamProtocol {
	if protocol := providerConfiguredUpstreamProtocol(provider); protocol != "" {
		return protocol
	}
	switch strings.ToLower(strings.TrimSpace(provider.Type)) {
	case ProviderAnthropic:
		return UpstreamProtocolAnthropicMessages
	case ProviderGemini:
		return UpstreamProtocolGemini
	default:
		return ""
	}
}

func routeUpstreamProtocol(route RouteSelection) UpstreamProtocol {
	return providerUpstreamProtocol(route.Provider)
}

func openAICompatibleProtocolProviderType(providerType string) bool {
	switch strings.ToLower(strings.TrimSpace(providerType)) {
	case ProviderOpenAI, ProviderOpenAICompatible, "deepseek", "qwen", "local", ProviderKronk:
		return true
	default:
		return false
	}
}

func providerAdapterSupportsUpstreamProtocol(providerType string, descriptor AdapterDescriptor, protocol UpstreamProtocol) bool {
	switch protocol {
	case UpstreamProtocolOpenAIChat:
		return openAICompatibleProtocolProviderType(providerType) &&
			(adapterSupports(descriptor, AdapterCapabilityChat) || adapterSupports(descriptor, AdapterCapabilityChatStream))
	case UpstreamProtocolOpenAIResponses:
		return openAICompatibleProtocolProviderType(providerType) &&
			(adapterSupports(descriptor, AdapterCapabilityResponses) || adapterSupports(descriptor, AdapterCapabilityResponseStream))
	case UpstreamProtocolAnthropicMessages:
		return strings.EqualFold(strings.TrimSpace(providerType), ProviderAnthropic)
	case UpstreamProtocolGemini:
		return strings.EqualFold(strings.TrimSpace(providerType), ProviderGemini)
	default:
		return false
	}
}

// validateProviderUpstreamProtocol normalizes and validates the optional
// provider-level protocol override. Existing providers without the option keep
// their legacy behavior.
func validateProviderUpstreamProtocol(provider *Provider, descriptor AdapterDescriptor) error {
	if provider == nil {
		return nil
	}
	if provider.Options == nil {
		return nil
	}
	raw := strings.TrimSpace(provider.Options[providerUpstreamProtocolOption])
	if raw == "" {
		delete(provider.Options, providerUpstreamProtocolOption)
		return nil
	}
	protocol, ok := normalizeUpstreamProtocol(raw)
	if !ok {
		return NewHTTPError(
			http.StatusBadRequest,
			"provider_upstream_protocol_invalid",
			"upstream_protocol must be one of openai_chat, openai_responses, anthropic_messages, or gemini",
		)
	}
	if !providerAdapterSupportsUpstreamProtocol(provider.Type, descriptor, protocol) {
		return NewHTTPError(
			http.StatusBadRequest,
			"provider_upstream_protocol_unsupported",
			fmt.Sprintf("Provider type %q cannot use upstream protocol %q", provider.Type, protocol),
		)
	}
	provider.Options[providerUpstreamProtocolOption] = string(protocol)
	return nil
}

// providerUsesProtocolTranslation reports whether the provider's resolved
// upstream protocol should go through the protocol translation layer. OpenAI
// compatible providers without an explicit option remain on the legacy path.
func providerUsesProtocolTranslation(provider Provider) bool {
	return providerUpstreamProtocol(provider) != ""
}

// routeUsesTranslatedResponses reports whether a Responses request needs a
// translation into the provider's Chat-compatible transport. Native Responses
// and legacy auto routes continue through the existing passthrough path.
func routeUsesTranslatedResponses(route RouteSelection) bool {
	switch routeUpstreamProtocol(route) {
	case UpstreamProtocolOpenAIChat,
		UpstreamProtocolAnthropicMessages,
		UpstreamProtocolGemini:
		return true
	default:
		return false
	}
}

// routeTranslatesChatToResponses reports whether a Chat Completions request
// should be translated into an upstream Responses request.
func routeTranslatesChatToResponses(route RouteSelection) bool {
	return routeUpstreamProtocol(route) == UpstreamProtocolOpenAIResponses
}

// routeUsesResponsesForAnthropicInput reports whether an Anthropic Messages
// request should be translated into an upstream Responses request.
func routeUsesResponsesForAnthropicInput(route RouteSelection) bool {
	return routeUpstreamProtocol(route) == UpstreamProtocolOpenAIResponses
}

// routeSupportsAnthropicChatGateway reports whether an Anthropic Messages
// request can be converted into the route's Chat transport. Gemini and explicit
// Chat upstreams use their adapter's Chat method; legacy auto routes retain the
// descriptor-declared route-protocol behavior.
func (s *Server) routeSupportsAnthropicChatGateway(route RouteSelection) bool {
	protocol := routeUpstreamProtocol(route)
	if protocol == UpstreamProtocolOpenAIChat || protocol == UpstreamProtocolGemini {
		descriptor, ok := s.adapterRegistry.Describe(route.Provider.Type)
		return ok && (adapterSupports(descriptor, AdapterCapabilityChat) || adapterSupports(descriptor, AdapterCapabilityChatStream))
	}
	return routeSupportsProviderProtocol(s.adapterRegistry, route, providerRouteProtocolChatCompletions)
}

// supportsChatCapability reports whether a route has the Chat capability
// required by a protocol translation path.
func (s *Server) supportsChatCapability(route RouteSelection, stream bool) bool {
	descriptor, ok := s.adapterRegistry.Describe(route.Provider.Type)
	if !ok {
		return false
	}
	if stream {
		return adapterSupports(descriptor, AdapterCapabilityChatStream)
	}
	return adapterSupports(descriptor, AdapterCapabilityChat)
}

// supportsResponsesCapability reports whether a route's adapter natively
// implements Responses, without applying model-scoped legacy allowlists. It is
// used only when an operator explicitly selects the Responses protocol.
func (s *Server) supportsResponsesCapability(route RouteSelection, stream bool) bool {
	descriptor, ok := s.adapterRegistry.Describe(route.Provider.Type)
	if !ok {
		return false
	}
	if stream {
		return adapterSupports(descriptor, AdapterCapabilityResponseStream)
	}
	return adapterSupports(descriptor, AdapterCapabilityResponses)
}

// responsesGatewayRoutes filters candidate routes for /v1/responses and the
// Gemini CLI compatibility surface. Explicit and native non-Responses
// protocols are accepted when their Chat adapter can receive the translated
// request; legacy OpenAI-compatible routes keep the existing capability and
// model-allowlist filtering.
func (s *Server) responsesGatewayRoutes(call CallContext, routes []RouteSelection, stream bool, hookProtocol string) []RouteSelection {
	filtered := make([]RouteSelection, 0, len(routes))
	for _, route := range routes {
		if routeUsesTranslatedResponses(route) {
			capability := AdapterCapabilityChat
			if stream {
				capability = AdapterCapabilityChatStream
			}
			if s.routeSupportsAdapterCapabilityOrProviderCall(call, route, capability, hookProtocol) {
				filtered = append(filtered, route)
			}
			continue
		}
		if providerConfiguredUpstreamProtocol(route.Provider) == UpstreamProtocolOpenAIResponses {
			if s.supportsResponsesCapability(route, stream) || s.hasGatewayProviderCallHookForRoute(call, route, hookProtocol) {
				filtered = append(filtered, route)
			}
			continue
		}
		capability := AdapterCapabilityResponses
		if stream {
			capability = AdapterCapabilityResponseStream
		}
		if s.routeSupportsAdapterCapabilityOrProviderCall(call, route, capability, hookProtocol) {
			filtered = append(filtered, route)
		}
	}
	return filtered
}

// modelUsesTranslatedChatProtocol reports whether a route's protocol mismatch
// can be resolved by the chat translation layer. Non-chat modalities keep the
// existing endpoint validation because their adapters do not share that matrix.
func (s *Server) modelUsesTranslatedChatProtocol(modelName string, pending *Model) bool {
	var model Model
	found := pending != nil && pending.Name == modelName
	if found {
		model = *pending
	} else if s != nil && s.store != nil {
		for _, candidate := range s.store.ListModels() {
			if candidate.Name == modelName {
				model, found = candidate, true
				break
			}
		}
	}
	if !found {
		return true
	}
	modality := strings.ToLower(strings.TrimSpace(model.Modality))
	return modality == "" || modality == "chat"
}
