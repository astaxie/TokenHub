package server

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"tokenhub/backend/internal/metering"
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

func TestPriceUsageIsIdempotentAcrossCompletionAndPersistence(t *testing.T) {
	model := toolCallTestModel(map[string]string{
		"tool_call_billing_enabled": "true",
		"tool_call_prices_usd":      `{"web_search_call":"0.03"}`,
	})
	raw := Usage{
		PromptTokens:     1000,
		CompletionTokens: 100,
		ToolCalls:        map[string]int64{"web_search_call": 1},
	}
	// This mirrors finishCall at gateway_completion.go:109 followed by
	// GormStore.FinishCall at store_routing_calls.go:555.
	gatewayUsage := priceUsageAt(model, raw, time.Now().UTC())
	storedUsage := priceUsageAt(model, gatewayUsage, time.Now().UTC())
	want := 1000*2/1_000_000.0 + 100*8/1_000_000.0 + 0.03
	if gatewayUsage.CostUSD != storedUsage.CostUSD || math.Abs(storedUsage.CostUSD-want) > 1e-12 {
		t.Fatalf("gateway cost = %.12f, stored cost = %.12f, want %.12f", gatewayUsage.CostUSD, storedUsage.CostUSD, want)
	}
	if storedUsage.ToolCallCostUSD != 0.03 {
		t.Fatalf("stored tool call cost = %.12f, want 0.03", storedUsage.ToolCallCostUSD)
	}
}

func TestUsageFromMapPreservesExplicitZeroServerToolUse(t *testing.T) {
	body := map[string]any{
		"usage": map[string]any{
			"input_tokens":    10,
			"output_tokens":   5,
			"server_tool_use": map[string]any{"web_search_call": 0},
		},
		"output": []any{
			map[string]any{"type": "web_search_call", "status": "completed"},
		},
	}
	usage := usageFromMap(body)
	if len(usage.ToolCalls) != 0 {
		t.Fatalf("explicit zero counter must not bill output items, got %v", usage.ToolCalls)
	}
	if usage.MeteringInvalid {
		t.Fatal("explicit zero counter must not invalidate metering")
	}
}

func TestAnthropicUsageCapturesServerToolUse(t *testing.T) {
	raw := map[string]any{
		"input_tokens":  1000,
		"output_tokens": 100,
		"server_tool_use": map[string]any{
			"web_search_requests": 1,
			"tool_fetch":          0,
		},
	}
	usage := anthropicUsage(map[string]any{"usage": raw})
	if usage.ToolCalls["web_search_requests"] != 1 || len(usage.ToolCalls) != 1 {
		t.Fatalf("anthropic usage tool calls = %v", usage.ToolCalls)
	}
	if usage.MeteringInvalid {
		t.Fatal("valid anthropic server_tool_use must not invalidate metering")
	}
}

func TestMergeAnthropicStreamUsageCumulativeToolCallsBillOnce(t *testing.T) {
	current := Usage{}
	snap := map[string]any{
		"input_tokens":    1000,
		"output_tokens":   100,
		"server_tool_use": map[string]any{"web_search_requests": 1},
	}
	current = mergeAnthropicStreamUsage(current, snap)
	// A repeated cumulative snapshot must replace, not accumulate.
	current = mergeAnthropicStreamUsage(current, snap)
	// A later frame that omits server_tool_use must not erase prior evidence.
	current = mergeAnthropicStreamUsage(current, map[string]any{"output_tokens": 120})
	if current.ToolCalls["web_search_requests"] != 1 || len(current.ToolCalls) != 1 {
		t.Fatalf("cumulative streaming snapshot billed more than once: %v", current.ToolCalls)
	}
	if current.CompletionTokens != 120 || current.TotalTokens != 1120 {
		t.Fatalf("token merge broken: %+v", current)
	}
}

func TestApplyNativePriceMetadataPreservesPublishedToolRates(t *testing.T) {
	model := toolCallTestModel(map[string]string{
		"tool_call_billing_enabled": "true",
		"tool_call_prices_usd":      `{"web_search_call":"0.03"}`,
	})
	card := meteringRateCard{
		Kind:            "tenant",
		Currency:        "USD",
		ToolCallEnabled: true,
		ToolCallRates:   map[string]string{"web_search_call": "0.05"},
		Rates:           metering.Rates{Input: "2", Output: "8"},
	}
	price := card.at(time.Now().UTC())
	applyNativePriceMetadata(&price, model)
	if !price.ToolCallEnabled || price.ToolCallRates["web_search_call"] != "0.05" {
		t.Fatalf("published card rates were overwritten: enabled=%v rates=%v", price.ToolCallEnabled, price.ToolCallRates)
	}
	// An explicitly disabled card with rates must also survive.
	disabled := card
	disabled.ToolCallEnabled = false
	price = disabled.at(time.Now().UTC())
	applyNativePriceMetadata(&price, model)
	if price.ToolCallEnabled || price.ToolCallRates["web_search_call"] != "0.05" {
		t.Fatalf("disabled card settings were overwritten: enabled=%v rates=%v", price.ToolCallEnabled, price.ToolCallRates)
	}
	// A card without per-call settings inherits the model metadata.
	plain := meteringRateCard{Kind: "tenant", Currency: "USD", Rates: metering.Rates{Input: "2", Output: "8"}}
	price = plain.at(time.Now().UTC())
	applyNativePriceMetadata(&price, model)
	if !price.ToolCallEnabled || price.ToolCallRates["web_search_call"] != "0.03" {
		t.Fatalf("model metadata fallback missing: enabled=%v rates=%v", price.ToolCallEnabled, price.ToolCallRates)
	}
}

func TestShadowPriceMatchesCardPreviewForToolCalls(t *testing.T) {
	card := meteringRateCard{
		Kind:            "tenant",
		Target:          "card-preview-model",
		Currency:        "USD",
		Source:          "test",
		ToolCallEnabled: true,
		ToolCallRates:   map[string]string{"web_search_call": "0.05"},
		Rates:           metering.Rates{Input: "2", CacheRead: "0", CacheWrite: "0", CacheWrite5m: "0", CacheWrite1h: "0", Output: "8"},
	}
	if err := card.validate(); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	snapshot := card.at(at)
	applyNativePriceMetadata(&snapshot, toolCallTestModel(nil))
	usage := Usage{PromptTokens: 1000, CompletionTokens: 100, ToolCalls: map[string]int64{"web_search_call": 1}}
	charge := shadowPrice(&snapshot, usage, 0)
	if charge.Charge == nil || charge.Status != "estimated" {
		t.Fatalf("shadow charge = %+v", charge)
	}
	want := "0.052800000000"
	if charge.Charge.Amount != want {
		t.Fatalf("shadow charge amount = %s, want %s", charge.Charge.Amount, want)
	}
	units, err := meteringUnits(usage)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := metering.Price(snapshot.Rates, units, snapshot.Currency, "")
	if err != nil {
		t.Fatal(err)
	}
	extra, err := metering.PricePerCall(snapshot.ToolCallRates, usage.ToolCalls, snapshot.Currency, "")
	if err != nil {
		t.Fatal(err)
	}
	preview, err = metering.MergeCharges(preview, extra)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Amount != charge.Charge.Amount {
		t.Fatalf("preview %s != captured shadow charge %s", preview.Amount, charge.Charge.Amount)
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

// TestPriceUsageLinkedPricingRebuildsToolFeeOnce reproduces the store
// persistence pass for a linked pricing model: CostUSD is rebuilt from the
// host's captured tenant rates while the usage value already carries the
// gateway's per-call surcharge marker. The fee must appear exactly once.
func TestPriceUsageLinkedPricingRebuildsToolFeeOnce(t *testing.T) {
	model := toolCallTestModel(map[string]string{
		"tool_call_billing_enabled": "true",
		"tool_call_prices_usd":      `{"web_search_call":"0.03"}`,
	})
	model.OutputPriceUSDPer1M = 6
	model.pricingReference = &modelPricingReference{ProviderID: "supplier", ProviderModelID: "model", UpstreamModel: "wholesale"}
	raw := Usage{PromptTokens: 1000, CompletionTokens: 100, ToolCalls: map[string]int64{"web_search_call": 1}}
	at := time.Now().UTC()
	tokenCost := 1000*2/1_000_000.0 + 100*6/1_000_000.0
	want := tokenCost + 0.03

	gatewayUsage := priceUsageAt(model, raw, at)
	if math.Abs(gatewayUsage.CostUSD-want) > 1e-12 {
		t.Fatalf("gateway cost = %.12f, want %.12f", gatewayUsage.CostUSD, want)
	}
	rebuilt := gatewayUsage
	rebuilt.CostUSD = tokenCost
	storedUsage := priceUsageAt(model, rebuilt, at)
	if math.Abs(storedUsage.CostUSD-want) > 1e-12 {
		t.Fatalf("rebuilt stored cost = %.12f, want %.12f", storedUsage.CostUSD, want)
	}
	if math.Abs(storedUsage.ToolCallCostUSD-0.03) > 1e-12 {
		t.Fatalf("rebuilt stored tool call cost = %.12f, want 0.03", storedUsage.ToolCallCostUSD)
	}
}

func TestSubscriptionResponsesStreamCountsReconstructedToolCalls(t *testing.T) {
	model := toolCallTestModel(map[string]string{
		"tool_call_billing_enabled": "true",
		"tool_call_prices_usd":      `{"web_search_call":"0.03"}`,
	})
	item, err := json.Marshal(map[string]any{
		"type": "response.output_item.done", "output_index": 0,
		"item": map[string]any{"type": "web_search_call", "status": "completed"},
	})
	if err != nil {
		t.Fatal(err)
	}
	terminal, err := json.Marshal(map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id": "resp_1", "output": []any{},
			"usage": map[string]any{"input_tokens": 10, "output_tokens": 1, "total_tokens": 11},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	stream := "data: " + string(item) + "\n\ndata: " + string(terminal) + "\n\n"
	_, _, streamedUsage, err := consumeSubscriptionResponsesStream(strings.NewReader(stream), nil)
	if err != nil {
		t.Fatal(err)
	}
	if streamedUsage.ToolCalls["web_search_call"] != 1 {
		t.Fatalf("reconstructed stream lost tool evidence: %+v", streamedUsage.ToolCalls)
	}
	bufferedUsage := usageFromMap(map[string]any{
		"usage":  map[string]any{"input_tokens": 10, "output_tokens": 1, "total_tokens": 11},
		"output": []any{map[string]any{"type": "web_search_call", "status": "completed"}},
	})
	streamedPriced := priceUsage(model, streamedUsage)
	bufferedPriced := priceUsage(model, bufferedUsage)
	if math.Abs(streamedPriced.CostUSD-bufferedPriced.CostUSD) > 1e-12 || math.Abs(streamedPriced.ToolCallCostUSD-0.03) > 1e-12 {
		t.Fatalf("streamed cost %.12f (tool %.12f) != buffered %.12f", streamedPriced.CostUSD, streamedPriced.ToolCallCostUSD, bufferedPriced.CostUSD)
	}

	// Explicit zero counters still win over reconstructed output items.
	zeroTerminal, err := json.Marshal(map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id": "resp_2", "output": []any{},
			"usage": map[string]any{
				"input_tokens": 10, "output_tokens": 1,
				"server_tool_use": map[string]any{"web_search_call": 0},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, zeroUsage, err := consumeSubscriptionResponsesStream(strings.NewReader("data: "+string(item)+"\n\ndata: "+string(zeroTerminal)+"\n\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !zeroUsage.serverToolUseReported || len(zeroUsage.ToolCalls) != 0 {
		t.Fatalf("explicit zero counters must suppress reconstructed output items: %+v", zeroUsage.ToolCalls)
	}
}

func TestShadowPriceChargesConfirmedToolFeeWithoutTokenEvidence(t *testing.T) {
	model := toolCallTestModel(map[string]string{
		"tool_call_billing_enabled": "true",
		"tool_call_prices_usd":      `{"web_search_call":"0.03"}`,
	})
	at := time.Now().UTC()
	price := legacyMeteringPrice(model, at, false)
	usage := Usage{ToolCalls: map[string]int64{"web_search_call": 1}}
	live := priceUsage(model, usage)
	if math.Abs(live.CostUSD-0.03) > 1e-12 {
		t.Fatalf("live tool-only cost = %.12f, want 0.03", live.CostUSD)
	}
	charge := shadowPrice(&price, usage, live.CostUSD)
	if charge.Status != "estimated" || charge.Charge == nil || !equalStatementMoney(charge.Charge.Amount, "0.03") {
		t.Fatalf("shadow charge did not reconcile the confirmed tool fee: %+v", charge)
	}
	evidence := &statementEvidence{
		Admission: &meteringRequestSnapshot{RequestID: "tool-only", LegacyPrice: &price},
		Settlement: &struct {
			Tenant   meteringShadowCharge    `json:"tenant"`
			Attempts []meteringAttemptCharge `json:"attempts"`
		}{Tenant: charge},
	}
	var result statementResult
	appendTenantStatement(&result, evidence, "tool-billing-model")
	if len(result.Rows) != 1 || result.Rows[0].Status != "estimated" || result.Rows[0].Amount == nil || !equalStatementMoney(*result.Rows[0].Amount, "0.03") {
		t.Fatalf("tenant statement lost the confirmed tool fee: %+v", result.Rows)
	}
	var toolLine bool
	for _, line := range result.Rows[0].Lines {
		if line.Kind == "web_search_call" {
			toolLine = true
		}
	}
	if !toolLine {
		t.Fatalf("tenant statement missing web_search_call line: %+v", result.Rows[0].Lines)
	}
	pending := shadowPrice(&price, Usage{}, 0)
	if pending.Status != "pending" || pending.Reason != "usage_presence_unknown" {
		t.Fatalf("entirely unreported usage must stay pending: %+v", pending)
	}
}
