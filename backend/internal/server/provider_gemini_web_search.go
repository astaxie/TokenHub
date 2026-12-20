package server

import (
	"encoding/json"
	"strings"
)

// geminiGoogleSearchTools converts the Responses web_search declaration into
// Gemini's native grounding tool. external_web_access:false is intentionally
// not upgraded to an external search.
func geminiGoogleSearchTools(hosted []map[string]any) []map[string]any {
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
		settings := map[string]any{}
		filters, _ := tool["filters"].(map[string]any)
		allowed := stringListValue(tool["allowed_domains"])
		if len(allowed) == 0 && filters != nil {
			allowed = stringListValue(filters["allowed_domains"])
		}
		if len(allowed) > 0 {
			settings["includedDomains"] = allowed
		} else {
			blocked := stringListValue(tool["blocked_domains"])
			if len(blocked) == 0 && filters != nil {
				blocked = stringListValue(filters["blocked_domains"])
			}
			if len(blocked) > 0 {
				settings["excludedDomains"] = blocked
			}
		}
		return []map[string]any{{"googleSearch": settings}}
	}
	return nil
}

func geminiHostedWebSearchCalls(grounding map[string]any) []map[string]any {
	if len(grounding) == 0 {
		return nil
	}
	queries := stringListValue(grounding["webSearchQueries"])
	chunks, _ := anySlice(grounding["groundingChunks"])
	sources := make([]any, 0)
	seenURLs := map[string]struct{}{}
	for _, rawChunk := range chunks {
		chunk, _ := rawChunk.(map[string]any)
		web, _ := chunk["web"].(map[string]any)
		uri := strings.TrimSpace(mapStringValue(web, "uri"))
		if uri == "" {
			continue
		}
		if _, exists := seenURLs[uri]; exists {
			continue
		}
		seenURLs[uri] = struct{}{}
		source := map[string]any{"type": "url", "url": uri}
		if title := strings.TrimSpace(mapStringValue(web, "title")); title != "" {
			source["title"] = title
		}
		sources = append(sources, source)
	}
	if len(queries) == 0 && len(sources) == 0 {
		return nil
	}
	action := map[string]any{"type": "search"}
	if len(queries) > 0 {
		action["query"] = queries[0]
		if len(queries) > 1 {
			action["queries"] = queries
		}
	}
	if len(sources) > 0 {
		action["sources"] = sources
	}
	item := normalizeResponsesWebSearchCall(map[string]any{
		"id":     NewID("ws"),
		"type":   "web_search_call",
		"status": "completed",
		"action": action,
	})
	if item == nil {
		return nil
	}
	return []map[string]any{item}
}

func mergeGeminiGroundingMetadata(existing map[string]any, incoming map[string]any) map[string]any {
	if len(incoming) == 0 {
		return existing
	}
	if existing == nil {
		existing = map[string]any{}
	}
	queries := append(stringListValue(existing["webSearchQueries"]), stringListValue(incoming["webSearchQueries"])...)
	queries = uniqueStringList(queries)
	if len(queries) > 0 {
		existing["webSearchQueries"] = queries
	}
	existingChunks, _ := anySlice(existing["groundingChunks"])
	incomingChunks, _ := anySlice(incoming["groundingChunks"])
	if len(incomingChunks) > 0 {
		merged := make([]any, 0, len(existingChunks)+len(incomingChunks))
		seen := map[string]struct{}{}
		for _, chunk := range append(existingChunks, incomingChunks...) {
			encoded, err := json.Marshal(chunk)
			if err != nil {
				continue
			}
			key := string(encoded)
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			merged = append(merged, chunk)
		}
		existing["groundingChunks"] = merged
	}
	return existing
}

func uniqueStringList(values []string) []string {
	result := make([]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
