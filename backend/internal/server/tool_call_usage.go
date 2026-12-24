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
// configured per-call prices match on these exact names.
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
		count := int64FromAny(value)
		if count == 0 {
			continue
		}
		counts[kind] = count
	}
	if len(counts) == 0 {
		return nil, true
	}
	return counts, true
}

// toolCallUsage collects per-call server tool evidence from the upstream
// response body. The explicit server_tool_use counter map wins when present;
// otherwise completed tool items in a Responses API output array are counted.
// Mixing both sources would double count the same executions.
func toolCallUsage(body map[string]any) (map[string]int64, bool) {
	usageMap, _ := body["usage"].(map[string]any)
	counts, ok := serverToolUseCounts(usageMap)
	if !ok {
		return nil, false
	}
	if len(counts) > 0 {
		return counts, true
	}
	return responsesToolCallCounts(body["output"]), true
}
