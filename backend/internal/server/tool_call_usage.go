package server

import (
	"encoding/json"
	"math"
)

// serverToolCallItemTypes are the Responses API output item types that
// represent upstream server-side tool executions. Client-side tool items
// (function_call, custom_tool_call, tool_call) and reasoning items never bill
// per call and are excluded.
var serverToolCallItemTypes = map[string]bool{
	"web_search_call":       true,
	"file_search_call":      true,
	"code_interpreter_call": true,
	"image_generation_call": true,
	"computer_call":         true,
	"mcp_call":              true,
	"local_shell_call":      true,
}

// toolCallCount validates one upstream-reported per-call counter. Negative,
// fractional, or overflowing values mark the whole usage payload invalid
// rather than being silently clamped.
func toolCallCount(value any) bool {
	encoded, err := json.Marshal(value)
	var count float64
	if err != nil || json.Unmarshal(encoded, &count) != nil {
		return false
	}
	return count >= 0 && math.Trunc(count) == count && count < float64(math.MaxInt64)
}

// responsesToolCallCounts counts completed server-side tool items in a
// Responses API output array. Items without a status belong to a terminal
// response and count as completed; in_progress and failed items never bill.
func responsesToolCallCounts(output any) map[string]int64 {
	items, ok := output.([]any)
	if !ok {
		return nil
	}
	counts := map[string]int64{}
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		kind, _ := entry["type"].(string)
		if !serverToolCallItemTypes[kind] {
			continue
		}
		status, _ := entry["status"].(string)
		if status != "" && status != "completed" {
			continue
		}
		counts[kind]++
	}
	if len(counts) == 0 {
		return nil
	}
	return counts
}

// serverToolUseCounts reads the non-standard usage.server_tool_use counter map
// (for example {"tool_search": 1}). Keys are preserved verbatim because
// configured per-call prices match on these exact names. A non-nil result means
// the counter map was explicitly present even if every value was zero; nil means
// the map was absent. The boolean reports validity: negative, fractional or
// overflowing values invalidate the whole usage payload.
func serverToolUseCounts(usageMap map[string]any) (map[string]int64, bool) {
	raw, ok := usageMap["server_tool_use"].(map[string]any)
	if !ok {
		return nil, true
	}
	counts := map[string]int64{}
	for kind, value := range raw {
		if !toolCallCount(value) {
			return nil, false
		}
		if count := int64FromAny(value); count > 0 {
			counts[kind] = count
		}
	}
	return counts, true
}

// toolCallUsage collects per-call server tool evidence from the upstream
// response body. An explicit server_tool_use counter map wins when present,
// including an all-zero map that explicitly states no tools were billed;
// otherwise completed tool items in a Responses API output array are counted.
// Mixing both sources would double count the same executions.
func toolCallUsage(body map[string]any) (map[string]int64, bool) {
	usageMap, _ := body["usage"].(map[string]any)
	counts, ok := serverToolUseCounts(usageMap)
	if !ok {
		return nil, false
	}
	if counts != nil {
		return counts, true
	}
	return responsesToolCallCounts(body["output"]), true
}
