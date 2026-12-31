package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type anthropicMessagesRequest struct {
	Raw       map[string]any
	Model     string
	MaxTokens int
	Messages  []any
	Stream    bool
}

const anthropicMidConversationSystemBeta = "mid-conversation-system-2026-04-07"

func (s *Server) handleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	project, key, err := s.authenticate(r)
	if err != nil {
		writeAnthropicError(w, r, err)
		return
	}
	req, err := s.decodeAnthropicMessagesRequest(w, r, true)
	if err != nil {
		writeAnthropicError(w, r, err)
		return
	}
	admittedAt := time.Now().UTC()
	call, err := s.admitRoutedCall(w, r, project, key, req.Model, req.Stream, anthropicTokenReservation(req))
	if err != nil {
		requestID := s.finishRejectedCall(r, admittedAt, project, key, req.Model, req.Stream, err, guardrailAuditSummary{Model: req.Model})
		w.Header().Set("x-request-id", requestID)
		writeAnthropicError(w, r, err)
		return
	}
	if err := s.runGatewayAuthContextHooks(r.Context(), &call, r.Header); err != nil {
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, guardrailAuditSummary{Model: req.Model})
		writeAnthropicError(w, r, err)
		return
	}
	if err := s.runGatewayAnthropicDecodeNormalizeHooks(r.Context(), call, r.Header, &req); err != nil {
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, guardrailAuditSummary{Model: req.Model})
		writeAnthropicError(w, r, err)
		return
	}
	if err := s.runGatewayAdmissionHooks(r.Context(), call, r.Header, req.Raw, anthropicTokenReservation(req)); err != nil {
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, guardrailAuditSummary{Model: req.Model})
		writeAnthropicError(w, r, err)
		return
	}
	if err := s.runGatewayAnthropicPrivacyPreHooks(r.Context(), call, r.Header, &req); err != nil {
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, guardrailAuditSummary{Model: req.Model})
		writeAnthropicError(w, r, err)
		return
	}
	if err := s.runGatewayAnthropicGuardrailPreHooks(r.Context(), call, &req); err != nil {
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, guardrailAuditSummary{Model: req.Model})
		writeAnthropicError(w, r, err)
		return
	}
	if err := s.runGatewayAnthropicContextOptimizeHooks(r.Context(), call, &req); err != nil {
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, guardrailAuditSummary{Model: req.Model})
		writeAnthropicError(w, r, err)
		return
	}
	decision, err := s.evaluateOutboundGuardrails(r.Context(), call.Project.ID, anthropicGuardrailTargets(&req))
	auditPayload := guardrailRequestAuditPayload(req.Model, decision, req.Raw)
	if err != nil {
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, auditPayload)
		writeAnthropicError(w, r, err)
		return
	}
	if !req.Stream {
		resp, usage, hit, err := s.runGatewayCacheLookupHooks(r.Context(), call, req.Raw)
		if err != nil {
			s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, auditPayload)
			writeAnthropicError(w, r, err)
			return
		}
		if hit {
			resp, err = s.runGatewayResponsePostHooks(r.Context(), call, RouteSelection{}, resp, providerRouteProtocolAnthropic)
			if err != nil {
				s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, usage, err, auditPayload)
				writeAnthropicError(w, r, err)
				return
			}
			resp, err = s.runGatewayGuardrailPostHooks(r.Context(), call, RouteSelection{}, resp, usage, providerRouteProtocolAnthropic)
			if err != nil {
				s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, usage, err, auditPayload)
				writeAnthropicError(w, r, err)
				return
			}
			body, ok := resp.(map[string]any)
			if !ok {
				err := NewHTTPError(http.StatusBadGateway, "gateway_hook_response_invalid", "Gateway plugin returned an invalid response")
				s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, usage, err, auditPayload)
				writeAnthropicError(w, r, err)
				return
			}
			usage, err = s.runGatewayUsageAttributionHooks(r.Context(), call, RouteSelection{}, body, usage, providerRouteProtocolAnthropic)
			if err != nil {
				s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, usage, err, auditPayload)
				writeAnthropicError(w, r, err)
				return
			}
			s.finishSuccessfulRoutedCall(r, RoutedCall{Call: call}, RouteSelection{}, usage, nil, auditPayload, body)
			w.Header().Set("x-request-id", call.RequestID)
			w.Header().Set("x-tokenhub-cache", "hit")
			writeJSON(w, http.StatusOK, body)
			return
		}
	}
	routed, ok := s.prepareAnthropicRoutedCall(w, r, call, key, req, auditPayload)
	if !ok {
		return
	}
	if req.Stream {
		s.handleAnthropicMessagesStream(w, r, routed, req, auditPayload)
		return
	}
	resp, route, usage, attempts, err := s.executeRoutedAnthropicMessages(r, routed, req)
	if err != nil {
		s.finishFailedRoutedCall(r, routed, attempts, usage, err, auditPayload)
		writeAnthropicError(w, r, err)
		return
	}
	s.store.MarkRouteUsed(route.Route.ID)
	s.store.MarkProviderResourceUsed(routeResourceID(route))
	postResp, err := s.runGatewayResponsePostHooks(r.Context(), routed.Call, route, resp, providerRouteProtocolAnthropic)
	if err != nil {
		s.finishFailedRoutedCall(r, routed, attempts, usage, err, auditPayload)
		writeAnthropicError(w, r, err)
		return
	}
	resp, ok = postResp.(map[string]any)
	if !ok {
		err := NewHTTPError(http.StatusBadGateway, "gateway_hook_response_invalid", "Gateway plugin returned an invalid response")
		s.finishFailedRoutedCall(r, routed, attempts, usage, err, auditPayload)
		writeAnthropicError(w, r, err)
		return
	}
	postResp, err = s.runGatewayGuardrailPostHooks(r.Context(), routed.Call, route, resp, usage, providerRouteProtocolAnthropic)
	if err != nil {
		s.finishFailedRoutedCall(r, routed, attempts, usage, err, auditPayload)
		writeAnthropicError(w, r, err)
		return
	}
	resp, ok = postResp.(map[string]any)
	if !ok {
		err := NewHTTPError(http.StatusBadGateway, "gateway_hook_response_invalid", "Gateway plugin returned an invalid response")
		s.finishFailedRoutedCall(r, routed, attempts, usage, err, auditPayload)
		writeAnthropicError(w, r, err)
		return
	}
	usage, err = s.runGatewayUsageAttributionHooks(r.Context(), routed.Call, route, resp, usage, providerRouteProtocolAnthropic)
	if err != nil {
		s.finishFailedRoutedCall(r, routed, attempts, usage, err, auditPayload)
		writeAnthropicError(w, r, err)
		return
	}
	attempts = attemptsWithAttributedUsage(routed.Call, attempts, route, usage)
	s.runGatewayCacheWriteHooks(r.Context(), routed.Call, route, req.Raw, resp, usage, providerRouteProtocolAnthropic)
	s.finishSuccessfulRoutedCall(r, routed, route, usage, attempts, auditPayload, resp)
	w.Header().Set("x-request-id", routed.Call.RequestID)
	s.writeRouteHeaders(w, routed.Call, route, len(attempts))
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAnthropicCountTokens(w http.ResponseWriter, r *http.Request) {
	_, key, err := s.authenticate(r)
	if err != nil {
		writeAnthropicError(w, r, err)
		return
	}
	req, err := s.decodeAnthropicMessagesRequest(w, r, false)
	if err != nil {
		writeAnthropicError(w, r, err)
		return
	}
	if !keyCanAccessModel(s.store, key, req.Model) {
		writeAnthropicError(w, r, ErrModelNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"input_tokens": estimateAnthropicInputTokens(req.Raw),
	})
}

func (s *Server) decodeAnthropicMessagesRequest(w http.ResponseWriter, r *http.Request, requireMaxTokens bool) (anthropicMessagesRequest, error) {
	var raw map[string]any
	if err := s.decodeJSONLimit(w, r, &raw, s.config.MaxMultimodalRequestBytes); err != nil {
		return anthropicMessagesRequest{}, err
	}
	model, _ := raw["model"].(string)
	model = strings.TrimSpace(model)
	if model == "" {
		return anthropicMessagesRequest{}, NewHTTPError(http.StatusBadRequest, "missing_model", "model is required")
	}
	messages, ok := raw["messages"].([]any)
	if !ok || len(messages) == 0 {
		return anthropicMessagesRequest{}, NewHTTPError(http.StatusBadRequest, "missing_messages", "messages are required")
	}
	for _, item := range messages {
		message, ok := item.(map[string]any)
		if !ok {
			return anthropicMessagesRequest{}, NewHTTPError(http.StatusBadRequest, "invalid_message", "each message must be an object")
		}
		role, _ := message["role"].(string)
		if role != "user" && role != "assistant" && role != "system" {
			return anthropicMessagesRequest{}, NewHTTPError(http.StatusBadRequest, "invalid_message", "message role must be user, assistant, or system")
		}
		if _, exists := message["content"]; !exists {
			return anthropicMessagesRequest{}, NewHTTPError(http.StatusBadRequest, "invalid_message", "message content is required")
		}
	}
	maxTokens := int(int64FromAny(raw["max_tokens"]))
	if requireMaxTokens && maxTokens <= 0 {
		return anthropicMessagesRequest{}, NewHTTPError(http.StatusBadRequest, "invalid_max_tokens", "max_tokens must be greater than zero")
	}
	stream, _ := raw["stream"].(bool)
	return anthropicMessagesRequest{
		Raw:       raw,
		Model:     model,
		MaxTokens: maxTokens,
		Messages:  messages,
		Stream:    stream,
	}, nil
}

func keyCanAccessModel(store Store, key APIKey, model string) bool {
	for _, candidate := range accessibleModelMembership(store, key) {
		if candidate.Name == model || candidate.ID == model {
			return true
		}
	}
	return false
}

func (s *Server) prepareAnthropicRoutedCall(w http.ResponseWriter, r *http.Request, call CallContext, key APIKey, req anthropicMessagesRequest, auditPayload any) (RoutedCall, bool) {
	routes, err := s.store.SelectRouteCandidates(req.Model)
	if err != nil {
		err = s.annotateRoutingPolicyForCandidateError(&call, err)
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, auditPayload)
		writeAnthropicError(w, r, err)
		return RoutedCall{}, false
	}
	routes, err = s.resolveScopedRoutingPolicyForCall(&call, routes)
	if err != nil {
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, auditPayload)
		writeAnthropicError(w, r, err)
		return RoutedCall{}, false
	}
	routes, err = s.filterProviderAccountRoutesByModel(req.Model, routes)
	if err != nil {
		httpErr := AsHTTPError(err)
		s.store.FinishCall(call, RouteSelection{}, Usage{}, httpErr.Status, httpErr.Code, s.clientIP(r), r.UserAgent())
		s.recordRequestPayload(call.RequestID, auditPayload, auditErrorPayload(err, call.RequestID))
		writeAnthropicError(w, r, err)
		return RoutedCall{}, false
	}
	compatible, err := s.compatibleAnthropicRoutes(RoutedCall{
		Call:   call,
		Routes: routes,
	}, req)
	if err != nil {
		httpErr := AsHTTPError(err)
		s.store.FinishCall(call, RouteSelection{}, Usage{}, httpErr.Status, httpErr.Code, s.clientIP(r), r.UserAgent())
		s.recordRequestPayload(call.RequestID, auditPayload, auditErrorPayload(err, call.RequestID))
		writeAnthropicError(w, r, err)
		return RoutedCall{}, false
	}
	routes = compatible.Routes
	routes, err = s.runGatewayRouteCandidatesHooks(r.Context(), call, routes)
	if err != nil {
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, auditPayload)
		writeAnthropicError(w, r, err)
		return RoutedCall{}, false
	}
	affinity, err := s.anthropicGatewayAffinity(key.ID, req.Model, r.Header, req.Raw, routes)
	if err != nil {
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, auditPayload)
		writeAnthropicError(w, r, err)
		return RoutedCall{}, false
	}
	call.Affinity = affinity
	return RoutedCall{Call: call, Routes: s.planRouteOrderWithContext(r.Context(), call, routes), Affinity: affinity}, true
}
func (s *Server) executeRoutedAnthropicMessages(
	r *http.Request,
	routed RoutedCall,
	req anthropicMessagesRequest,
) (map[string]any, RouteSelection, Usage, []RouteAttempt, error) {
	compatible, compatibilityErr := s.compatibleAnthropicRoutes(routed, req)
	if compatibilityErr != nil {
		return nil, RouteSelection{}, Usage{}, nil, compatibilityErr
	}
	return executeRoutedWithStore(r.Context(), s.store, compatible, false, func(ctx context.Context, route RouteSelection, _ bool, _ int) (map[string]any, Usage, error) {
		route, err := s.prepareRouteForUpstream(ctx, route)
		if err != nil {
			return nil, Usage{}, err
		}
		upstreamReq := anthropicRequestForRoute(req, route)
		protocol := s.anthropicGatewayRouteProtocol(routed.Call, route)
		if transformErr := s.runGatewayAnthropicRequestTransformHooks(ctx, routed.Call, route, &upstreamReq, protocol); transformErr != nil {
			return nil, Usage{}, transformErr
		}
		if resp, usage, handled, err := s.runGatewayProviderCallHooks(ctx, routed.Call, route, upstreamReq.Raw, protocol); err != nil || handled {
			if err != nil {
				return nil, Usage{}, err
			}
			body, ok := resp.(map[string]any)
			if !ok {
				return nil, Usage{}, &ProviderInvocationError{
					Err:         NewHTTPError(http.StatusBadGateway, "gateway_hook_response_invalid", "Gateway plugin returned an invalid response"),
					Disposition: ProviderErrorPolicy,
				}
			}
			return body, usage, nil
		}
		return s.executeAnthropicMessagesRoute(ctx, route, upstreamReq, r.Header)
	})
}

func (s *Server) anthropicGatewayRouteProtocol(call CallContext, route RouteSelection) string {
	registry := s.adapterRegistry
	if routeSupportsProviderProtocol(registry, route, providerRouteProtocolAnthropic) || s.hasGatewayProviderCallHookForRoute(call, route, providerRouteProtocolAnthropic) {
		return providerRouteProtocolAnthropic
	}
	if bridge, ok := providerRouteBridgeForRoute(registry, route, anthropicRouteBridgeSupported); ok {
		return bridge.Protocol
	}
	if routeUsesResponsesForAnthropicInput(route) {
		return providerRouteProtocolResponses
	}
	if protocol := routeUpstreamProtocol(route); protocol == UpstreamProtocolOpenAIChat || protocol == UpstreamProtocolGemini {
		return providerRouteProtocolChatCompletions
	}
	if routeSupportsProviderProtocol(registry, route, providerRouteProtocolChatCompletions) {
		return providerRouteProtocolChatCompletions
	}
	return ""
}

func anthropicToOpenAIChatRequest(req anthropicMessagesRequest, provider Provider) (ChatCompletionRequest, error) {
	messages := make([]ChatMessage, 0, len(req.Messages)+1)
	if system, exists := req.Raw["system"]; exists {
		text, err := anthropicSystemText(system)
		if err != nil {
			return ChatCompletionRequest{}, err
		}
		if text != "" {
			messages = append(messages, ChatMessage{Role: "system", Content: text})
		}
	}
	for _, rawMessage := range req.Messages {
		message := rawMessage.(map[string]any)
		converted, err := anthropicMessageToOpenAI(message, provider)
		if err != nil {
			return ChatCompletionRequest{}, err
		}
		messages = append(messages, converted...)
	}
	tools, err := anthropicToolsToOpenAI(req.Raw["tools"])
	if err != nil {
		return ChatCompletionRequest{}, err
	}
	toolChoice, parallelToolCalls, err := anthropicToolChoiceToOpenAI(req.Raw["tool_choice"])
	if err != nil {
		return ChatCompletionRequest{}, err
	}
	temperature, err := optionalFloat(req.Raw["temperature"], "temperature")
	if err != nil {
		return ChatCompletionRequest{}, err
	}
	topP, err := optionalFloat(req.Raw["top_p"], "top_p")
	if err != nil {
		return ChatCompletionRequest{}, err
	}
	chatReq := ChatCompletionRequest{
		Model:             req.Model,
		Messages:          messages,
		Stream:            req.Stream,
		MaxTokens:         req.MaxTokens,
		Temperature:       temperature,
		TopP:              topP,
		Tools:             tools,
		ToolChoice:        toolChoice,
		ParallelToolCalls: parallelToolCalls,
	}
	if err := applyAnthropicReasoningOptions(req, provider, &chatReq); err != nil {
		return ChatCompletionRequest{}, err
	}
	if stop, ok := req.Raw["stop_sequences"].([]any); ok {
		values := make([]string, 0, len(stop))
		for _, item := range stop {
			value, ok := item.(string)
			if !ok {
				return ChatCompletionRequest{}, NewHTTPError(http.StatusBadRequest, "invalid_stop_sequences", "stop_sequences must contain strings")
			}
			values = append(values, value)
		}
		chatReq.Stop = values
	}
	return chatReq, nil
}

func optionalFloat(value any, field string) (*float64, error) {
	if value == nil {
		return nil, nil
	}
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return nil, NewHTTPError(http.StatusBadRequest, "invalid_"+field, field+" must be a number")
		}
		return &parsed, nil
	case float64:
		return &typed, nil
	default:
		return nil, NewHTTPError(http.StatusBadRequest, "invalid_"+field, field+" must be a number")
	}
}

func anthropicContentBlockType(block map[string]any) (string, error) {
	blockType, ok := block["type"].(string)
	if !ok || strings.TrimSpace(blockType) == "" {
		return "", NewHTTPError(http.StatusBadRequest, "invalid_content_block", "content block type must be a non-empty string")
	}
	return blockType, nil
}

func anthropicSystemText(value any) (string, error) {
	switch typed := value.(type) {
	case string:
		return typed, nil
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			block, ok := item.(map[string]any)
			if !ok {
				return "", NewHTTPError(http.StatusBadRequest, "invalid_content_block", "system content blocks must be objects")
			}
			blockType, err := anthropicContentBlockType(block)
			if err != nil {
				return "", err
			}
			if blockType != "text" {
				// Same reasoning as anthropicToolResultContent: an OpenAI wire
				// format has no representation for this block, and rejecting the
				// whole request strands the conversation because the block stays in
				// history. Claude Code's memory hooks inject non-text system blocks
				// after context compaction, so degrade them to text instead.
				//
				// Rejected before degradation:
				// return "", NewHTTPError(http.StatusBadRequest, "unsupported_content_block", "OpenAI-compatible routes support only text system blocks")
				parts = append(parts, fmt.Sprintf("[%s block omitted: this route supports text system blocks only]", blockType))
				continue
			}
			text, ok := block["text"].(string)
			if !ok {
				return "", NewHTTPError(http.StatusBadRequest, "invalid_content_block", "text block text must be a string")
			}
			parts = append(parts, text)
		}
		return strings.Join(parts, "\n"), nil
	default:
		return "", NewHTTPError(http.StatusBadRequest, "invalid_system", "system must be a string or an array of text blocks")
	}
}

func anthropicMessageToOpenAI(message map[string]any, provider Provider) ([]ChatMessage, error) {
	role, _ := message["role"].(string)
	if role == "system" {
		content, err := anthropicSystemText(message["content"])
		if err != nil {
			return nil, err
		}
		return []ChatMessage{{Role: "system", Content: content}}, nil
	}
	blocks, err := anthropicContentBlocks(message["content"])
	if err != nil {
		return nil, err
	}
	if role == "assistant" {
		return anthropicAssistantMessageToOpenAI(blocks, provider)
	}
	return anthropicUserMessageToOpenAI(blocks)
}

func anthropicContentBlocks(content any) ([]map[string]any, error) {
	switch typed := content.(type) {
	case string:
		return []map[string]any{{"type": "text", "text": typed}}, nil
	case []any:
		blocks := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			block, ok := item.(map[string]any)
			if !ok {
				return nil, NewHTTPError(http.StatusBadRequest, "invalid_content_block", "content blocks must be objects")
			}
			blocks = append(blocks, block)
		}
		return blocks, nil
	default:
		return nil, NewHTTPError(http.StatusBadRequest, "invalid_message", "message content must be a string or an array")
	}
}

func anthropicAssistantMessageToOpenAI(blocks []map[string]any, provider Provider) ([]ChatMessage, error) {
	contentBlocks := make([]map[string]any, 0, len(blocks))
	toolCalls := make([]map[string]any, 0)
	reasoning := ""
	for _, block := range blocks {
		blockType, _ := block["type"].(string)
		switch blockType {
		case "text", "image":
			part, err := anthropicBlockToOpenAIContentPart(block)
			if err != nil {
				return nil, err
			}
			contentBlocks = append(contentBlocks, part)
		case "tool_use":
			id, _ := block["id"].(string)
			name, _ := block["name"].(string)
			if id == "" || name == "" {
				return nil, NewHTTPError(http.StatusBadRequest, "invalid_tool_use", "tool_use requires id and name")
			}
			input := block["input"]
			if input == nil {
				input = map[string]any{}
			}
			arguments, err := json.Marshal(input)
			if err != nil {
				return nil, NewHTTPError(http.StatusBadRequest, "invalid_tool_use", "tool_use input must be JSON")
			}
			toolCalls = append(toolCalls, map[string]any{
				"id":   id,
				"type": "function",
				"function": map[string]any{
					"name":      name,
					"arguments": string(arguments),
				},
			})
		case "thinking":
			thinking, _ := block["thinking"].(string)
			signature, _ := block["signature"].(string)
			if providerPreservesReasoningContent(provider) && validGatewayReasoningSignature(provider, thinking, signature) {
				reasoning += thinking
			}
		case "redacted_thinking":
			// Redacted provider state cannot be reconstructed safely.
		default:
			return nil, NewHTTPError(
				http.StatusBadRequest,
				"unsupported_content_block",
				fmt.Sprintf("OpenAI-compatible routes do not support assistant content block type %q", blockType),
			)
		}
	}
	content := openAIContentFromParts(contentBlocks)
	if len(toolCalls) > 0 && content == nil {
		content = ""
	}
	message := ChatMessage{Role: "assistant", Content: content}
	message.ReasoningContent = reasoning
	if len(toolCalls) > 0 {
		message.ToolCalls = toolCalls
	}
	return []ChatMessage{message}, nil
}

func anthropicUserMessageToOpenAI(blocks []map[string]any) ([]ChatMessage, error) {
	toolMessages := make([]ChatMessage, 0)
	contentBlocks := make([]map[string]any, 0, len(blocks))
	for _, block := range blocks {
		blockType, err := anthropicContentBlockType(block)
		if err != nil {
			return nil, err
		}
		switch blockType {
		case "text", "image":
			part, err := anthropicBlockToOpenAIContentPart(block)
			if err != nil {
				return nil, err
			}
			contentBlocks = append(contentBlocks, part)
		case "tool_result":
			toolUseID, _ := block["tool_use_id"].(string)
			if toolUseID == "" {
				return nil, NewHTTPError(http.StatusBadRequest, "invalid_tool_result", "tool_result requires tool_use_id")
			}
			content, err := anthropicToolResultContent(block["content"])
			if err != nil {
				return nil, err
			}
			if isError, _ := block["is_error"].(bool); isError {
				if text, ok := content.(string); ok {
					content = "Error: " + text
				}
			}
			toolMessages = append(toolMessages, ChatMessage{
				Role:       "tool",
				Content:    content,
				ToolCallID: toolUseID,
			})
		default:
			// Same reasoning as anthropicToolResultContent: an unrepresentable
			// block degrades to text so the conversation keeps working, because a
			// rejected request would stay rejected for every later turn too.
			//
			// Rejected before degradation:
			// return nil, NewHTTPError(
			// 	http.StatusBadRequest,
			// 	"unsupported_content_block",
			// 	fmt.Sprintf("OpenAI-compatible routes do not support user content block type %q", blockType),
			// )
			contentBlocks = append(contentBlocks, map[string]any{
				"type": "text",
				"text": fmt.Sprintf("[%s block omitted: this route supports text and image content only]", blockType),
			})
		}
	}
	if content := openAIContentFromParts(contentBlocks); content != nil {
		toolMessages = append(toolMessages, ChatMessage{Role: "user", Content: content})
	}
	if len(toolMessages) == 0 {
		toolMessages = append(toolMessages, ChatMessage{Role: "user", Content: ""})
	}
	return toolMessages, nil
}

func anthropicBlockToOpenAIContentPart(block map[string]any) (map[string]any, error) {
	blockType, _ := block["type"].(string)
	if blockType == "text" {
		text, ok := block["text"].(string)
		if !ok {
			return nil, NewHTTPError(http.StatusBadRequest, "invalid_content_block", "text block text must be a string")
		}
		return map[string]any{"type": "text", "text": text}, nil
	}
	source, ok := block["source"].(map[string]any)
	if !ok {
		return nil, NewHTTPError(http.StatusBadRequest, "invalid_image", "image block source is required")
	}
	sourceType, _ := source["type"].(string)
	var imageURL string
	switch sourceType {
	case "base64":
		mediaType, _ := source["media_type"].(string)
		data, _ := source["data"].(string)
		if mediaType == "" || data == "" {
			return nil, NewHTTPError(http.StatusBadRequest, "invalid_image", "base64 image source requires media_type and data")
		}
		imageURL = "data:" + mediaType + ";base64," + data
	case "url":
		imageURL, _ = source["url"].(string)
		if imageURL == "" {
			return nil, NewHTTPError(http.StatusBadRequest, "invalid_image", "URL image source requires url")
		}
	default:
		return nil, NewHTTPError(http.StatusBadRequest, "unsupported_image_source", "OpenAI-compatible routes support base64 and URL image sources")
	}
	return map[string]any{
		"type":      "image_url",
		"image_url": map[string]any{"url": imageURL},
	}, nil
}

func openAIContentFromParts(parts []map[string]any) any {
	if len(parts) == 0 {
		return nil
	}
	if len(parts) == 1 && parts[0]["type"] == "text" {
		return parts[0]["text"]
	}
	result := make([]any, 0, len(parts))
	for _, part := range parts {
		result = append(result, part)
	}
	return result
}

func anthropicToolResultContent(content any) (any, error) {
	if content == nil {
		return "", nil
	}
	if text, ok := content.(string); ok {
		return text, nil
	}
	blocks, err := anthropicContentBlocks(content)
	if err != nil {
		return nil, err
	}
	parts := make([]map[string]any, 0, len(blocks))
	for _, block := range blocks {
		blockType, err := anthropicContentBlockType(block)
		if err != nil {
			return nil, err
		}
		if blockType != "text" && blockType != "image" {
			// An OpenAI-compatible upstream has no wire representation for this
			// block. Claude Code returns a document block for a PDF read, and
			// rejecting the request would strand the conversation: the block stays
			// in history, so every later turn fails at the same place. Degrade it
			// to text the model can reason about instead.
			//
			// Rejected before degradation:
			// return nil, NewHTTPError(http.StatusBadRequest, "unsupported_tool_result", "OpenAI-compatible routes support text and image tool results")
			parts = append(parts, map[string]any{
				"type": "text",
				"text": fmt.Sprintf("[%s block omitted: this route supports text and image tool results only]", blockType),
			})
			continue
		}
		part, err := anthropicBlockToOpenAIContentPart(block)
		if err != nil {
			return nil, err
		}
		parts = append(parts, part)
	}
	return openAIContentFromParts(parts), nil
}

func anthropicToolsToOpenAI(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	rawTools, ok := value.([]any)
	if !ok {
		return nil, NewHTTPError(http.StatusBadRequest, "invalid_tools", "tools must be an array")
	}
	tools := make([]any, 0, len(rawTools))
	for _, item := range rawTools {
		tool, ok := item.(map[string]any)
		if !ok {
			return nil, NewHTTPError(http.StatusBadRequest, "invalid_tool", "each tool must be an object")
		}
		if toolType, _ := tool["type"].(string); toolType != "" && toolType != "custom" {
			return nil, NewHTTPError(
				http.StatusBadRequest,
				"unsupported_tool",
				fmt.Sprintf("OpenAI-compatible routes do not support Anthropic tool type %q", toolType),
			)
		}
		name, _ := tool["name"].(string)
		if name == "" {
			return nil, NewHTTPError(http.StatusBadRequest, "invalid_tool", "tool name is required")
		}
		inputSchema, ok := tool["input_schema"].(map[string]any)
		if !ok {
			return nil, NewHTTPError(http.StatusBadRequest, "invalid_tool", "tool input_schema must be an object")
		}
		function := map[string]any{
			"name":       name,
			"parameters": inputSchema,
		}
		if description, ok := tool["description"].(string); ok && description != "" {
			function["description"] = description
		}
		if strict, ok := tool["strict"].(bool); ok {
			function["strict"] = strict
		}
		tools = append(tools, map[string]any{
			"type":     "function",
			"function": function,
		})
	}
	return tools, nil
}

func anthropicToolChoiceToOpenAI(value any) (any, *bool, error) {
	if value == nil {
		return nil, nil, nil
	}
	choice, ok := value.(map[string]any)
	if !ok {
		return nil, nil, NewHTTPError(http.StatusBadRequest, "invalid_tool_choice", "tool_choice must be an object")
	}
	choiceType, _ := choice["type"].(string)
	var converted any
	switch choiceType {
	case "auto", "":
		converted = "auto"
	case "any":
		converted = "required"
	case "none":
		converted = "none"
	case "tool":
		name, _ := choice["name"].(string)
		if name == "" {
			return nil, nil, NewHTTPError(http.StatusBadRequest, "invalid_tool_choice", "tool_choice tool requires name")
		}
		converted = map[string]any{
			"type":     "function",
			"function": map[string]any{"name": name},
		}
	default:
		return nil, nil, NewHTTPError(http.StatusBadRequest, "unsupported_tool_choice", "unsupported tool_choice type")
	}
	var parallel *bool
	if disabled, ok := choice["disable_parallel_tool_use"].(bool); ok {
		enabled := !disabled
		parallel = &enabled
	}
	return converted, parallel, nil
}

func openAIResponseToAnthropic(body map[string]any, model string, usage Usage, provider Provider) (map[string]any, error) {
	choices, ok := anySlice(body["choices"])
	if !ok || len(choices) == 0 {
		return nil, NewHTTPError(http.StatusBadGateway, "provider_invalid_response", "Provider response is missing choices")
	}
	choice, ok := choices[0].(map[string]any)
	if !ok {
		return nil, NewHTTPError(http.StatusBadGateway, "provider_invalid_response", "Provider choice is invalid")
	}
	message, ok := choice["message"].(map[string]any)
	if !ok {
		return nil, NewHTTPError(http.StatusBadGateway, "provider_invalid_response", "Provider choice is missing message")
	}
	content := make([]any, 0)
	if reasoning, _ := message["reasoning_content"].(string); reasoning != "" {
		content = append(content, map[string]any{
			"type":      "thinking",
			"thinking":  reasoning,
			"signature": gatewayReasoningSignature(provider, reasoning),
		})
	}
	if text := openAIMessageText(message["content"]); text != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	toolCalls, err := openAIToolCallsToAnthropic(message["tool_calls"])
	if err != nil {
		return nil, err
	}
	content = append(content, toolCalls...)
	if len(content) == 0 {
		content = append(content, map[string]any{"type": "text", "text": ""})
	}
	finishReason, _ := choice["finish_reason"].(string)
	stopReason := openAIFinishReasonToAnthropic(finishReason, len(toolCalls) > 0)
	id, _ := body["id"].(string)
	if id == "" {
		id = NewID("msg")
	}
	return map[string]any{
		"id":            id,
		"type":          "message",
		"role":          "assistant",
		"content":       content,
		"model":         model,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage":         anthropicUsageObject(usage),
	}, nil
}

func openAIMessageText(content any) string {
	switch typed := content.(type) {
	case string:
		return typed
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if text, ok := block["text"].(string); ok {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "")
	default:
		return ""
	}
}

func openAIToolCallsToAnthropic(value any) ([]any, error) {
	if value == nil {
		return nil, nil
	}
	rawCalls, ok := anySlice(value)
	if !ok {
		return nil, NewHTTPError(http.StatusBadGateway, "provider_invalid_response", "Provider tool_calls is invalid")
	}
	result := make([]any, 0, len(rawCalls))
	for _, item := range rawCalls {
		call, ok := item.(map[string]any)
		if !ok {
			return nil, NewHTTPError(http.StatusBadGateway, "provider_invalid_response", "Provider tool call is invalid")
		}
		id, _ := call["id"].(string)
		function, _ := call["function"].(map[string]any)
		name, _ := function["name"].(string)
		arguments, _ := function["arguments"].(string)
		if id == "" || name == "" {
			return nil, NewHTTPError(http.StatusBadGateway, "provider_invalid_response", "Provider tool call requires id and function name")
		}
		input := map[string]any{}
		if strings.TrimSpace(arguments) != "" {
			decoder := json.NewDecoder(strings.NewReader(arguments))
			decoder.UseNumber()
			if err := decoder.Decode(&input); err != nil {
				return nil, NewHTTPError(http.StatusBadGateway, "provider_invalid_response", "Provider tool call arguments are not valid JSON")
			}
		}
		result = append(result, map[string]any{
			"type":  "tool_use",
			"id":    id,
			"name":  name,
			"input": input,
		})
	}
	return result, nil
}

func anySlice(value any) ([]any, bool) {
	switch typed := value.(type) {
	case []any:
		return typed, true
	case []map[string]any:
		result := make([]any, 0, len(typed))
		for _, item := range typed {
			result = append(result, item)
		}
		return result, true
	default:
		return nil, false
	}
}

func anthropicUsageObject(usage Usage) map[string]any {
	usage.PromptTokens = maxInt64(usage.PromptTokens, 0)
	usage = clampBillableInputTokens(usage)
	return map[string]any{
		"input_tokens":                usage.PromptTokens - usage.CachedInputTokens - usage.CacheWriteInputTokens,
		"cache_creation_input_tokens": usage.CacheWriteInputTokens,
		"cache_read_input_tokens":     usage.CachedInputTokens,
		"output_tokens":               usage.CompletionTokens,
	}
}

func (s *Server) executeNativeAnthropicMessages(
	ctx context.Context,
	route RouteSelection,
	req anthropicMessagesRequest,
	headers http.Header,
) (map[string]any, Usage, error) {
	payload := nativeAnthropicPayload(req.Raw)
	payload["model"] = route.ProviderModel
	payload["stream"] = false
	resp, err := s.doNativeAnthropicRequest(ctx, route.Provider, "/v1/messages", payload, headers, false)
	if err != nil {
		return nil, Usage{}, err
	}
	defer resp.Body.Close()
	var body map[string]any
	decoder := json.NewDecoder(resp.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		return nil, Usage{}, NewHTTPError(http.StatusBadGateway, "provider_invalid_response", "Anthropic provider returned invalid JSON")
	}
	body["model"] = req.Model
	return body, anthropicUsage(body), nil
}

func (s *Server) doNativeAnthropicRequest(
	ctx context.Context,
	provider Provider,
	endpoint string,
	payload map[string]any,
	downstreamHeaders http.Header,
	stream bool,
) (*http.Response, error) {
	baseURL := strings.TrimRight(provider.BaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, anthropicEndpointURL(baseURL, endpoint), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	version := strings.TrimSpace(downstreamHeaders.Get("anthropic-version"))
	if version == "" {
		version = strings.TrimSpace(provider.Options["anthropic_version"])
	}
	if version == "" {
		version = "2023-06-01"
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("anthropic-version", version)
	if betas := strings.TrimSpace(downstreamHeaders.Get("anthropic-beta")); betas != "" {
		req.Header.Set("anthropic-beta", betas)
	}
	applyProviderHeaders(req.Header, provider.Headers)
	applyAnthropicProviderAuth(req, provider)
	// The native path builds its own request but must follow the same streaming
	// policy as the adapter registered for the provider type serving this route.
	adapter, ok := resolveTypedAdapter[AnthropicAdapter](s.adapterRegistry, provider.Type)
	if !ok {
		return nil, NewHTTPError(http.StatusServiceUnavailable, "provider_adapter_missing", "Anthropic adapter is not available")
	}
	resp, err := sendUpstream(adapter.Client, adapter.StreamClient, adapter.StreamIdleTimeout, req, stream)
	if err != nil {
		return nil, err
	}
	if err := checkProviderResponseForProvider(resp, provider); err != nil {
		return nil, err
	}
	return resp, nil
}

func cloneAnyMap(input map[string]any) map[string]any {
	output := make(map[string]any, len(input))
	for key, value := range input {
		output[key] = value
	}
	return output
}

func (s *Server) handleAnthropicMessagesStream(
	w http.ResponseWriter,
	r *http.Request,
	routed RoutedCall,
	req anthropicMessagesRequest,
	auditPayload any,
) {
	compatible, compatibilityErr := s.compatibleAnthropicRoutes(routed, req)
	if compatibilityErr != nil {
		s.finishFailedRoutedCall(r, routed, nil, Usage{}, compatibilityErr, auditPayload)
		writeAnthropicError(w, r, compatibilityErr)
		return
	}
	routed = compatible

	tracker := &streamWriteTracker{writer: w}
	_, route, usage, attempts, err := executeRoutedWithStore(r.Context(), s.store, routed, false,
		func(ctx context.Context, candidate RouteSelection, _ bool, attempt int) (struct{}, Usage, error) {
			prepared, prepareErr := s.prepareRouteForUpstream(ctx, candidate)
			if prepareErr != nil {
				return struct{}{}, Usage{}, prepareErr
			}
			attemptReq := anthropicRequestForRoute(req, prepared)
			protocol := s.anthropicGatewayRouteProtocol(routed.Call, prepared)
			if transformErr := s.runGatewayAnthropicRequestTransformHooks(ctx, routed.Call, prepared, &attemptReq, protocol); transformErr != nil {
				return struct{}{}, Usage{}, transformErr
			}
			// Defer the response headers until the first byte is written, at which
			// point prepared is the route that actually served the request.
			tracker.onFirstWrite = func() {
				w.Header().Set("content-type", "text/event-stream")
				w.Header().Set("cache-control", "no-cache")
				w.Header().Set("x-request-id", routed.Call.RequestID)
				s.writeRouteHeaders(w, routed.Call, prepared, attempt)
			}

			streamWriter := io.Writer(tracker)
			var transformer *gatewayStreamTransformWriter
			if s.hasGatewayStreamTransformHooksForRoute(prepared, protocol) {
				transformer = s.newGatewayStreamTransformWriter(ctx, routed.Call, prepared, protocol, tracker)
				streamWriter = transformer
			}
			_, streamUsage, handled, streamErr := s.runGatewayProviderCallHooksOutput(ctx, routed.Call, prepared, attemptReq, protocol, streamWriter)
			if !handled && streamErr == nil {
				switch protocol {
				case providerRouteProtocolAnthropic:
					streamUsage, streamErr = s.streamNativeAnthropicMessages(ctx, prepared, attemptReq, r.Header, streamWriter)
				case providerRouteProtocolChatCompletions:
					streamUsage, streamErr = s.streamOpenAIAsAnthropic(ctx, prepared, attemptReq, streamWriter)
				case providerRouteProtocolResponses:
					streamUsage, streamErr = s.streamCodexAsAnthropic(ctx, prepared, attemptReq, r.Header, streamWriter)
				default:
					if bridge, ok := providerRouteBridgeByProtocol(protocol, streamAnthropicRouteBridgeSupported); ok {
						streamUsage, streamErr = bridge.StreamAnthropic(s, ctx, prepared, attemptReq, r.Header, streamWriter)
					} else {
						streamErr = NewHTTPError(
							http.StatusNotImplemented,
							"provider_capability_not_supported",
							"Provider does not support the Anthropic Messages gateway",
						)
					}
				}
			}
			if transformer != nil {
				if closeErr := transformer.Close(); streamErr == nil && closeErr != nil {
					streamErr = closeErr
				}
			}
			return struct{}{}, streamUsage, classifyStreamError(ctx, streamErr, tracker.Wrote())
		})

	status, code := statusAndCode(err)
	if err == nil {
		// An upstream may complete with 200 and an empty body, in which case
		// onFirstWrite never ran and the client would receive none of the
		// streaming headers.
		tracker.ensureStarted()
		s.store.MarkRouteUsed(route.Route.ID)
		s.store.MarkProviderResourceUsed(routeResourceID(route))
	}
	routed.Call.StreamOutputCommitted = tracker.WroteData()
	routed.Call.FirstByteAt = tracker.firstByteTime(err == nil)
	routed.Call.StreamFailed = err != nil && tracker.Wrote()
	s.finishRoutedCall(r, GatewayCallCompletion{
		Call:            routed.Call,
		Route:           route,
		Usage:           usage,
		Attempts:        attempts,
		StatusCode:      status,
		ErrorCode:       code,
		ErrorMessage:    errorMessageOrEmpty(err),
		RequestPayload:  auditPayload,
		ResponsePayload: auditStreamPayload(status, code, err),
	})
	if err != nil {
		if tracker.Wrote() {
			// A native stream that already forwarded the upstream's terminal
			// error frame must not append a second one.
			var forwarded *anthropicErrorFrameForwarded
			if !errors.As(err, &forwarded) {
				_ = writeAnthropicStreamError(tracker, err)
			}
		} else {
			// Nothing reached the client, so onFirstWrite never ran. Emit routing
			// headers alongside the JSON error so callers can still see the attempts.
			w.Header().Del("cache-control")
			s.writeRouteHeaders(w, routed.Call, lastAttemptRoute(attempts), len(attempts))
			writeAnthropicError(w, r, err)
		}
	}
}

func estimateAnthropicInputTokens(payload map[string]any) int64 {
	var tokens int64
	for _, key := range []string{"system", "messages", "tools", "tool_choice"} {
		tokens += estimateAnthropicValueTokens(payload[key])
	}
	if tokens <= 0 {
		return 1
	}
	return tokens
}

func estimateAnthropicValueTokens(value any) int64 {
	switch typed := value.(type) {
	case nil:
		return 0
	case string:
		return EstimateTextTokens(typed)
	case json.Number:
		return 1
	case bool:
		return 1
	case []any:
		var total int64
		for _, item := range typed {
			total += estimateAnthropicValueTokens(item) + 1
		}
		return total
	case map[string]any:
		if blockType, _ := typed["type"].(string); blockType == "image" {
			return 1600
		}
		var total int64
		for key, item := range typed {
			if key == "cache_control" || key == "signature" || key == "data" {
				continue
			}
			total += EstimateTextTokens(key) + estimateAnthropicValueTokens(item) + 1
		}
		return total
	default:
		return EstimateTextTokens(fmt.Sprint(typed))
	}
}

func writeAnthropicError(w http.ResponseWriter, r *http.Request, err error) {
	httpErr := AsHTTPError(err)
	requestID := errorResponseHeaders(w, err)
	errorPayload := map[string]any{
		"type":    anthropicErrorType(httpErr.Status),
		"message": httpErr.Message,
		"code":    httpErr.Code,
	}
	if httpErr.Details != nil {
		errorPayload["details"] = httpErr.Details
	}
	writeJSON(w, httpErr.Status, map[string]any{
		"type":       "error",
		"error":      errorPayload,
		"request_id": requestID,
	})
}

func anthropicErrorType(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusServiceUnavailable:
		return "overloaded_error"
	default:
		return "api_error"
	}
}

func writeAnthropicStreamError(writer io.Writer, err error) error {
	httpErr := AsHTTPError(err)
	payload, marshalErr := json.Marshal(map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    anthropicErrorType(httpErr.Status),
			"message": httpErr.Message,
			"code":    httpErr.Code,
		},
	})
	if marshalErr != nil {
		return marshalErr
	}
	_, writeErr := fmt.Fprintf(writer, "event: error\ndata: %s\n\n", payload)
	if writeErr == nil {
		// Match the streaming handlers: a terminal error frame must reach the
		// client promptly, not wait for the connection to close.
		if flusher, ok := writer.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	return writeErr
}
