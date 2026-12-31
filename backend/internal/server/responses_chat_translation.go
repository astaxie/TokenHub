package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type preparedResponsesTranslation struct {
	chat  ChatCompletionRequest
	tools *responsesToolRegistry
}

// responsesRequestToChatCompletion converts a Responses request into the
// Chat Completions shape used by TokenHub's OpenAI-compatible, Anthropic, and
// Gemini adapters. The conversion preserves the response-relevant message
// ordering, tool calls/results, images, reasoning continuation, prompt-cache
// hints, and generation controls. Stateful Responses features that cannot be
// represented by a stateless Chat request fail explicitly instead of being
// silently ignored.
func responsesRequestToChatCompletion(req ResponsesRequest) (ChatCompletionRequest, error) {
	prepared, err := prepareResponsesTranslation(req)
	if err != nil {
		return ChatCompletionRequest{}, err
	}
	return prepared.chat, nil
}

func prepareResponsesTranslation(req ResponsesRequest) (preparedResponsesTranslation, error) {
	payload, err := responsesRequestPayloadMap(req)
	if err != nil {
		return preparedResponsesTranslation{}, err
	}
	if err := rejectUnsupportedResponsesState(payload); err != nil {
		return preparedResponsesTranslation{}, err
	}

	tools, err := responsesToolRegistryFromPayload(payload)
	if err != nil {
		return preparedResponsesTranslation{}, err
	}
	messages, err := responsesInputToChatMessages(req.Input, req.Instructions, tools)
	if err != nil {
		return preparedResponsesTranslation{}, err
	}
	selection, err := responsesToolChoiceToChat(payload["tool_choice"], tools)
	if err != nil {
		return preparedResponsesTranslation{}, err
	}
	chatTools := tools.filteredChatToolDefinitions(selection.allowedChatTools)
	hostedTools := tools.webSearchToolsForSelection(selection)
	if len(chatTools) == 0 && responsesToolChoiceRequiresClientAction(selection.choice) {
		return preparedResponsesTranslation{}, unsupportedResponsesTranslationError(
			"unsupported_tool_choice",
			"tool_choice requires a client function but only hosted or no tools are available",
		)
	}
	responseFormat, err := responsesTextFormatToChat(nestedAny(payload, "text", "format"))
	if err != nil {
		return preparedResponsesTranslation{}, err
	}

	body := map[string]any{
		"model":    req.Model,
		"messages": messages,
		"stream":   req.Stream,
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	if topP, exists := payload["top_p"]; exists && topP != nil {
		body["top_p"] = topP
	}
	if len(chatTools) > 0 {
		body["tools"] = chatTools
		if selection.choice != nil {
			body["tool_choice"] = selection.choice
		}
		if parallel, ok := payload["parallel_tool_calls"].(bool); ok {
			body["parallel_tool_calls"] = parallel
		}
	}
	if responseFormat != nil {
		body["response_format"] = responseFormat
	}
	if effort := responsesReasoningEffort(req); effort != nil {
		body["reasoning_effort"] = *effort
	}
	for _, key := range []string{"metadata", "prompt_cache_key", "user", "service_tier", "presence_penalty", "frequency_penalty", "min_p", "top_k"} {
		if value, exists := payload[key]; exists && value != nil {
			body[key] = value
		}
	}
	if stop, exists := payload["stop"]; exists && stop != nil {
		body["stop"] = stop
	}
	if req.Stream {
		body["stream_options"] = map[string]any{"include_usage": true}
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return preparedResponsesTranslation{}, NewHTTPError(http.StatusBadRequest, "invalid_request", err.Error())
	}
	var chatReq ChatCompletionRequest
	if err := json.Unmarshal(encoded, &chatReq); err != nil {
		return preparedResponsesTranslation{}, NewHTTPError(http.StatusBadRequest, "invalid_request", err.Error())
	}
	chatReq.promptCaching = true
	chatReq.hostedTools = hostedTools
	return preparedResponsesTranslation{chat: chatReq, tools: tools}, nil
}

func responsesRequestPayloadMap(req ResponsesRequest) (map[string]any, error) {
	encoded, err := json.Marshal(req)
	if err != nil {
		return nil, NewHTTPError(http.StatusBadRequest, "invalid_request", err.Error())
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	payload := map[string]any{}
	if err := decoder.Decode(&payload); err != nil {
		return nil, NewHTTPError(http.StatusBadRequest, "invalid_request", err.Error())
	}
	return payload, nil
}

func rejectUnsupportedResponsesState(payload map[string]any) error {
	if background, _ := payload["background"].(bool); background {
		return unsupportedResponsesTranslationError(
			"responses_background_unsupported",
			"Background Responses cannot be translated to a stateless Chat, Anthropic, or Gemini upstream",
		)
	}
	if stored, _ := payload["store"].(bool); stored {
		return unsupportedResponsesTranslationError(
			"responses_store_unsupported",
			"Stored Responses cannot be translated to a stateless upstream; send store:false",
		)
	}
	for _, key := range []string{"previous_response_id", "conversation"} {
		if value, exists := payload[key]; exists && value != nil && !emptyJSONValue(value) {
			return unsupportedResponsesTranslationError(
				"responses_state_unsupported",
				fmt.Sprintf("%s cannot be translated to a stateless upstream; send the full input history", key),
			)
		}
	}
	return nil
}

func emptyJSONValue(value any) bool {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed) == ""
	case []any:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	default:
		return value == nil
	}
}

func unsupportedResponsesTranslationError(code string, detail string) error {
	return &ProviderInvocationError{
		Err:         NewHTTPError(http.StatusBadRequest, code, detail),
		Disposition: ProviderErrorClient,
	}
}

type responsesPendingAssistant struct {
	text            strings.Builder
	reasoning       strings.Builder
	signature       string
	toolCalls       []any
	hostedToolCalls []map[string]any
	hasContent      bool
}

func (p *responsesPendingAssistant) empty() bool {
	return p == nil || (!p.hasContent && p.text.Len() == 0 && p.reasoning.Len() == 0 && p.signature == "" && len(p.toolCalls) == 0 && len(p.hostedToolCalls) == 0)
}

func (p *responsesPendingAssistant) message() map[string]any {
	message := map[string]any{"role": "assistant"}
	switch {
	case p.text.Len() > 0:
		message["content"] = p.text.String()
	case len(p.toolCalls) > 0 || len(p.hostedToolCalls) > 0:
		message["content"] = nil
	default:
		message["content"] = ""
	}
	if len(p.toolCalls) > 0 {
		message["tool_calls"] = p.toolCalls
	}
	if len(p.hostedToolCalls) > 0 {
		message[chatHostedToolCallsField] = p.hostedToolCalls
	}
	if p.reasoning.Len() > 0 {
		message["reasoning_content"] = p.reasoning.String()
	}
	if p.signature != "" {
		message["reasoning_signature"] = p.signature
	}
	return message
}

func responsesInputToChatMessages(input any, instructions string, tools *responsesToolRegistry) ([]any, error) {
	messages := make([]any, 0, 4)
	if strings.TrimSpace(instructions) != "" {
		messages = append(messages, map[string]any{"role": "system", "content": instructions})
	}
	if input == nil {
		return messages, nil
	}
	if text, ok := input.(string); ok {
		messages = append(messages, map[string]any{"role": "user", "content": text})
		return messages, nil
	}
	items, ok := anySlice(input)
	if !ok {
		return nil, unsupportedResponsesTranslationError(
			"invalid_responses_input",
			"Responses input must be a string or an array of input items",
		)
	}
	geminiToolSignatures := geminiToolSignaturesFromResponsesItems(items)

	var pending *responsesPendingAssistant
	flush := func() {
		if pending.empty() {
			pending = nil
			return
		}
		messages = append(messages, pending.message())
		pending = nil
	}
	ensurePending := func() *responsesPendingAssistant {
		if pending == nil {
			pending = &responsesPendingAssistant{}
		}
		return pending
	}

	for _, rawItem := range items {
		item, ok := rawItem.(map[string]any)
		if !ok {
			return nil, unsupportedResponsesTranslationError("invalid_responses_input", "each Responses input item must be an object")
		}
		itemType, _ := item["type"].(string)
		if itemType == "" && item["role"] != nil {
			itemType = "message"
		}
		switch itemType {
		case "message":
			role, _ := item["role"].(string)
			role = strings.ToLower(strings.TrimSpace(role))
			if role == "developer" {
				role = "system"
			}
			if role == "" {
				return nil, unsupportedResponsesTranslationError("invalid_responses_input", "Responses message input requires a role")
			}
			content, err := responsesContentToChat(item["content"], role)
			if err != nil {
				return nil, err
			}
			if role == "assistant" {
				text, _ := content.(string)
				state := ensurePending()
				if text != "" {
					state.text.WriteString(text)
					state.hasContent = true
				}
				continue
			}
			flush()
			messages = append(messages, map[string]any{"role": role, "content": content})
		case "reasoning":
			if encrypted, _ := item["encrypted_content"].(string); encrypted != "" {
				if _, carrier := decodeGeminiToolSignatureCarrierEither(encrypted); carrier {
					continue
				}
			}
			state := ensurePending()
			text := codexReasoningText(item)
			if text == "" {
				for _, key := range []string{"reasoning_content", "reasoning_text", "text"} {
					if value, _ := item[key].(string); value != "" {
						text = value
						break
					}
				}
			}
			if text != "" {
				if state.reasoning.Len() > 0 {
					state.reasoning.WriteString("\n\n")
				}
				state.reasoning.WriteString(text)
			}
			if signature, _ := item["encrypted_content"].(string); signature != "" {
				state.signature = signature
			}
		case "function_call":
			state := ensurePending()
			callID := firstNonEmptyMapString(item, "call_id", "id")
			name, _ := item["name"].(string)
			if callID == "" || name == "" {
				return nil, unsupportedResponsesTranslationError("invalid_tool_call", "function_call requires call_id and name")
			}
			name = tools.chatName(mapStringValue(item, "namespace"), name)
			arguments := codexFunctionArguments(item)
			call := map[string]any{
				"id":   callID,
				"type": "function",
				"function": map[string]any{
					"name":      name,
					"arguments": arguments,
				},
			}
			if signature := geminiToolSignatures[callID]; signature != "" {
				call["thought_signature"] = encodeProviderSignature(geminiSignatureProvider, signature)
			}
			state.toolCalls = append(state.toolCalls, call)
		case "custom_tool_call":
			state := ensurePending()
			callID := firstNonEmptyMapString(item, "call_id", "id")
			name, _ := item["name"].(string)
			if callID == "" || name == "" {
				return nil, unsupportedResponsesTranslationError("invalid_tool_call", "custom_tool_call requires call_id and name")
			}
			name = tools.chatName(mapStringValue(item, "namespace"), name)
			input, _ := item["input"].(string)
			arguments, _ := json.Marshal(map[string]any{"input": input})
			call := map[string]any{
				"id":   callID,
				"type": "function",
				"function": map[string]any{
					"name":      name,
					"arguments": string(arguments),
				},
			}
			if signature := geminiToolSignatures[callID]; signature != "" {
				call["thought_signature"] = encodeProviderSignature(geminiSignatureProvider, signature)
			}
			state.toolCalls = append(state.toolCalls, call)
		case "function_call_output", "custom_tool_call_output":
			callID := firstNonEmptyMapString(item, "call_id", "tool_call_id")
			if callID == "" {
				return nil, unsupportedResponsesTranslationError("invalid_tool_result", "tool output requires call_id")
			}
			content, err := responsesToolOutputToChat(item["output"])
			if err != nil {
				return nil, err
			}
			flush()
			messages = append(messages, map[string]any{
				"role":         "tool",
				"tool_call_id": callID,
				"content":      content,
			})
		case "additional_tools":
			continue
		case "web_search_call":
			state := ensurePending()
			if normalized := normalizeResponsesWebSearchCall(item); normalized != nil {
				state.hostedToolCalls = append(state.hostedToolCalls, normalized)
			}
		case "file_search_call", "computer_call", "computer_call_output",
			"image_generation_call", "code_interpreter_call", "local_shell_call", "mcp_call", "mcp_list_tools",
			"tool_search_call", "tool_search_output":
			// Hosted Responses tools have no Chat equivalent. Their declarations
			// are omitted from the upstream tool list, and historical calls are
			// skipped so imported transcripts remain representable.
			flush()
		default:
			return nil, unsupportedResponsesTranslationError(
				"responses_item_unsupported",
				fmt.Sprintf("Responses input item type %q cannot be translated to this upstream", itemType),
			)
		}
	}
	flush()
	return messages, nil
}

func firstNonEmptyMapString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, _ := values[key].(string); strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func responsesContentToChat(content any, role string) (any, error) {
	if content == nil {
		return "", nil
	}
	if text, ok := content.(string); ok {
		return text, nil
	}
	rawParts, ok := anySlice(content)
	if !ok {
		return nil, unsupportedResponsesTranslationError("invalid_content", "Responses message content must be a string or an array")
	}
	texts := make([]string, 0, len(rawParts))
	parts := make([]any, 0, len(rawParts))
	hasImage := false
	for _, rawPart := range rawParts {
		part, ok := rawPart.(map[string]any)
		if !ok {
			return nil, unsupportedResponsesTranslationError("invalid_content", "Responses content parts must be objects")
		}
		partType, _ := part["type"].(string)
		switch partType {
		case "text", "input_text", "output_text":
			text, _ := part["text"].(string)
			texts = append(texts, text)
			if text != "" {
				parts = append(parts, map[string]any{"type": "text", "text": text})
			}
		case "refusal":
			text, _ := part["refusal"].(string)
			texts = append(texts, text)
			if text != "" {
				parts = append(parts, map[string]any{"type": "text", "text": text})
			}
		case "input_image":
			if role == "assistant" {
				return nil, unsupportedResponsesTranslationError("unsupported_content_block", "assistant image blocks cannot be translated to a Chat upstream")
			}
			imagePart, err := responsesImagePartToChat(part)
			if err != nil {
				return nil, err
			}
			parts = append(parts, imagePart)
			hasImage = true
		default:
			return nil, unsupportedResponsesTranslationError(
				"unsupported_content_block",
				fmt.Sprintf("Responses content part type %q cannot be translated to this upstream", partType),
			)
		}
	}
	if !hasImage {
		return strings.Join(texts, ""), nil
	}
	return parts, nil
}

func responsesImagePartToChat(part map[string]any) (map[string]any, error) {
	url := ""
	detail := ""
	switch value := part["image_url"].(type) {
	case string:
		url = value
	case map[string]any:
		url, _ = value["url"].(string)
		detail, _ = value["detail"].(string)
	default:
		if value, ok := part["url"].(string); ok {
			url = value
		}
	}
	if strings.TrimSpace(url) == "" {
		return nil, unsupportedResponsesTranslationError("invalid_image", "Responses input_image requires image_url")
	}
	imageURL := map[string]any{"url": url}
	if detail != "" {
		imageURL["detail"] = detail
	}
	return map[string]any{"type": "image_url", "image_url": imageURL}, nil
}

func responsesToolOutputToChat(output any) (any, error) {
	if output == nil {
		return "", nil
	}
	if text, ok := output.(string); ok {
		return text, nil
	}
	if parts, ok := anySlice(output); ok {
		var texts []string
		var media []any
		for _, rawPart := range parts {
			part, ok := rawPart.(map[string]any)
			if !ok {
				return nil, unsupportedResponsesTranslationError("invalid_tool_result", "tool output parts must be objects")
			}
			switch part["type"] {
			case "text", "input_text", "output_text":
				text, _ := part["text"].(string)
				texts = append(texts, text)
				media = append(media, map[string]any{"type": "text", "text": text})
			case "input_image":
				imagePart, err := responsesImagePartToChat(part)
				if err != nil {
					return nil, err
				}
				media = append(media, imagePart)
			default:
				return nil, unsupportedResponsesTranslationError("unsupported_tool_result", fmt.Sprintf("tool output part type %q cannot be translated", part["type"]))
			}
		}
		if len(media) == 0 || allTextChatParts(media) {
			return strings.Join(texts, ""), nil
		}
		return media, nil
	}
	encoded, err := json.Marshal(output)
	if err != nil {
		return nil, unsupportedResponsesTranslationError("invalid_tool_result", "tool output is not JSON-serializable")
	}
	return string(encoded), nil
}

func allTextChatParts(parts []any) bool {
	for _, rawPart := range parts {
		part, _ := rawPart.(map[string]any)
		if part["type"] != "text" {
			return false
		}
	}
	return true
}

type responsesToolSelection struct {
	choice           any
	allowedChatTools []string
	allowWebSearch   bool
}

func responsesToolChoiceRequiresClientAction(choice any) bool {
	switch typed := choice.(type) {
	case nil:
		return false
	case string:
		return typed != "auto" && typed != "none"
	default:
		return true
	}
}

// responsesToolChoiceToChat translates Responses tool_choice into Chat
// Completions. allowedChatTools, when non-nil, lists the only Chat tool names
// that remain permitted; callers filter the upstream declarations so
// allowed_tools restrictions can never silently expand back to all tools.
func responsesToolChoiceToChat(value any, tools *responsesToolRegistry) (responsesToolSelection, error) {
	if value == nil {
		return responsesToolSelection{allowWebSearch: true}, nil
	}
	if text, ok := value.(string); ok {
		switch normalized := strings.ToLower(strings.TrimSpace(text)); normalized {
		case "auto", "required", "any":
			if normalized == "any" {
				normalized = "required"
			}
			return responsesToolSelection{choice: normalized, allowWebSearch: true}, nil
		case "none":
			return responsesToolSelection{choice: "none"}, nil
		default:
			return responsesToolSelection{}, unsupportedResponsesTranslationError("unsupported_tool_choice", fmt.Sprintf("tool_choice %q is not supported", text))
		}
	}
	choice, ok := value.(map[string]any)
	if !ok {
		return responsesToolSelection{}, unsupportedResponsesTranslationError("invalid_tool_choice", "tool_choice must be a string or object")
	}
	choiceType := strings.ToLower(strings.TrimSpace(mapStringValue(choice, "type")))
	switch choiceType {
	case "allowed_tools":
		return responsesAllowedToolsChoiceToChat(choice, tools)
	case "auto", "required", "any":
		if choiceType == "any" {
			choiceType = "required"
		}
		return responsesToolSelection{choice: choiceType, allowWebSearch: true}, nil
	case "none":
		return responsesToolSelection{choice: "none"}, nil
	case "function", "custom":
		nested, _ := choice[choiceType].(map[string]any)
		name := strings.TrimSpace(mapStringValue(choice, "name"))
		if name == "" && nested != nil {
			name = strings.TrimSpace(mapStringValue(nested, "name"))
		}
		namespace := strings.TrimSpace(mapStringValue(choice, "namespace"))
		if namespace == "" && nested != nil {
			namespace = strings.TrimSpace(mapStringValue(nested, "namespace"))
		}
		if name == "" {
			return responsesToolSelection{}, unsupportedResponsesTranslationError("invalid_tool_choice", "tool_choice requires a tool name")
		}
		if _, found := tools.matchingIdentity(namespace, name, choiceType); !found {
			return responsesToolSelection{}, unsupportedResponsesTranslationError("unsupported_tool_choice", fmt.Sprintf("tool_choice names %q which is not a declared client tool", name))
		}
		return responsesToolSelection{
			choice: map[string]any{
				"type":     "function",
				"function": map[string]any{"name": tools.chatName(namespace, name)},
			},
		}, nil
	case "":
		name := strings.TrimSpace(mapStringValue(choice, "name"))
		if name == "" {
			return responsesToolSelection{}, unsupportedResponsesTranslationError("invalid_tool_choice", "tool_choice requires a tool type or name")
		}
		namespace := strings.TrimSpace(mapStringValue(choice, "namespace"))
		if _, found := tools.matchingIdentity(namespace, name, ""); !found {
			return responsesToolSelection{}, unsupportedResponsesTranslationError("unsupported_tool_choice", fmt.Sprintf("tool_choice names %q which is not a declared client tool", name))
		}
		return responsesToolSelection{
			choice: map[string]any{
				"type":     "function",
				"function": map[string]any{"name": tools.chatName(namespace, name)},
			},
		}, nil
	default:
		if isHostedResponsesToolType(choiceType) {
			return responsesToolSelection{}, unsupportedResponsesTranslationError(
				"unsupported_tool_choice",
				fmt.Sprintf("tool_choice %q requires a hosted tool that cannot be represented by a Chat upstream", choiceType),
			)
		}
		return responsesToolSelection{}, unsupportedResponsesTranslationError("unsupported_tool_choice", fmt.Sprintf("tool_choice type %q is not supported", choiceType))
	}
}

func responsesAllowedToolsChoiceToChat(choice map[string]any, tools *responsesToolRegistry) (responsesToolSelection, error) {
	nestedChoice, _ := choice["allowed_tools"].(map[string]any)
	read := func(key string) (any, bool) {
		if value, ok := choice[key]; ok && value != nil {
			return value, true
		}
		if nestedChoice != nil {
			if value, ok := nestedChoice[key]; ok && value != nil {
				return value, true
			}
		}
		return nil, false
	}
	mode := "auto"
	if rawMode, ok := read("mode"); ok {
		text, ok := rawMode.(string)
		if !ok {
			return responsesToolSelection{}, unsupportedResponsesTranslationError("invalid_tool_choice", "allowed_tools mode must be a string")
		}
		switch normalized := strings.ToLower(strings.TrimSpace(text)); normalized {
		case "":
		case "auto", "none":
			mode = normalized
		case "required", "any":
			mode = "required"
		default:
			return responsesToolSelection{}, unsupportedResponsesTranslationError("unsupported_tool_choice", fmt.Sprintf("allowed_tools mode %q is not supported", text))
		}
	}
	rawTools, exists := read("tools")
	if !exists {
		return responsesToolSelection{}, unsupportedResponsesTranslationError("invalid_tool_choice", "allowed_tools requires a tools array")
	}
	entries, ok := anySlice(rawTools)
	if !ok {
		return responsesToolSelection{}, unsupportedResponsesTranslationError("invalid_tool_choice", "allowed_tools tools must be an array")
	}
	if mode == "none" {
		// Keeping the declarations while disabling tool use preserves the tool
		// prompt and cache prefix, matching ordinary tool_choice=none.
		return responsesToolSelection{choice: "none"}, nil
	}

	allowedChatNames := make([]string, 0, len(entries))
	seen := map[string]struct{}{}
	hostedSeen := false
	allowWebSearch := false
	add := func(chatName string) {
		chatName = strings.TrimSpace(chatName)
		if chatName == "" {
			return
		}
		if _, exists := seen[chatName]; exists {
			return
		}
		seen[chatName] = struct{}{}
		allowedChatNames = append(allowedChatNames, chatName)
	}
	for _, rawEntry := range entries {
		entry, ok := rawEntry.(map[string]any)
		if !ok {
			return responsesToolSelection{}, unsupportedResponsesTranslationError("invalid_tool_choice", "allowed_tools entries must be objects")
		}
		entryType := strings.ToLower(strings.TrimSpace(mapStringValue(entry, "type")))
		if entryType == "namespace" || (entryType == "" && mapStringValue(entry, "namespace") != "" && mapStringValue(entry, "name") == "") {
			namespace := strings.TrimSpace(mapStringValue(entry, "name"))
			if namespace == "" {
				namespace = strings.TrimSpace(mapStringValue(entry, "namespace"))
			}
			if namespace == "" {
				return responsesToolSelection{}, unsupportedResponsesTranslationError("invalid_tool_choice", "allowed_tools namespace entry requires a namespace")
			}
			identities := tools.identitiesInNamespace(namespace)
			if len(identities) == 0 {
				return responsesToolSelection{}, unsupportedResponsesTranslationError("unsupported_tool_choice", fmt.Sprintf("allowed_tools namespace %q is not declared", namespace))
			}
			for _, identity := range identities {
				add(identity.ChatName)
			}
			continue
		}
		if isHostedResponsesToolType(entryType) {
			hostedSeen = true
			if isWebSearchResponsesToolType(entryType) && tools.hasWebSearch() {
				allowWebSearch = true
			}
			continue
		}
		effectiveType := entryType
		if effectiveType == "tool" {
			effectiveType = ""
		}
		var nestedEntry map[string]any
		switch effectiveType {
		case "function":
			nestedEntry, _ = entry["function"].(map[string]any)
		case "custom":
			nestedEntry, _ = entry["custom"].(map[string]any)
		case "":
			if candidate, ok := entry["custom"].(map[string]any); ok {
				effectiveType = "custom"
				nestedEntry = candidate
			} else if candidate, ok := entry["function"].(map[string]any); ok {
				effectiveType = "function"
				nestedEntry = candidate
			}
		}
		name := strings.TrimSpace(mapStringValue(entry, "name"))
		if name == "" && nestedEntry != nil {
			name = strings.TrimSpace(mapStringValue(nestedEntry, "name"))
		}
		namespace := strings.TrimSpace(mapStringValue(entry, "namespace"))
		if namespace == "" && nestedEntry != nil {
			namespace = strings.TrimSpace(mapStringValue(nestedEntry, "namespace"))
		}
		if name == "" {
			return responsesToolSelection{}, unsupportedResponsesTranslationError("invalid_tool_choice", "allowed_tools entry requires a tool name")
		}
		identity, found := tools.matchingIdentity(namespace, name, effectiveType)
		if !found {
			return responsesToolSelection{}, unsupportedResponsesTranslationError("unsupported_tool_choice", fmt.Sprintf("allowed_tools names %q which is not a declared client tool", name))
		}
		add(identity.ChatName)
	}
	if len(allowedChatNames) == 0 {
		if allowWebSearch {
			if mode == "required" {
				return responsesToolSelection{}, unsupportedResponsesTranslationError("unsupported_tool_choice", "required allowed_tools cannot force a hosted web_search tool")
			}
			return responsesToolSelection{choice: "auto", allowedChatTools: []string{}, allowWebSearch: true}, nil
		}
		if hostedSeen {
			return responsesToolSelection{}, unsupportedResponsesTranslationError("unsupported_tool_choice", "allowed_tools only permits hosted tools that cannot be executed by this upstream")
		}
		if mode == "required" {
			return responsesToolSelection{}, unsupportedResponsesTranslationError("unsupported_tool_choice", "required allowed_tools must permit at least one client tool")
		}
		return responsesToolSelection{choice: "none"}, nil
	}
	if mode == "required" {
		if allowWebSearch {
			return responsesToolSelection{}, unsupportedResponsesTranslationError("unsupported_tool_choice", "required allowed_tools mixing hosted and client tools cannot be enforced portably")
		}
		if len(allowedChatNames) == 1 {
			return responsesToolSelection{
				choice: map[string]any{
					"type":     "function",
					"function": map[string]any{"name": allowedChatNames[0]},
				},
				allowedChatTools: allowedChatNames,
			}, nil
		}
		return responsesToolSelection{choice: "required", allowedChatTools: allowedChatNames}, nil
	}
	return responsesToolSelection{choice: "auto", allowedChatTools: allowedChatNames, allowWebSearch: allowWebSearch}, nil
}

func responsesTextFormatToChat(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	format, ok := value.(map[string]any)
	if !ok {
		return nil, unsupportedResponsesTranslationError("invalid_response_format", "text.format must be an object")
	}
	switch formatType, _ := format["type"].(string); formatType {
	case "", "text":
		return nil, nil
	case "json_object":
		return map[string]any{"type": "json_object"}, nil
	case "json_schema":
		nested := map[string]any{}
		for _, key := range []string{"name", "description", "strict", "schema"} {
			if raw, exists := format[key]; exists && raw != nil {
				nested[key] = raw
			}
		}
		if _, exists := nested["schema"]; !exists {
			return nil, unsupportedResponsesTranslationError("invalid_response_format", "text.format json_schema requires schema")
		}
		return map[string]any{"type": "json_schema", "json_schema": nested}, nil
	default:
		return nil, unsupportedResponsesTranslationError("unsupported_response_format", fmt.Sprintf("text.format type %q is not supported", formatType))
	}
}

func chatResponseToResponses(body map[string]any, req ResponsesRequest, usage Usage) (map[string]any, error) {
	tools, err := responsesToolRegistryFor(req)
	if err != nil {
		return nil, err
	}
	return chatResponseToResponsesWithTools(body, req, tools, usage)
}

func chatResponseToResponsesWithTools(body map[string]any, req ResponsesRequest, tools *responsesToolRegistry, usage Usage) (map[string]any, error) {
	if len(body) == 0 {
		return nil, invalidProviderResponseError("upstream returned an empty Chat Completions response")
	}
	if usage.TotalTokens == 0 {
		usage = usageFromMap(body)
	}
	choices, _ := anySlice(body["choices"])
	if len(choices) == 0 {
		return nil, invalidProviderResponseError("upstream Chat response has no choices")
	}
	choice, ok := choices[0].(map[string]any)
	if !ok || choice == nil {
		return nil, invalidProviderResponseError("upstream Chat response choice is invalid")
	}
	message, ok := choice["message"].(map[string]any)
	if !ok || message == nil {
		return nil, invalidProviderResponseError("upstream Chat response is missing message")
	}
	finishReason, _ := choice["finish_reason"].(string)

	text := chatMessageText(message)
	refusal := chatMessageRefusal(message)
	reasoningText := mapStringValue(message, "reasoning_content")
	if reasoningText == "" {
		reasoningText = mapStringValue(message, "reasoning")
	}
	signature := mapStringValue(message, "reasoning_signature")
	if signature == "" {
		signature = chatReasoningDetailSignature(message)
	}
	toolCalls, _ := anySlice(message["tool_calls"])
	hostedRaw, _ := anySlice(message["hosted_tool_calls"])
	hostedItems := make([]map[string]any, 0, len(hostedRaw))
	for _, rawHosted := range hostedRaw {
		hosted, _ := rawHosted.(map[string]any)
		normalized := normalizeResponsesWebSearchCall(hosted)
		if normalized != nil && mapStringValue(normalized, "type") == "web_search_call" {
			hostedItems = append(hostedItems, normalized)
		}
	}
	status := responsesStatusForFinishReason(finishReason)

	items := make([]any, 0, len(toolCalls)+len(hostedItems)+2)
	itemStatus := "completed"
	if status == "incomplete" {
		itemStatus = "incomplete"
	}
	for _, hosted := range hostedItems {
		items = append(items, hosted)
	}
	if reasoningText != "" || signature != "" {
		items = append(items, responsesReasoningItem(reasoningText, signature, itemStatus))
	}
	if text != "" || refusal != "" || (len(toolCalls) == 0 && len(hostedItems) == 0) {
		items = append(items, responsesMessageItem(text, refusal, itemStatus))
	}
	if carrier := geminiToolSignatureReasoningItem(geminiToolSignaturesFromChatToolCalls(toolCalls)); carrier != nil {
		items = append(items, carrier)
	}
	for _, rawCall := range toolCalls {
		call, ok := rawCall.(map[string]any)
		if !ok {
			return nil, invalidProviderResponseError("Chat upstream returned an invalid tool call")
		}
		item, err := responsesToolItemFromChatCall(call, tools, itemStatus)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}

	response := map[string]any{
		"id":          NewID("resp"),
		"object":      "response",
		"created_at":  time.Now().Unix(),
		"status":      status,
		"model":       req.Model,
		"output":      items,
		"output_text": text,
		"usage":       openAIResponsesUsageObject(usage),
	}
	if status == "incomplete" {
		response["incomplete_details"] = map[string]any{"reason": responsesIncompleteReason(finishReason)}
	}
	return response, nil
}

func chatMessageText(message map[string]any) string {
	if message == nil {
		return ""
	}
	switch content := message["content"].(type) {
	case string:
		return content
	default:
		parts, _ := anySlice(content)
		var text strings.Builder
		for _, rawPart := range parts {
			part, _ := rawPart.(map[string]any)
			if part == nil {
				continue
			}
			if value, _ := part["text"].(string); value != "" {
				text.WriteString(value)
			}
		}
		return text.String()
	}
}

func mapStringValue(values map[string]any, key string) string {
	if values == nil {
		return ""
	}
	value, _ := values[key].(string)
	return value
}

func chatReasoningDetailSignature(message map[string]any) string {
	details, _ := anySlice(message["reasoning_details"])
	for _, rawDetail := range details {
		detail, _ := rawDetail.(map[string]any)
		if detail == nil || detail["type"] != "reasoning.encrypted" {
			continue
		}
		if data, _ := detail["data"].(string); data != "" {
			return data
		}
	}
	return ""
}

func responsesReasoningItem(text string, signature string, status string) map[string]any {
	item := map[string]any{
		"id":      NewID("rs"),
		"type":    "reasoning",
		"status":  status,
		"summary": []any{},
	}
	if text != "" {
		item["summary"] = []any{map[string]any{"type": "summary_text", "text": text}}
	}
	if signature != "" {
		item["encrypted_content"] = signature
	}
	return item
}

func chatMessageRefusal(message map[string]any) string {
	if message == nil {
		return ""
	}
	if refusal := mapStringValue(message, "refusal"); refusal != "" {
		return refusal
	}
	parts, _ := anySlice(message["content"])
	var refusal strings.Builder
	for _, rawPart := range parts {
		part, _ := rawPart.(map[string]any)
		if part == nil || mapStringValue(part, "type") != "refusal" {
			continue
		}
		refusal.WriteString(mapStringValue(part, "refusal"))
	}
	return refusal.String()
}

func responsesMessageItem(text string, refusal string, status string) map[string]any {
	content := make([]any, 0, 2)
	if text != "" || refusal == "" {
		content = append(content, map[string]any{
			"type":        "output_text",
			"text":        text,
			"annotations": []any{},
			"logprobs":    []any{},
		})
	}
	if refusal != "" {
		content = append(content, map[string]any{
			"type":    "refusal",
			"refusal": refusal,
		})
	}
	return map[string]any{
		"id":      NewID("msg"),
		"type":    "message",
		"status":  status,
		"role":    "assistant",
		"content": content,
	}
}

func responsesToolItemFromChatCall(call map[string]any, tools *responsesToolRegistry, status string) (map[string]any, error) {
	callID, _ := call["id"].(string)
	function, _ := call["function"].(map[string]any)
	chatName, _ := function["name"].(string)
	if callID == "" || chatName == "" {
		return nil, invalidProviderResponseError("Chat upstream returned a tool call without id or function name")
	}
	identity, ok := tools.identityForChatName(chatName)
	if !ok {
		identity = responsesToolIdentity{Name: chatName}
	}
	arguments := codexFunctionArguments(function)
	if identity.Custom {
		item := map[string]any{
			"id":      NewID("ctc"),
			"type":    "custom_tool_call",
			"status":  status,
			"call_id": callID,
			"name":    identity.Name,
			"input":   unwrapResponsesCustomToolInput(arguments),
		}
		if identity.Namespace != "" {
			item["namespace"] = identity.Namespace
		}
		return item, nil
	}
	item := map[string]any{
		"id":        NewID("fc"),
		"type":      "function_call",
		"status":    status,
		"call_id":   callID,
		"name":      identity.Name,
		"arguments": arguments,
	}
	if identity.Namespace != "" {
		item["namespace"] = identity.Namespace
	}
	return item, nil
}

func unwrapResponsesCustomToolInput(arguments string) string {
	trimmed := strings.TrimSpace(arguments)
	if trimmed == "" {
		return ""
	}
	var decoded map[string]any
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return arguments
	}
	value, exists := decoded["input"]
	if !exists {
		return arguments
	}
	if text, ok := value.(string); ok {
		return text
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return arguments
	}
	return string(encoded)
}

func responsesStatusForFinishReason(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens", "max_output_tokens", "content_filter":
		return "incomplete"
	default:
		return "completed"
	}
}

func responsesIncompleteReason(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens", "max_output_tokens":
		return "max_output_tokens"
	case "content_filter":
		return "content_filter"
	default:
		return "other"
	}
}
