package server

import (
	"math"
	"testing"
	"time"
)

func TestUsageFromMapCountsResponsesOutputToolCalls(t *testing.T) {
	body := map[string]any{
		"usage": map[string]any{"input_tokens": 100, "output_tokens": 20, "total_tokens": 120},
		"output": []any{
			map[string]any{"type": "web_search_call", "status": "completed"},
			map[string]any{"type": "web_search_call", "status": "completed"},
			map[string]any{"type": "code_interpreter_call", "status": "completed"},
			map[string]any{"type": "file_search_call", "status": "failed"},
			map[string]any{"type": "function_call", "status": "completed"},
			map[string]any{"type": "reasoning"},
		},
	}
	usage := usageFromMap(body)
	if usage.ToolCalls["web_search_call"] != 2 {
		t.Fatalf("web_search_call = %d, want 2", usage.ToolCalls["web_search_call"])
	}
	if usage.ToolCalls["code_interpreter_call"] != 1 {
		t.Fatalf("code_interpreter_call = %d, want 1", usage.ToolCalls["code_interpreter_call"])
	}
	if _, ok := usage.ToolCalls["file_search_call"]; ok {
		t.Fatalf("failed file_search_call must not be counted: %v", usage.ToolCalls)
	}
	if _, ok := usage.ToolCalls["function_call"]; ok {
		t.Fatalf("client-side function_call must not be counted: %v", usage.ToolCalls)
	}
	if usage.MeteringInvalid {
		t.Fatal("valid tool call evidence must not invalidate metering")
	}
}

func TestUsageFromMapReadsServerToolUseCounters(t *testing.T) {
	body := map[string]any{
		"usage": map[string]any{
			"input_tokens":  3475,
			"output_tokens": 54,
			"total_tokens":  3529,
			"server_tool_use": map[string]any{
				"tool_search": 1,
				"tool_fetch":  0,
			},
		},
	}
	usage := usageFromMap(body)
	if usage.ToolCalls["tool_search"] != 1 {
		t.Fatalf("tool_search = %d, want 1", usage.ToolCalls["tool_search"])
	}
	if _, ok := usage.ToolCalls["tool_fetch"]; ok {
		t.Fatalf("zero-valued tool_fetch must be dropped: %v", usage.ToolCalls)
	}
	if usage.MeteringInvalid {
		t.Fatal("valid server_tool_use must not invalidate metering")
	}
}

func TestUsageFromMapPrefersServerToolUseOverOutputItems(t *testing.T) {
	body := map[string]any{
		"usage": map[string]any{
			"input_tokens":    10,
			"output_tokens":   5,
			"server_tool_use": map[string]any{"tool_search": 3},
		},
		"output": []any{
			map[string]any{"type": "web_search_call", "status": "completed"},
		},
	}
	usage := usageFromMap(body)
	if usage.ToolCalls["tool_search"] != 3 || len(usage.ToolCalls) != 1 {
		t.Fatalf("explicit server_tool_use must win, got %v", usage.ToolCalls)
	}
}

func TestUsageFromMapRejectsInvalidServerToolUse(t *testing.T) {
	body := map[string]any{
		"usage": map[string]any{
			"input_tokens":    10,
			"output_tokens":   5,
			"server_tool_use": map[string]any{"tool_search": -1},
		},
	}
	usage := usageFromMap(body)
	if !usage.MeteringInvalid {
		t.Fatal("negative server_tool_use counter must invalidate metering")
	}
	if usage.ToolCalls != nil {
		t.Fatalf("invalid evidence must not produce counts, got %v", usage.ToolCalls)
	}
}

func TestUsageFromMapWithoutToolEvidence(t *testing.T) {
	usage := usageFromMap(map[string]any{"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1}})
	if usage.ToolCalls != nil {
		t.Fatalf("unexpected tool calls: %v", usage.ToolCalls)
	}
	if usage.MeteringInvalid {
		t.Fatal("missing tool evidence must not invalidate metering")
	}
}

func toolCallTestModel(metadata map[string]string) Model {
	return Model{
		Modality:            "chat",
		InputPriceUSDPer1M:  2,
		OutputPriceUSDPer1M: 8,
		Metadata:            metadata,
	}
}

func TestPriceUsageStacksToolCallSurcharge(t *testing.T) {
	model := toolCallTestModel(map[string]string{
		"tool_call_billing_enabled": "true",
		"tool_call_prices_usd":      `{"web_search_call":"0.03","tool_search":"0.005"}`,
	})
	usage := priceUsage(model, Usage{
		PromptTokens:     1000,
		CompletionTokens: 100,
		ToolCalls:        map[string]int64{"web_search_call": 2, "tool_search": 1},
	})
	tokenCost := float64(1000)*2/1_000_000 + float64(100)*8/1_000_000
	want := tokenCost + 2*0.03 + 0.005
	if math.Abs(usage.CostUSD-want) > 1e-12 {
		t.Fatalf("cost = %.12f, want %.12f", usage.CostUSD, want)
	}
	if math.Abs(usage.ToolCallCostUSD-0.065) > 1e-12 {
		t.Fatalf("tool call cost = %.12f, want 0.065", usage.ToolCallCostUSD)
	}
}

func TestPriceUsageSkipsToolCallsWhenSwitchOff(t *testing.T) {
	model := toolCallTestModel(map[string]string{
		"tool_call_billing_enabled": "false",
		"tool_call_prices_usd":      `{"web_search_call":"0.03"}`,
	})
	usage := priceUsage(model, Usage{
		PromptTokens:     1000,
		CompletionTokens: 100,
		ToolCalls:        map[string]int64{"web_search_call": 2},
	})
	tokenCost := float64(1000)*2/1_000_000 + float64(100)*8/1_000_000
	if math.Abs(usage.CostUSD-tokenCost) > 1e-12 {
		t.Fatalf("cost = %.12f, want token-only %.12f", usage.CostUSD, tokenCost)
	}
	if usage.ToolCallCostUSD != 0 {
		t.Fatalf("tool call cost = %.12f, want 0", usage.ToolCallCostUSD)
	}
}

func TestPriceUsageSkipsUnpricedToolKinds(t *testing.T) {
	model := toolCallTestModel(map[string]string{
		"tool_call_billing_enabled": "true",
		"tool_call_prices_usd":      `{"web_search_call":"0.03"}`,
	})
	usage := priceUsage(model, Usage{
		PromptTokens:     1000,
		CompletionTokens: 100,
		ToolCalls:        map[string]int64{"web_search_call": 1, "code_interpreter_call": 5},
	})
	if math.Abs(usage.ToolCallCostUSD-0.03) > 1e-12 {
		t.Fatalf("tool call cost = %.12f, want 0.03 (unpriced kinds skipped)", usage.ToolCallCostUSD)
	}
}

func TestPriceUsageIgnoresMalformedToolCallPrices(t *testing.T) {
	model := toolCallTestModel(map[string]string{
		"tool_call_billing_enabled": "true",
		"tool_call_prices_usd":      `{"web_search_call":"abc"}`,
	})
	usage := priceUsage(model, Usage{
		PromptTokens:     1000,
		CompletionTokens: 100,
		ToolCalls:        map[string]int64{"web_search_call": 1},
	})
	if usage.ToolCallCostUSD != 0 {
		t.Fatalf("malformed price must never bill, got %.12f", usage.ToolCallCostUSD)
	}
}

func TestShadowPriceIncludesToolCallLines(t *testing.T) {
	price := legacyMeteringPrice(toolCallTestModel(map[string]string{
		"tool_call_billing_enabled": "true",
		"tool_call_prices_usd":      `{"web_search_call":"0.03"}`,
	}), time.Now().UTC(), false)
	if !price.ToolCallEnabled {
		t.Fatal("legacy snapshot must carry the tool call switch")
	}
	usage := Usage{
		PromptTokens:     1000,
		CompletionTokens: 100,
		ToolCalls:        map[string]int64{"web_search_call": 2},
	}
	charge := shadowPrice(&price, usage, 0)
	if charge.Status != "estimated" || charge.Charge == nil {
		t.Fatalf("shadow charge = %+v", charge)
	}
	var toolLine bool
	for _, line := range charge.Charge.Lines {
		if line.Kind == "web_search_call" {
			toolLine = true
			if line.Units != 2 || line.Rate != "0.03" {
				t.Fatalf("tool line = %+v", line)
			}
		}
	}
	if !toolLine {
		t.Fatalf("shadow charge must include a web_search_call line: %+v", charge.Charge.Lines)
	}
}
