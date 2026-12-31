package server

import (
	"encoding/json"
	"math"
	"strconv"
	"testing"
	"time"

	"gorm.io/gorm"

	"tokenhub/backend/internal/metering"
)

const testContextTierPrices = `{"tiers":[
	{"name":"standard","up_to_tokens":32000,"rates":{"input":"1","cache_read":"0.1","cache_write":"1.25","cache_write_5m":"1.5","cache_write_1h":"2","output":"4"}},
	{"name":"long","up_to_tokens":128000,"rates":{"input":"2","cache_read":"0.2","cache_write":"2.5","cache_write_5m":"3","cache_write_1h":"4","output":"8"}},
	{"name":"ultra","up_to_tokens":0,"rates":{"input":"4","cache_read":"0.4","cache_write":"5","cache_write_5m":"6","cache_write_1h":"8","output":"16"}}
]}`

func testTieredModel() Model {
	return Model{
		Name:                   "tiered-chat",
		Modality:               "chat",
		InputPriceUSDPer1M:     1,
		CacheReadPriceUSDPer1M: 0.1,
		OutputPriceUSDPer1M:    4,
		Metadata: map[string]string{
			contextTierEnabledKey: "true",
			contextTierPricesKey:  testContextTierPrices,
		},
	}
}

func TestPriceUsageAppliesContextTiers(t *testing.T) {
	model := testTieredModel()
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		prompt   int64
		output   int64
		wantTier string
		wantCost float64
	}{
		{"standard boundary", 32000, 1000, "standard", (32000*1 + 1000*4) / 1_000_000.0},
		{"long lower edge", 32001, 1000, "long", (32001*2 + 1000*8) / 1_000_000.0},
		{"long upper edge", 128000, 1000, "long", (128000*2 + 1000*8) / 1_000_000.0},
		{"ultra", 200000, 1000, "ultra", (200000*4 + 1000*16) / 1_000_000.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := priceUsageAt(model, Usage{PromptTokens: tc.prompt, CompletionTokens: tc.output}, at)
			if usage.PricingTier != tc.wantTier {
				t.Fatalf("tier = %q, want %q", usage.PricingTier, tc.wantTier)
			}
			if math.Abs(usage.CostUSD-tc.wantCost) > 1e-12 {
				t.Fatalf("cost = %.12f, want %.12f", usage.CostUSD, tc.wantCost)
			}
		})
	}
}

func TestPriceUsageContextTierIsIdempotent(t *testing.T) {
	model := testTieredModel()
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	once := priceUsageAt(model, Usage{PromptTokens: 200000, CompletionTokens: 1000}, at)
	twice := priceUsageAt(model, once, at)
	if once.CostUSD != twice.CostUSD || once.PricingTier != twice.PricingTier || once.InputCostUSD != twice.InputCostUSD {
		t.Fatalf("repeated pricing changed charge: once=%+v twice=%+v", once, twice)
	}
	baseline := Model{Name: "plain", Modality: "chat", InputPriceUSDPer1M: 1, OutputPriceUSDPer1M: 4}
	legacy := priceUsageAt(baseline, Usage{PromptTokens: 200000, CompletionTokens: 1000}, at)
	if legacy.PricingTier != "" {
		t.Fatalf("untiered model reported a tier: %q", legacy.PricingTier)
	}
}

func TestPriceUsageContextTierComposesWithPricingPeriods(t *testing.T) {
	model := testTieredModel()
	peakInput, peakOutput := 10.0, 20.0
	model.PricingPeriods = []ModelPricingPeriod{{
		Name:                "peak",
		Timezone:            "UTC",
		StartTime:           "01:00",
		EndTime:             "04:00",
		InputPriceUSDPer1M:  &peakInput,
		OutputPriceUSDPer1M: &peakOutput,
	}}
	at := time.Date(2026, 12, 28, 2, 30, 0, 0, time.UTC)
	usage := priceUsageAt(model, Usage{PromptTokens: 200000, CompletionTokens: 1000}, at)
	if usage.PricingTier != "ultra" {
		t.Fatalf("tier = %q, want ultra", usage.PricingTier)
	}
	// The tier overrides the period prices, not the other way around.
	want := (200000*4 + 1000*16) / 1_000_000.0
	if math.Abs(usage.CostUSD-want) > 1e-12 {
		t.Fatalf("cost = %.12f, want %.12f", usage.CostUSD, want)
	}
}

func TestPriceUsageContextTierFailsClosedOnMissingPromptTokens(t *testing.T) {
	model := testTieredModel()
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	usage := priceUsageAt(model, Usage{
		PromptTokens:         0,
		CompletionTokens:     1000,
		EstimatedInputTokens: 50000,
	}, at)
	if usage.PricingTier != "ultra" {
		t.Fatalf("missing prompt tokens should fall back to highest tier, got %q", usage.PricingTier)
	}
	want := 1000 * 16 / 1_000_000.0
	if math.Abs(usage.CostUSD-want) > 1e-12 {
		t.Fatalf("cost = %.12f, want %.12f", usage.CostUSD, want)
	}
	unverified := contextTierUsageUnverified(Usage{PromptTokens: 1000, MeteringInvalid: true}, 1000)
	if !unverified {
		t.Fatalf("MeteringInvalid usage must be treated as unverified")
	}
}

func TestShadowPriceMatchesTieredLiveCharge(t *testing.T) {
	model := testTieredModel()
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	admission := legacyMeteringPrice(model, at, false)
	if admission.ContextTiers == nil {
		t.Fatalf("admission snapshot did not freeze context tiers")
	}
	for _, usage := range []Usage{
		{PromptTokens: 16000, CompletionTokens: 500},
		{PromptTokens: 64000, CompletionTokens: 500},
		{PromptTokens: 240000, CompletionTokens: 500},
		{PromptTokens: 0, CompletionTokens: 500, EstimatedInputTokens: 50000},
	} {
		live := priceUsageAt(model, usage, at)
		shadow := shadowPrice(&admission, usage, live.CostUSD)
		if shadow.Status != "estimated" || shadow.Charge == nil {
			t.Fatalf("shadow price not estimated for %+v: %+v", usage, shadow)
		}
		if shadow.Tier != live.PricingTier {
			t.Fatalf("tier mismatch for %+v: shadow=%q live=%q", usage, shadow.Tier, live.PricingTier)
		}
		liveDecimal := strconv.FormatFloat(live.CostUSD, 'f', 12, 64)
		if !equalStatementMoney(shadow.Charge.Amount, liveDecimal) {
			t.Fatalf("amount mismatch for %+v: shadow=%s live=%s", usage, shadow.Charge.Amount, liveDecimal)
		}
	}
}

func TestValidateContextTierPricingMetadata(t *testing.T) {
	if err := validateContextTierPricingMetadata(nil); err != nil {
		t.Fatal(err)
	}
	if err := validateContextTierPricingMetadata(testTieredModel().Metadata); err != nil {
		t.Fatal(err)
	}
	invalid := map[string]string{
		contextTierEnabledKey: "true",
		contextTierPricesKey:  `{"tiers":[{"up_to_tokens":0,"rates":{"input":"1"}}]}`,
	}
	if err := validateContextTierPricingMetadata(invalid); err == nil {
		t.Fatal("incomplete tier rates accepted")
	}
	invalid[contextTierPricesKey] = testContextTierPrices
	invalid[modelPricingModeKey] = "provider"
	if err := validateContextTierPricingMetadata(invalid); err == nil {
		t.Fatal("provider pricing mode combined with context tiers accepted")
	}
}

func TestApplyProviderContextTiersPrefersSupplierCatalog(t *testing.T) {
	provider := ProviderModel{
		Modality:            "chat",
		InputPriceUSDPer1M:  0.1,
		OutputPriceUSDPer1M: 0.5,
		Metadata: map[string]string{
			metering.SupplierReferencePricesKey: `{"input":0.1,"output":0.5,"cache_read":0.01,"cache_write":0.125}`,
			metering.SupplierPricingTiersKey:    `[{"prompt_tokens_gt":100000,"input":0.5,"output":2.5,"cache_read":0.05,"cache_write":0.625,"cache_write_1h":1}]`,
			contextTierEnabledKey:               "true",
			contextTierPricesKey:                testContextTierPrices,
		},
	}
	short, shortTier := applyProviderContextTiers(provider, Usage{PromptTokens: 10000})
	if shortTier != "standard" || short.InputPriceUSDPer1M != 0.1 || short.OutputPriceUSDPer1M != 0.5 {
		t.Fatalf("unexpected short supplier tier: %q %+v", shortTier, short)
	}
	long, longTier := applyProviderContextTiers(provider, Usage{PromptTokens: 150000})
	if longTier != "tier_1" || long.InputPriceUSDPer1M != 0.5 || long.OutputPriceUSDPer1M != 2.5 {
		t.Fatalf("supplier long-context tier did not take precedence: %q %+v", longTier, long)
	}
	unverified, fallbackTier := applyProviderContextTiers(provider, Usage{PromptTokens: 0, CompletionTokens: 100, EstimatedInputTokens: 50000})
	if fallbackTier != "tier_1" || unverified.InputPriceUSDPer1M != 0.5 {
		t.Fatalf("unverified usage must fail closed on supplier highest tier: %q %+v", fallbackTier, unverified)
	}
	delete(provider.Metadata, metering.SupplierPricingTiersKey)
	delete(provider.Metadata, metering.SupplierReferencePricesKey)
	local, localTier := applyProviderContextTiers(provider, Usage{PromptTokens: 200000})
	if localTier != "ultra" || local.InputPriceUSDPer1M != 4 {
		t.Fatalf("expected TokenHub local provider tier fallback: %q %+v", localTier, local)
	}
}

func TestProviderUncoveredIntervalUsesConfiguredRates(t *testing.T) {
	provider := ProviderModel{
		Modality:               "chat",
		InputPriceUSDPer1M:     0.4,
		CacheReadPriceUSDPer1M: 0.04,
		OutputPriceUSDPer1M:    2,
		Metadata: map[string]string{
			metering.SupplierOriginalCurrencyKey: "USD",
			metering.SupplierOriginalUnitKey:     "per_million_tokens",
			metering.SupplierPricingTiersKey:     `[{"prompt_tokens_gt":100000,"input":0.5,"output":2.5}]`,
			metering.SupplierReferencePricesKey:  `{"currency":"CNY","input":6,"output":20}`,
		},
	}
	short, tier := applyProviderContextTiers(provider, Usage{PromptTokens: 10000, CompletionTokens: 1000})
	cost := float64(10000)*short.InputPriceUSDPer1M/1_000_000.0 + float64(1000)*short.OutputPriceUSDPer1M/1_000_000.0
	if tier != "standard" || math.Abs(cost-0.006) > 1e-12 {
		t.Fatalf("short request cost = %.12f tier=%q, want 0.006/standard", cost, tier)
	}
	cny := provider
	cny.Metadata = map[string]string{
		metering.SupplierOriginalCurrencyKey: "CNY",
		metering.SupplierPricingTiersKey:     `[{"input_tokens_lte":32000,"input":0.2,"output":0.8}]`,
	}
	priced, tier := applyProviderContextTiers(cny, Usage{PromptTokens: 10000, CompletionTokens: 1000})
	if tier != "" || priced.InputPriceUSDPer1M != 0.4 || priced.OutputPriceUSDPer1M != 2 {
		t.Fatalf("CNY catalog rates replaced USD provider configuration: %q %+v", tier, priced)
	}
}

func TestUsageFromMapCapturesSupplierTierFeedback(t *testing.T) {
	usage := usageFromMap(map[string]any{
		"usage": map[string]any{
			"prompt_tokens": 600000,
			"output_tokens": 200,
			"service_tier":  "priority",
		},
	})
	if usage.SupplierTier != "priority" || usage.PromptTokens != 600000 {
		t.Fatalf("supplier tier feedback not captured: %+v", usage)
	}
}

func TestTenantShadowIgnoresSupplierTierFeedback(t *testing.T) {
	model := testTieredModel()
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	usage := Usage{PromptTokens: 200000, CompletionTokens: 1000, SupplierTier: "standard"}
	live := priceUsageAt(model, usage, at)
	if live.PricingTier != "ultra" {
		t.Fatalf("live tier = %q, want ultra", live.PricingTier)
	}
	admission := &meteringRequestSnapshot{RequestID: "req_tenant_shadow", Price: legacyMeteringPrice(model, at, false)}
	tenant := shadowPrice(&admission.Price, usage, live.CostUSD)
	if tenant.Status != "estimated" || tenant.Tier != "ultra" || tenant.Charge == nil {
		t.Fatalf("tenant shadow used supplier feedback: %+v", tenant)
	}
	liveDecimal := strconv.FormatFloat(live.CostUSD, 'f', 12, 64)
	if !equalStatementMoney(tenant.Charge.Amount, liveDecimal) {
		t.Fatalf("tenant shadow amount = %s, want %s", tenant.Charge.Amount, liveDecimal)
	}
	settlement := &struct {
		Tenant   meteringShadowCharge    `json:"tenant"`
		Attempts []meteringAttemptCharge `json:"attempts"`
	}{Tenant: tenant}
	out := &statementResult{}
	appendTenantStatement(out, &statementEvidence{Admission: admission, At: at, Settlement: settlement}, model.Name)
	if len(out.Rows) != 1 {
		t.Fatalf("statement rows = %d, want 1", len(out.Rows))
	}
	row := out.Rows[0]
	if row.Status != "estimated" || row.Reason != "recorded_tenant_charge" {
		t.Fatalf("statement row not reconciled: status=%q reason=%q", row.Status, row.Reason)
	}
	if row.Amount == nil || !equalStatementMoney(*row.Amount, liveDecimal) || row.Price == nil || row.Price.ContextTier != "ultra" {
		t.Fatalf("statement disagrees with live charge: amount=%v price=%+v", row.Amount, row.Price)
	}
}

func TestApplyNativePriceMetadataPreservesPublishedCardTiers(t *testing.T) {
	cardTiers, err := metering.ParseContextTiers(testContextTierPrices)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	for _, model := range []Model{
		{Modality: "chat"},
		testTieredModel(),
	} {
		card := meteringRateCard{
			Kind:         "tenant",
			Target:       "tiered-chat",
			Source:       "published_rate_card",
			Currency:     "USD",
			Rates:        metering.Rates{Input: "1", CacheRead: "0.1", CacheWrite: "1.25", CacheWrite5m: "1.5", CacheWrite1h: "2", Output: "4"},
			ContextTiers: cardTiers,
		}
		snapshot := card.at(at)
		applyNativePriceMetadata(&snapshot, model)
		if snapshot.ContextTiers != cardTiers {
			t.Fatalf("published card tiers were replaced for model metadata %+v: %+v", model.Metadata, snapshot.ContextTiers)
		}
	}
}

func TestProbeProviderStreamEventUsageCarriesTopLevelServiceTier(t *testing.T) {
	frame := `{"service_tier":"priority","usage":{"prompt_tokens":1000,"completion_tokens":50}}`
	stream, ok := probeProviderStreamEvent(frame).usage()
	if !ok || stream.SupplierTier != "priority" || stream.PromptTokens != 1000 {
		t.Fatalf("stream frame lost top-level service tier: ok=%v usage=%+v", ok, stream)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(frame), &body); err != nil {
		t.Fatal(err)
	}
	nonStream := usageFromMap(body)
	if nonStream.SupplierTier != stream.SupplierTier || nonStream.PromptTokens != stream.PromptTokens {
		t.Fatalf("stream and non-stream supplier feedback differ: stream=%+v nonStream=%+v", stream, nonStream)
	}
	provider := ProviderModel{
		Modality:            "chat",
		InputPriceUSDPer1M:  0.1,
		OutputPriceUSDPer1M: 0.5,
		Metadata: map[string]string{
			metering.SupplierPricingTiersKey: `{"currency":"USD","unit":"per_million_tokens","tiers":[{"service_tier":"priority","input_length_label":"<=100000","input":0.45,"output":1.8},{"service_tier":"priority","input_length_label":">100000","input":0.9,"output":3.6}]}`,
		},
	}
	streamPriced, streamTier := applyProviderContextTiers(provider, stream)
	nonStreamPriced, nonStreamTier := applyProviderContextTiers(provider, nonStream)
	if streamTier != nonStreamTier || streamPriced.InputPriceUSDPer1M != nonStreamPriced.InputPriceUSDPer1M {
		t.Fatalf("stream and non-stream selected different supplier rates: %q %+v vs %q %+v", streamTier, streamPriced, nonStreamTier, nonStreamPriced)
	}
	if streamTier != "priority:<=100000" || streamPriced.InputPriceUSDPer1M != 0.45 {
		t.Fatalf("unexpected supplier rate for priority feedback: %q %+v", streamTier, streamPriced)
	}
}

func TestBoundedFinalTierRejectedByAdminAndRateCard(t *testing.T) {
	bounded := `{"tiers":[
		{"name":"standard","up_to_tokens":32000,"rates":{"input":"1","cache_read":"0.1","cache_write":"1.25","cache_write_5m":"1.5","cache_write_1h":"2","output":"4"}},
		{"name":"long","up_to_tokens":128000,"rates":{"input":"2","cache_read":"0.2","cache_write":"2.5","cache_write_5m":"3","cache_write_1h":"4","output":"8"}}
	]}`
	metadata := map[string]string{
		contextTierEnabledKey: "true",
		contextTierPricesKey:  bounded,
	}
	if err := validateContextTierPricingMetadata(metadata); err == nil {
		t.Fatal("admin metadata validation accepted a bounded final tier")
	}
	cfg, err := metering.ParseContextTiers(bounded)
	if err == nil || cfg != nil {
		t.Fatalf("shared validator accepted a bounded final tier: %+v", cfg)
	}
	card := meteringRateCard{
		Kind:         "tenant",
		Target:       "tiered-chat",
		Source:       "rate_card",
		Currency:     "USD",
		Rates:        metering.Rates{Input: "1", CacheRead: "0.1", CacheWrite: "1.25", CacheWrite5m: "1.5", CacheWrite1h: "2", Output: "4"},
		ContextTiers: &contextTierConfig{Tiers: []contextTier{{Name: "standard", UpToTokens: 32000, Rates: cardBaseRates()}}},
	}
	if err := card.validate(); err == nil {
		t.Fatal("rate-card validation accepted a bounded final tier")
	}
}

func cardBaseRates() metering.Rates {
	return metering.Rates{Input: "1", CacheRead: "0.1", CacheWrite: "1.25", CacheWrite5m: "1.5", CacheWrite1h: "2", Output: "4"}
}

func TestUpdateModelRejectsContextTiersInFinalProviderMode(t *testing.T) {
	store := newSQLiteIsolationStore(t)
	provider := store.AddProvider(Provider{Name: "Pricing provider", Type: ProviderMock, Status: StatusActive, Healthy: true})
	source := store.AddProviderModel(ProviderModel{
		ProviderID:          provider.ID,
		UpstreamModel:       "tiered-upstream",
		Modality:            "chat",
		Status:              StatusActive,
		InputPriceUSDPer1M:  0.5,
		OutputPriceUSDPer1M: 2.5,
		Metadata:            map[string]string{"pricing_status": "configured"},
	})
	store.AddModel(Model{
		Name:     "linked-model",
		Modality: "chat",
		Status:   StatusActive,
		Metadata: map[string]string{
			modelPricingModeKey:     "provider",
			modelPricingProviderKey: source.ID,
		},
	})
	_, err := store.UpdateModel("linked-model", Model{Metadata: map[string]string{
		contextTierEnabledKey: "true",
		contextTierPricesKey:  testContextTierPrices,
	}})
	httpErr := AsHTTPError(err)
	if httpErr == nil || httpErr.Status != 400 || httpErr.Code != "invalid_context_tier_pricing" {
		t.Fatalf("partial PATCH with provider pricing mode was accepted: %v", err)
	}
	var stored Model
	if err := store.db.First(&stored, "name = ?", "linked-model").Error; err != nil {
		t.Fatal(err)
	}
	if _, ok := stored.Metadata[contextTierEnabledKey]; ok {
		t.Fatalf("rejected PATCH persisted context tier metadata: %+v", stored.Metadata)
	}
}

func TestPublishedProviderCardTiersSurviveSupplierFeedback(t *testing.T) {
	store := newSQLiteIsolationStore(t)
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	provider := store.AddProvider(Provider{Name: "Card provider", Type: ProviderMock, Status: StatusActive, Healthy: true})
	upstream := "card-tiered"
	model := ProviderModel{
		ProviderID:          provider.ID,
		UpstreamModel:       upstream,
		Modality:            "chat",
		Status:              StatusActive,
		InputPriceUSDPer1M:  0.5,
		OutputPriceUSDPer1M: 2.5,
		Metadata: map[string]string{
			metering.SupplierPricingTiersKey: `{"currency":"USD","unit":"per_million_tokens","tiers":[{"service_tier":"standard","input_length_label":"<=100000","input":0.5,"output":2.5}]}`,
			contextTierEnabledKey:            "true",
			contextTierPricesKey:             `{"tiers":[{"name":"standard","up_to_tokens":0,"rates":{"input":"0.5","cache_read":"0.05","cache_write":"0.5","cache_write_5m":"0.5","cache_write_1h":"0.5","output":"2.5"}}]}`,
		},
	}
	store.AddProviderModel(model)
	cardTiers, err := metering.ParseContextTiers(`{"tiers":[{"name":"published","up_to_tokens":0,"rates":{"input":"1","cache_read":"0.1","cache_write":"1","cache_write_5m":"1","cache_write_1h":"1","output":"4"}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	card := meteringRateCard{
		Kind:          "provider",
		Target:        provider.ID + ":" + upstream,
		Source:        "published",
		Currency:      "USD",
		EffectiveFrom: at.Add(-time.Hour),
		Rates:         cardTiers.Tiers[0].Rates,
		ContextTiers:  cardTiers,
	}
	if err := store.db.Transaction(func(tx *gorm.DB) error {
		return saveMeteringEntry(tx, "card-published-1", "rate_card", "provider:"+card.Target, card, at.Add(-time.Hour))
	}); err != nil {
		t.Fatal(err)
	}
	for _, feedback := range []string{"", "standard"} {
		name := "without_feedback"
		if feedback != "" {
			name = "with_supplier_feedback"
		}
		t.Run(name, func(t *testing.T) {
			requestID := "req-published-" + name
			admission := meteringRequestSnapshot{RequestID: requestID, Price: card.at(at), BudgetDay: "2026-12-28", BudgetMonth: "2026-12"}
			if err := store.db.Transaction(func(tx *gorm.DB) error {
				return saveMeteringEntry(tx, requestID+":admission", "admission", requestID, admission, at)
			}); err != nil {
				t.Fatal(err)
			}
			route, err := store.PrepareMeteringAttempt(requestID, 1, RouteSelection{Provider: provider, ProviderModel: upstream}, at)
			if err != nil {
				t.Fatal(err)
			}
			if route.MeteringSnapshot == nil || route.MeteringSnapshot.Price == nil || route.MeteringSnapshot.Price.Source != "published" {
				t.Fatalf("published provider card was not captured: %+v", route.MeteringSnapshot)
			}
			call := CallContext{
				RequestID: requestID,
				RouteAttempts: []RouteAttempt{{
					Invoked:   true,
					Selection: route,
					Usage:     Usage{PromptTokens: 1000, CompletionTokens: 100, SupplierTier: feedback},
					StartedAt: at,
				}},
			}
			if err := store.settleMeteringShadow(store.db, call, call.RouteAttempts[0].Usage, 200, at); err != nil {
				t.Fatal(err)
			}
			var entry meteringEntry
			if err := store.db.First(&entry, "id = ?", requestID+":shadow").Error; err != nil {
				t.Fatal(err)
			}
			var settlement struct {
				Attempts []meteringAttemptCharge `json:"attempts"`
			}
			if err := json.Unmarshal([]byte(entry.Payload), &settlement); err != nil {
				t.Fatal(err)
			}
			if len(settlement.Attempts) != 1 || settlement.Attempts[0].Charge.Charge == nil {
				t.Fatalf("missing attempt shadow charge: %+v", settlement.Attempts)
			}
			amount := settlement.Attempts[0].Charge.Charge.Amount
			want := "0.001400000000"
			if !equalStatementMoney(amount, want) {
				t.Fatalf("feedback=%q: published card charge = %q, want %q", feedback, amount, want)
			}
		})
	}
}
