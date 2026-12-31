package server

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	"tokenhub/backend/internal/metering"
)

// TestFinishCallChargesPerCallToolOnceThroughNormalPath exercises the real
// gateway completion path: finishCall prices usage, then GormStore.FinishCall
// prices the same usage again before persisting the quota, usage record and
// shadow settlement. The per-call surcharge must appear exactly once in all
// three.
func TestFinishCallChargesPerCallToolOnceThroughNormalPath(t *testing.T) {
	store, project, key, _ := setupUserQuotaTest(t, map[string]any{})
	store.AddModel(Model{
		Name:                "tool-billing-model",
		Modality:            "chat",
		Status:              StatusActive,
		InputPriceUSDPer1M:  2,
		OutputPriceUSDPer1M: 8,
		Metadata: map[string]string{
			"tool_call_billing_enabled": "true",
			"tool_call_prices_usd":      `{"web_search_call":"0.03"}`,
		},
	})
	call, err := store.StartCall(context.Background(), project, key, "tool-billing-model", 0)
	if err != nil {
		t.Fatal(err)
	}
	usage := usageFromMap(map[string]any{
		"usage": map[string]any{
			"input_tokens":    1000,
			"output_tokens":   100,
			"server_tool_use": map[string]any{"web_search_call": 1},
		},
	})
	app := New(store)
	app.finishCall(GatewayCallCompletion{
		Call:       call,
		Usage:      usage,
		StatusCode: 200,
	})

	want := 1000*2/1_000_000.0 + 100*8/1_000_000.0 + 0.03
	var record UsageRecord
	if err := store.db.First(&record, "request_id = ?", call.RequestID).Error; err != nil {
		t.Fatal(err)
	}
	if math.Abs(record.CostUSD-want) > 1e-9 {
		t.Fatalf("stored usage record cost = %.12f, want %.12f", record.CostUSD, want)
	}
	var quota QuotaBucket
	if err := store.db.First(&quota, "key_id = ? AND scope = ? AND bucket = ?", key.ID, "day", dayBucket(call.StartedAt)).Error; err != nil {
		t.Fatal(err)
	}
	if math.Abs(quota.CostUSD-want) > 1e-9 {
		t.Fatalf("daily quota cost = %.12f, want %.12f", quota.CostUSD, want)
	}
	var entry meteringEntry
	if err := store.db.First(&entry, "id = ?", call.RequestID+":shadow").Error; err != nil {
		t.Fatal(err)
	}
	var settlement struct {
		Tenant meteringShadowCharge `json:"tenant"`
	}
	if err := json.Unmarshal([]byte(entry.Payload), &settlement); err != nil {
		t.Fatal(err)
	}
	tenant := settlement.Tenant
	if !equalStatementMoney(tenant.LegacyUSD, "0.0328") {
		t.Fatalf("shadow legacy usd = %s, want 0.0328", tenant.LegacyUSD)
	}
	if tenant.Charge == nil || !equalStatementMoney(tenant.Charge.Amount, tenant.LegacyUSD) {
		t.Fatalf("shadow charge disagrees with stored cost: %+v", tenant)
	}
	if tenant.UsageSource != "legacy_adapter_unverified" || tenant.Status != "estimated" {
		t.Fatalf("unexpected shadow status: %+v", tenant)
	}
	var toolLine bool
	for _, line := range tenant.Charge.Lines {
		if line.Kind == "web_search_call" {
			toolLine = true
			if line.Units != 1 || line.Rate != "0.03" {
				t.Fatalf("shadow tool line = %+v", line)
			}
		}
	}
	if !toolLine {
		t.Fatalf("shadow charge missing web_search_call line: %+v", tenant.Charge.Lines)
	}
}

// TestMeteringPreviewMatchesCapturedToolCallPrice guards against rate-card
// overrides silently dropping published tool prices at admission.
func TestMeteringPreviewMatchesCapturedToolCallPrice(t *testing.T) {
	store, project, key, _ := setupUserQuotaTest(t, map[string]any{})
	card := meteringRateCard{
		Kind:            "tenant",
		Target:          "user-quota-model",
		Currency:        "USD",
		Source:          "test",
		ToolCallEnabled: true,
		ToolCallRates:   map[string]string{"web_search_call": "0.03"},
		Rates: metering.Rates{
			Input: "2", CacheRead: "0", CacheWrite: "0", CacheWrite5m: "0", CacheWrite1h: "0", Output: "8",
		},
	}
	if _, err := store.PublishMeteringCard(card); err != nil {
		t.Fatal(err)
	}
	call, err := store.StartCall(context.Background(), project, key, "user-quota-model", 0)
	if err != nil {
		t.Fatal(err)
	}
	var entry meteringEntry
	if err := store.db.First(&entry, "id = ?", call.RequestID+":admission").Error; err != nil {
		t.Fatal(err)
	}
	var admission meteringRequestSnapshot
	if err := json.Unmarshal([]byte(entry.Payload), &admission); err != nil {
		t.Fatal(err)
	}
	if !admission.Price.ToolCallEnabled || admission.Price.ToolCallRates["web_search_call"] != "0.03" {
		t.Fatalf("admission lost published tool rates: %+v", admission.Price)
	}
	usage := Usage{PromptTokens: 1000, CompletionTokens: 100, ToolCalls: map[string]int64{"web_search_call": 1}}
	units, err := meteringUnits(usage)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := metering.Price(admission.Price.Rates, units, admission.Price.Currency, "")
	if err != nil {
		t.Fatal(err)
	}
	extra, err := metering.PricePerCall(admission.Price.ToolCallRates, usage.ToolCalls, admission.Price.Currency, "")
	if err != nil {
		t.Fatal(err)
	}
	preview, err = metering.MergeCharges(preview, extra)
	if err != nil {
		t.Fatal(err)
	}
	charge := shadowPrice(&admission.Price, usage, 0.0328)
	if charge.Charge == nil || charge.Charge.Amount != preview.Amount {
		t.Fatalf("captured shadow charge %+v != preview %s", charge.Charge, preview.Amount)
	}
}
