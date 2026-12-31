package server

import (
	"encoding/json"
	"strings"
)

const anthropicWebSearchToolType = "web_search_20250305"

// anthropicWebSearchTools converts the Responses web_search declaration into
// Anthropic's server-side web search tool. external_web_access:false is
// deliberately not upgraded to an external search: the caller asked for no
// external network access, so the capability stays unavailable.
func anthropicWebSearchTools(hosted []map[string]any) []map[string]any {
	result := make([]map[string]any, 0, len(hosted))
	seen := map[string]struct{}{}
	for _, tool := range hosted {
		if !isWebSearchResponsesToolType(mapStringValue(tool, "type")) {
			continue
		}
		if rawExternal, exists := tool["external_web_access"]; exists {
			enabled, ok := rawExternal.(bool)
			if !ok || !enabled {
				continue
			}
		}
		name := strings.TrimSpace(mapStringValue(tool, "name"))
		if name == "" {
			name = "web_search"
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		entry := map[string]any{
			"type": anthropicWebSearchToolType,
			"name": name,
		}
		if maxUses := int64FromAny(tool["max_uses"]); maxUses > 0 {
			entry["max_uses"] = maxUses
		}
		filters, _ := tool["filters"].(map[string]any)
		allowed := stringListValue(tool["allowed_domains"])
		if len(allowed) == 0 && filters != nil {
			allowed = stringListValue(filters["allowed_domains"])
		}
		if len(allowed) > 0 {
			entry["allowed_domains"] = allowed
		} else {
			blocked := stringListValue(tool["blocked_domains"])
			if len(blocked) == 0 && filters != nil {
				blocked = stringListValue(filters["blocked_domains"])
			}
			if len(blocked) > 0 {
				entry["blocked_domains"] = blocked
			}
		}
		if location, ok := tool["user_location"].(map[string]any); ok && len(location) > 0 {
			entry["user_location"] = cloneAnyMap(location)
		}
		result = append(result, entry)
	}
	return result
}

// anthropicWebSearchHistoryBlocks replays Responses web_search_call items in
// the server_tool_use + web_search_tool_result shape Anthropic expects. Search
// results are passed through verbatim because Anthropic validates the opaque
// encrypted_content embedded in them on replay.
func anthropicWebSearchHistoryBlocks(calls []map[string]any) []map[string]any {
	blocks := make([]map[string]any, 0, len(calls)*2)
	for _, rawCall := range calls {
		call := normalizeResponsesWebSearchCall(rawCall)
		if call == nil {
			continue
		}
		id := anthropicServerToolUseID(mapStringValue(call, "id"))
		query := responsesWebSearchQuery(call)
		blocks = append(blocks, map[string]any{
			"type":  "server_tool_use",
			"id":    id,
			"name":  "web_search",
			"input": map[string]any{"query": query},
		})
		if mapStringValue(call, "status") == "in_progress" && call["results"] == nil {
			continue
		}
		blocks = append(blocks, map[string]any{
			"type":        "web_search_tool_result",
			"tool_use_id": id,
			"content":     anthropicWebSearchResults(call["results"]),
		})
	}
	return blocks
}

// anthropicHostedWebSearchCalls folds Anthropic's server-side search blocks
// into Responses web_search_call items. Keeping the result blocks on the item
// lets a later turn replay them without fabricating Anthropic's encrypted data.
func anthropicHostedWebSearchCalls(content []any) []map[string]any {
	calls := make([]map[string]any, 0)
	byID := map[string]map[string]any{}
	for _, rawBlock := range content {
		block, ok := rawBlock.(map[string]any)
		if !ok {
			continue
		}
		switch mapStringValue(block, "type") {
		case "server_tool_use":
			if mapStringValue(block, "name") != "web_search" {
				continue
			}
			toolUseID := strings.TrimSpace(mapStringValue(block, "id"))
			if toolUseID == "" {
				toolUseID = NewID("srvtoolu")
			}
			query := ""
			if input, ok := block["input"].(map[string]any); ok {
				query = strings.TrimSpace(mapStringValue(input, "query"))
			}
			item := normalizeResponsesWebSearchCall(map[string]any{
				"id":     "ws_" + toolUseID,
				"type":   "web_search_call",
				"status": "in_progress",
				"action": map[string]any{"type": "search", "query": query},
			})
			if item == nil {
				continue
			}
			calls = append(calls, item)
			byID[toolUseID] = item
		case "web_search_tool_result":
			toolUseID := strings.TrimSpace(mapStringValue(block, "tool_use_id"))
			if toolUseID == "" {
				toolUseID = NewID("srvtoolu")
			}
			item := byID[toolUseID]
			if item == nil {
				item = normalizeResponsesWebSearchCall(map[string]any{
					"id":     "ws_" + toolUseID,
					"type":   "web_search_call",
					"status": "completed",
					"action": map[string]any{"type": "search", "query": ""},
				})
				if item == nil {
					continue
				}
				calls = append(calls, item)
				byID[toolUseID] = item
			}
			item["status"] = "completed"
			if resultContent, exists := block["content"]; exists {
				item["results"] = resultContent
			}
		}
	}
	return calls
}

func anthropicServerToolUseID(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "ws_")
	value = strings.TrimPrefix(value, "srvtoolu_")
	var sanitized strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			sanitized.WriteRune(r)
		default:
			sanitized.WriteByte('_')
		}
	}
	body := sanitized.String()
	if body == "" {
		body = strings.TrimPrefix(NewID("ws"), "ws_")
	}
	return "srvtoolu_" + body
}

func anthropicWebSearchResults(value any) any {
	if object, ok := value.(map[string]any); ok {
		return cloneAnyMap(object)
	}
	items, ok := anySlice(value)
	if !ok {
		return []any{}
	}
	result := make([]any, 0, len(items))
	for _, rawItem := range items {
		item, _ := rawItem.(map[string]any)
		if item == nil {
			continue
		}
		switch mapStringValue(item, "type") {
		case "web_search_result", "web_search_tool_result_error":
			result = append(result, cloneAnyMap(item))
		}
	}
	return result
}

func anthropicWebSearchQueryFromInput(raw string, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		var input map[string]any
		if err := json.Unmarshal([]byte(raw), &input); err == nil {
			if query := strings.TrimSpace(mapStringValue(input, "query")); query != "" {
				return query
			}
		}
	}
	return strings.TrimSpace(fallback)
}
