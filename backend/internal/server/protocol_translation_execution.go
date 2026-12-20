package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// executeResponsesThroughChat translates a Responses request down to the
// route's Chat transport (OpenAI-compatible, Anthropic Messages, or Gemini)
// and converts the Chat result back into a Responses object.
func (s *Server) executeResponsesThroughChat(
	ctx context.Context,
	route RouteSelection,
	req ResponsesRequest,
) (any, Usage, error) {
	prepared, err := prepareResponsesTranslation(req)
	if err != nil {
		return nil, Usage{}, err
	}
	adapter, err := s.adapterForRoute(route)
	if err != nil {
		return nil, Usage{}, err
	}
	resp, usage, err := adapter.Chat(ctx, route.Provider, route.ProviderModel, prepared.chat)
	if providerResourceModelUnsupportedError(err) {
		s.removeProviderResourceModel(ctx, route)
	}
	if err != nil {
		return nil, usage, err
	}
	body, ok := resp.(map[string]any)
	if !ok {
		return nil, usage, invalidProviderResponseError("upstream returned an invalid Chat Completions payload")
	}
	converted, err := chatResponseToResponsesWithTools(body, req, prepared.tools, usage)
	return converted, usage, err
}

// streamResponsesThroughChat streams a Responses request through the route's
// Chat transport and renders the resulting Chat SSE as Responses SSE.
func (s *Server) streamResponsesThroughChat(
	ctx context.Context,
	route RouteSelection,
	req ResponsesRequest,
	writer io.Writer,
) (map[string]any, Usage, error) {
	prepared, err := prepareResponsesTranslation(req)
	if err != nil {
		return nil, Usage{}, err
	}
	sink := newResponsesSSEStreamSink(writer, req.Model, prepared.tools)
	usage, err := s.streamPreparedResponsesThroughChat(ctx, route, req, prepared.chat, prepared.tools, sink)
	if err != nil {
		return nil, usage, err
	}
	return sink.Response(), usage, nil
}

// streamResponsesThroughChatSink is shared by Responses SSE and the native
// Gemini compatibility sink: both consume the same protocol-neutral Chat SSE.
func (s *Server) streamResponsesThroughChatSink(
	ctx context.Context,
	route RouteSelection,
	req ResponsesRequest,
	sink codexResponsesStreamSink,
) (Usage, error) {
	prepared, err := prepareResponsesTranslation(req)
	if err != nil {
		return Usage{}, err
	}
	return s.streamPreparedResponsesThroughChat(ctx, route, req, prepared.chat, prepared.tools, sink)
}

func (s *Server) streamPreparedResponsesThroughChat(
	ctx context.Context,
	route RouteSelection,
	req ResponsesRequest,
	chatReq ChatCompletionRequest,
	tools *responsesToolRegistry,
	sink codexResponsesStreamSink,
) (Usage, error) {
	chatReq.Stream = true
	if chatReq.StreamOptions == nil {
		chatReq.StreamOptions = map[string]any{}
	}
	chatReq.StreamOptions["include_usage"] = true
	adapter, err := s.adapterForRoute(route)
	if err != nil {
		return Usage{}, err
	}
	bridge := newChatSSEStreamBridgeWithTools(sink, req.Model, tools)
	usage, err := adapter.ChatStream(ctx, route.Provider, route.ProviderModel, chatReq, bridge)
	if err != nil {
		if providerResourceModelUnsupportedError(err) {
			s.removeProviderResourceModel(ctx, route)
		}
		bridge.decoder.Abort()
		return usage, err
	}
	finalUsage, err := bridge.Finish(usage)
	if err != nil {
		return finalUsage, err
	}
	return finalUsage, nil
}

// chatToProviderResponsesRequest translates an OpenAI Chat Completions request
// into a generic Responses request. Unlike the Codex subscription bridge it
// does not force a default reasoning effort or Codex encryption hints; those
// are added only when the caller asked for reasoning.
func chatToProviderResponsesRequest(req ChatCompletionRequest) (ResponsesRequest, error) {
	if err := validateChatToResponsesControls(req); err != nil {
		return ResponsesRequest{}, err
	}
	toolNames, tools, err := chatToolsToProviderResponses(req.Tools)
	if err != nil {
		return ResponsesRequest{}, err
	}
	input := make([]any, 0, len(req.Messages)*2)
	for _, message := range req.Messages {
		items, err := chatMessageToCodex(message, toolNames)
		if err != nil {
			return ResponsesRequest{}, err
		}
		input = append(input, items...)
	}
	body := map[string]any{
		"model":  req.Model,
		"input":  input,
		"stream": req.Stream,
		"store":  false,
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["parallel_tool_calls"] = req.ParallelToolCalls == nil || *req.ParallelToolCalls
		choice, err := chatToolChoiceToCodex(req.ToolChoice, toolNames)
		if err != nil {
			return ResponsesRequest{}, err
		}
		body["tool_choice"] = choice
	}
	if maximum := req.requestedMaxTokens(); maximum > 0 {
		body["max_output_tokens"] = maximum
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		body["top_p"] = *req.TopP
	}
	if effort := normalizedReasoningEffort(req.ReasoningEffort); effort != nil {
		body["reasoning"] = map[string]any{"effort": *effort, "summary": "auto"}
		body["include"] = []any{"reasoning.encrypted_content"}
	}
	if req.Metadata != nil {
		body["metadata"] = req.Metadata
	}
	if req.PromptCacheKey != nil {
		body["prompt_cache_key"] = req.PromptCacheKey
	}
	if req.User != nil {
		body["user"] = req.User
	}
	if text, err := chatResponseFormatToCodex(req.ResponseFormat); err != nil {
		return ResponsesRequest{}, err
	} else if text != nil {
		body["text"] = text
	}
	if raw := req.raw["service_tier"]; len(raw) > 0 {
		var value any
		if err := json.Unmarshal(raw, &value); err == nil && value != nil {
			body["service_tier"] = value
		}
	}
	return responsesRequestFromMap(body)
}

func validateChatToResponsesControls(req ChatCompletionRequest) error {
	if raw, exists := req.raw["n"]; exists {
		trimmed := strings.TrimSpace(string(raw))
		if trimmed != "" && trimmed != "null" {
			var n int
			if err := json.Unmarshal(raw, &n); err != nil || n != 1 {
				return unsupportedChatTranslationError("chat_n_unsupported", "Chat Completions parameter n other than 1 cannot be translated to a Responses upstream")
			}
		}
	}
	if req.Stop != nil && !chatStopEmpty(req.Stop) {
		return unsupportedChatTranslationError("chat_stop_unsupported", "Chat Completions stop sequences cannot be translated to a Responses upstream")
	}
	return nil
}

func chatStopEmpty(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return typed == ""
	case []any:
		return len(typed) == 0
	case []string:
		return len(typed) == 0
	default:
		return false
	}
}

func unsupportedChatTranslationError(code string, detail string) error {
	return &ProviderInvocationError{
		Err:         NewHTTPError(http.StatusBadRequest, code, detail),
		Disposition: ProviderErrorClient,
	}
}

// executeChatThroughResponses translates a Chat Completions request into a
// Responses request, invokes a Responses-capable adapter, and converts the
// result back to the Chat contract.
func (s *Server) executeChatThroughResponses(
	ctx context.Context,
	route RouteSelection,
	req ChatCompletionRequest,
	headers http.Header,
) (any, Usage, error) {
	upstream, err := chatToProviderResponsesRequest(req)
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
		return nil, usage, invalidProviderResponseError("Responses upstream returned an invalid payload")
	}
	converted, err := codexResponsesToChat(body, req, usage)
	return converted, usage, err
}

// streamChatThroughResponses translates a Chat Completions stream through a
// Responses-capable upstream using the existing Responses event decoder.
func (s *Server) streamChatThroughResponses(
	ctx context.Context,
	route RouteSelection,
	req ChatCompletionRequest,
	headers http.Header,
	writer io.Writer,
) (Usage, error) {
	upstream, err := chatToProviderResponsesRequest(req)
	if err != nil {
		return Usage{}, err
	}
	upstream.Stream = true
	reverseNames, err := chatCodexToolNameReverse(req.Tools)
	if err != nil {
		return Usage{}, err
	}
	sink := &codexChatStreamSink{
		encoder:      newOpenAIChatStreamEncoder(writer, req.Model, streamUsageRequested(req)),
		reverseNames: reverseNames,
		toolSlots:    map[string]int{},
	}
	return s.streamCodexCompatibility(ctx, route, upstream, codexChatCompatibilityHeaders(headers, req), sink)
}

// chatToolsToProviderResponses normalizes OpenAI Chat function tools into the
// flat Responses tool shape without discarding the caller's strictness flag.
// Codex subscription keeps using chatToolsToCodex, whose stricter tool shape is
// specific to that backend.
func chatToolsToProviderResponses(value any) (map[string]string, []any, error) {
	if value == nil {
		return nil, nil, nil
	}
	rawTools, ok := anySlice(value)
	if !ok {
		return nil, nil, NewHTTPError(http.StatusBadRequest, "invalid_tools", "tools must be an array")
	}
	names := make([]string, 0, len(rawTools))
	for _, rawTool := range rawTools {
		tool, ok := rawTool.(map[string]any)
		if !ok {
			return nil, nil, NewHTTPError(http.StatusBadRequest, "invalid_tool", "each tool must be an object")
		}
		function, _ := tool["function"].(map[string]any)
		name, _ := function["name"].(string)
		if tool["type"] != "function" || name == "" {
			return nil, nil, NewHTTPError(http.StatusBadRequest, "unsupported_tool", "Responses translation supports function tools")
		}
		names = append(names, name)
	}
	nameMap := codexToolNameMap(names)
	tools := make([]any, 0, len(rawTools))
	for _, rawTool := range rawTools {
		tool := rawTool.(map[string]any)
		function := tool["function"].(map[string]any)
		name := function["name"].(string)
		parameters, _ := function["parameters"].(map[string]any)
		if parameters == nil {
			parameters = map[string]any{"type": "object", "properties": map[string]any{}}
		} else {
			parameters = cloneAnyMap(parameters)
			delete(parameters, "$schema")
		}
		converted := map[string]any{
			"type":       "function",
			"name":       nameMap[name],
			"parameters": parameters,
			"strict":     false,
		}
		if strict, ok := function["strict"].(bool); ok {
			converted["strict"] = strict
		}
		if description, _ := function["description"].(string); description != "" {
			converted["description"] = description
		}
		tools = append(tools, converted)
	}
	return nameMap, tools, nil
}
