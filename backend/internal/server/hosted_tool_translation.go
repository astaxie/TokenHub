package server

import "strings"

const chatHostedToolCallsField = "_tokenhub_hosted_tool_calls"

func normalizeResponsesWebSearchCall(item map[string]any) map[string]any {
	if item == nil {
		return nil
	}
	normalized := cloneAnyMap(item)
	if mapStringValue(normalized, "type") == "" {
		normalized["type"] = "web_search_call"
	}
	if mapStringValue(normalized, "id") == "" {
		normalized["id"] = NewID("ws")
	}
	if mapStringValue(normalized, "status") == "" {
		normalized["status"] = "completed"
	}
	action, _ := normalized["action"].(map[string]any)
	if action == nil {
		normalized["action"] = map[string]any{"type": "search"}
	} else if mapStringValue(action, "type") == "" {
		cloned := cloneAnyMap(action)
		cloned["type"] = "search"
		normalized["action"] = cloned
	}
	return normalized
}

func responsesWebSearchQuery(item map[string]any) string {
	action, _ := item["action"].(map[string]any)
	if action == nil {
		return ""
	}
	if query := strings.TrimSpace(mapStringValue(action, "query")); query != "" {
		return query
	}
	if queries, ok := anySlice(action["queries"]); ok && len(queries) > 0 {
		if query, ok := queries[0].(string); ok {
			return strings.TrimSpace(query)
		}
	}
	return strings.TrimSpace(mapStringValue(action, "url"))
}

func stringListValue(value any) []string {
	switch typed := value.(type) {
	case string:
		if trimmed := strings.TrimSpace(typed); trimmed != "" {
			return []string{trimmed}
		}
	case []string:
		result := make([]string, 0, len(typed))
		for _, item := range typed {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				result = append(result, trimmed)
			}
		}
		return result
	case []any:
		result := make([]string, 0, len(typed))
		for _, raw := range typed {
			item, _ := raw.(string)
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				result = append(result, trimmed)
			}
		}
		return result
	}
	return nil
}
