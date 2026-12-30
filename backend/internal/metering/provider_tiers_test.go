package metering

import (
	"strings"
	"testing"
)

func TestParseProviderContextTiersPromptTokensGreaterThan(t *testing.T) {
	metadata := map[string]string{
		SupplierReferencePricesKey: `{"input":0.1,"output":0.5,"cache_read":0.01,"cache_write":0.125}`,
		SupplierPricingTiersKey:    `[{"prompt_tokens_gt":100000,"input":0.5,"output":2.5,"cache_read":0.05,"cache_write":0.625,"cache_write_1h":1}]`,
	}
	cfg, source := ParseProviderContextTiers(metadata, "")
	if cfg == nil || source != ProviderSupplierTierSource {
		t.Fatalf("expected supplier tiers, got %v (%q)", cfg, source)
	}
	if len(cfg.Tiers) != 2 || cfg.Tiers[0].UpToTokens != 100000 || cfg.Tiers[1].UpToTokens != 0 {
		t.Fatalf("unexpected tier bounds: %+v", cfg.Tiers)
	}
	if cfg.Tiers[0].Rates.Input != "0.1" || cfg.Tiers[1].Rates.Input != "0.5" || cfg.Tiers[1].Rates.Output != "2.5" {
		t.Fatalf("unexpected tier rates: %+v", cfg.Tiers)
	}
	if cfg.Tiers[1].Rates.CacheWrite5m != "0.625" || cfg.Tiers[1].Rates.CacheWrite1h != "1" {
		t.Fatalf("cache write inheritance failed: %+v", cfg.Tiers[1].Rates)
	}
	short, name, _ := SelectProviderContextTier(cfg, 100000, "", false)
	if name != "standard" || short.Rates.Input != "0.1" {
		t.Fatalf("100000 tokens should stay on base tier, got %q %+v", name, short.Rates)
	}
	long, name, _ := SelectProviderContextTier(cfg, 100001, "", false)
	if name != "tier_1" || long.Rates.Input != "0.5" {
		t.Fatalf("100001 tokens should use the long-context tier, got %q %+v", name, long.Rates)
	}
	unverified, _, reason := SelectProviderContextTier(cfg, 0, "", true)
	if reason != UnverifiedTierReason || unverified.Rates.Input != "0.5" {
		t.Fatalf("unverified usage must fail closed on the highest tier, got %+v %q", unverified.Rates, reason)
	}
}

func TestParseProviderContextTiersAscendingBounds(t *testing.T) {
	metadata := map[string]string{
		SupplierReferencePricesKey: `{"input":0.06,"cache_read":0.003,"output":0.36,"cache_write_5m":0.075,"cache_write_1h":0.12}`,
		SupplierPricingTiersKey:    `[{"input_tokens_lte":32000,"input":0.03,"output":0.13},{"input_tokens_lte":256000,"input":0.1,"output":0.4},{"input_tokens_lte":1000000,"input":0.2,"output":0.8}]`,
	}
	cfg, _ := ParseProviderContextTiers(metadata, "")
	if cfg == nil || len(cfg.Tiers) != 3 {
		t.Fatalf("expected 3 tiers, got %+v", cfg)
	}
	if cfg.Tiers[0].Rates.CacheWrite1h != "0.12" || cfg.Tiers[1].Rates.CacheWrite1h != "0.12" {
		t.Fatalf("missing base cache write inheritance: %+v", cfg.Tiers)
	}
	for _, tc := range []struct {
		tokens int64
		want   string
	}{
		{32000, "0.03"},
		{32001, "0.1"},
		{256000, "0.1"},
		{256001, "0.2"},
		{1000001, "0.2"},
	} {
		selected, _, _ := SelectProviderContextTier(cfg, tc.tokens, "", false)
		if selected.Rates.Input != tc.want {
			t.Errorf("tokens=%d: got input=%q, want %q", tc.tokens, selected.Rates.Input, tc.want)
		}
	}
}

func TestParseProviderContextTiersServiceTierFeedback(t *testing.T) {
	metadata := map[string]string{
		SupplierPricingTiersKey: `{"currency":"USD","unit":"per_million_tokens","tiers":[{"service_tier":"standard","input_length_label":"<=512k","input":0.3,"output":1.2,"cache_read":0.06},{"service_tier":"standard","input_length_label":">512k","input":0.6,"output":2.4,"cache_read":0.12},{"service_tier":"priority","input_length_label":"<=512k","input":0.45,"output":1.8,"cache_read":0.09},{"service_tier":"priority","input_length_label":">512k","input":0.9,"output":3.6,"cache_read":0.18}]}`,
	}
	standard, _ := ParseProviderContextTiers(metadata, "")
	if standard == nil || len(standard.Tiers) != 2 || standard.Tiers[0].UpToTokens != 512000 {
		t.Fatalf("unexpected standard tiers: %+v", standard)
	}
	short, name, _ := SelectProviderContextTier(standard, 1000, "", false)
	if short.Rates.Input != "0.3" || name != "standard:<=512k" {
		t.Fatalf("unexpected short standard tier: %q %+v", name, short.Rates)
	}
	long, _, _ := SelectProviderContextTier(standard, 600000, "", false)
	if long.Rates.Input != "0.6" {
		t.Fatalf("unexpected long standard tier: %+v", long.Rates)
	}
	priorityCfg, _ := ParseProviderContextTiers(metadata, "priority")
	if priorityCfg == nil {
		t.Fatal("expected priority tier group")
	}
	priority, name, reason := SelectProviderContextTier(priorityCfg, 600000, "priority", false)
	if priority.Rates.Input != "0.9" || reason != SupplierTierFeedbackReason || name != "priority:>512k" {
		t.Fatalf("unexpected priority feedback tier: %q %q %+v", name, reason, priority.Rates)
	}
}

func TestParseProviderContextTiersReferenceEmbedded(t *testing.T) {
	metadata := map[string]string{
		SupplierReferencePricesKey: `{"input":2,"output":10,"cache_read":0.1,"cache_write":2.5,"tiers":[{"input":4,"output":15,"cache_read":0.2,"cache_write":5,"tier":{"type":"context","size":272000}}]}`,
	}
	cfg, _ := ParseProviderContextTiers(metadata, "")
	if cfg == nil || len(cfg.Tiers) != 2 || cfg.Tiers[0].UpToTokens != 272000 {
		t.Fatalf("unexpected embedded tiers: %+v", cfg)
	}
	short, _, _ := SelectProviderContextTier(cfg, 272000, "", false)
	long, _, _ := SelectProviderContextTier(cfg, 272001, "", false)
	if short.Rates.Input != "2" || long.Rates.Input != "4" || long.Rates.CacheWrite != "5" {
		t.Fatalf("unexpected embedded tier rates: %+v %+v", short.Rates, long.Rates)
	}
}

func TestParseProviderContextTiersIgnoresNonUSDAndEmpty(t *testing.T) {
	local := map[string]string{
		"context_tier_pricing_enabled": "true",
		"context_tier_prices_usd":      `{"tiers":[{"name":"only","up_to_tokens":0,"rates":{"input":"1","cache_read":"0.1","cache_write":"1","cache_write_5m":"1","cache_write_1h":"1","output":"4"}}]}`,
	}
	if cfg, _ := ParseProviderContextTiers(local, ""); cfg != nil {
		t.Fatal("local TokenHub config must not be treated as supplier catalog tiers")
	}
	nonUSD := map[string]string{
		SupplierPricingTiersKey: `{"currency":"CNY","unit":"per_million_tokens","tiers":[{"service_tier":"standard","input_length_label":"<=512k","input":2.1,"output":8.4,"cache_read":0.42}]}`,
	}
	if cfg, _ := ParseProviderContextTiers(nonUSD, ""); cfg != nil {
		t.Fatal("non-USD supplier tiers must be ignored")
	}
}

func TestSelectProviderContextTierEnforcesBoundsWithServiceFeedback(t *testing.T) {
	metadata := map[string]string{
		SupplierPricingTiersKey: `{"currency":"USD","unit":"per_million_tokens","tiers":[{"service_tier":"standard","input_length_label":"<=100000","input":0.1,"output":0.5},{"service_tier":"standard","input_length_label":">100000","input":0.5,"output":2.5}]}`,
	}
	cfg, _ := ParseProviderContextTiers(metadata, "")
	if cfg == nil {
		t.Fatal("expected supplier tier group")
	}
	long, name, _ := SelectProviderContextTier(cfg, 200000, "standard", false)
	if name != "standard:>100000" || long.Rates.Input != "0.5" {
		t.Fatalf("service label bypassed context threshold: %q %+v", name, long.Rates)
	}
	fallback, name, reason := SelectProviderContextTier(cfg, 0, "standard", true)
	if name != "standard:>100000" || fallback.Rates.Input != "0.5" || reason != UnverifiedTierReason {
		t.Fatalf("unverified usage must fail closed on the selected service group: %q %q %+v", name, reason, fallback.Rates)
	}
}

func TestParseProviderContextTiersValidatesReferenceEnvelope(t *testing.T) {
	cases := []struct {
		name string
		doc  string
	}{
		{"non-USD reference", `{"currency":"CNY","unit":"per_million_tokens","input":0.4,"output":1.6,"tiers":[{"input":6,"output":20,"tier":{"type":"context","size":272000}}]}`},
		{"unsupported unit", `{"currency":"USD","unit":"per_1k_tokens","input":0.4,"output":1.6,"tiers":[{"input":6,"output":20,"tier":{"type":"context","size":272000}}]}`},
	}
	for _, tc := range cases {
		cfg, _ := ParseProviderContextTiers(map[string]string{SupplierReferencePricesKey: tc.doc}, "")
		if cfg != nil {
			t.Fatalf("%s: invalid reference envelope accepted: %+v", tc.name, cfg)
		}
		if rates := supplierRatesFromJSON(tc.doc); len(rates) != 0 {
			t.Fatalf("%s: invalid reference base rates inherited: %+v", tc.name, rates)
		}
	}
	mixed := map[string]string{
		SupplierPricingTiersKey:    `[{"prompt_tokens_gt":100000,"input":0.5,"output":2.5}]`,
		SupplierReferencePricesKey: `{"currency":"CNY","input":6,"output":20}`,
	}
	cfg, _ := ParseProviderContextTiers(mixed, "")
	if cfg != nil && (cfg.Tiers[0].Rates.Input == "6" || (len(cfg.Tiers) > 1 && cfg.Tiers[1].Rates.Input == "6")) {
		t.Fatalf("CNY base rates leaked into USD supplier tiers: %+v", cfg.Tiers)
	}
}

func TestBareCatalogArrayValidatesSiblingCurrencyAndUnit(t *testing.T) {
	bare := `[{"input_tokens_lte":32000,"input":0.2,"output":0.8},{"input_tokens_lte":1000000,"input":1.2,"output":4.8}]`
	fallback := map[string]float64{"input": 0.4, "cache_read": 0.04, "cache_write": 0.4, "cache_write_5m": 0.4, "cache_write_1h": 0.4, "output": 2}
	for _, tc := range []struct {
		name     string
		currency string
		unit     string
	}{
		{"CNY catalog", "CNY", "per_million_tokens"},
		{"unsupported unit", "USD", "per_output_image"},
	} {
		metadata := map[string]string{
			SupplierPricingTiersKey:     bare,
			SupplierOriginalCurrencyKey: tc.currency,
			SupplierOriginalUnitKey:     tc.unit,
		}
		if cfg, _ := ParseProviderContextTiersWithFallback(metadata, "", fallback); cfg != nil {
			t.Fatalf("%s: bare array sibling metadata accepted: %+v", tc.name, cfg.Tiers)
		}
	}
	usd := map[string]string{
		SupplierPricingTiersKey:     bare,
		SupplierOriginalCurrencyKey: "USD",
		SupplierOriginalUnitKey:     "per_million_tokens",
	}
	cfg, source := ParseProviderContextTiersWithFallback(usd, "", fallback)
	if cfg == nil || source != ProviderSupplierTierSource || len(cfg.Tiers) != 2 {
		t.Fatalf("valid USD bare array rejected: %+v (%q)", cfg, source)
	}
	if cfg.Tiers[0].Rates.Input != "0.2" || cfg.Tiers[1].Rates.Input != "1.2" {
		t.Fatalf("unexpected bare array rates: %+v", cfg.Tiers)
	}
}

func TestSupplierTierUncoveredIntervalFallsBackToProviderRates(t *testing.T) {
	fallback := map[string]float64{"input": 0.4, "cache_read": 0.04, "cache_write": 0.4, "cache_write_5m": 0.4, "cache_write_1h": 0.4, "output": 2}
	metadata := map[string]string{
		SupplierPricingTiersKey:    `[{"prompt_tokens_gt":100000,"input":0.5,"output":2.5}]`,
		SupplierReferencePricesKey: `{"currency":"CNY","input":6,"output":20}`,
	}
	cfg, source := ParseProviderContextTiersWithFallback(metadata, "", fallback)
	if cfg == nil || source != ProviderSupplierTierSource || len(cfg.Tiers) != 2 {
		t.Fatalf("expected base band and long band, got %+v (%q)", cfg, source)
	}
	if cfg.Tiers[0].UpToTokens != 100000 || cfg.Tiers[0].Rates.Input != "0.4" || cfg.Tiers[0].Rates.Output != "2" {
		t.Fatalf("uncovered interval did not inherit provider rates: %+v", cfg.Tiers[0])
	}
	tier, _, _ := SelectProviderContextTier(cfg, 10000, "", false)
	charge, err := Price(tier.Rates, Units{Input: 10000, Output: 1000}, "USD", "")
	amount := strings.TrimRight(strings.TrimRight(charge.Amount, "0"), ".")
	if err != nil || amount != "0.006" {
		t.Fatalf("short request cost = %q, err=%v, want 0.006", charge.Amount, err)
	}
	free := map[string]string{
		SupplierPricingTiersKey:    `[{"prompt_tokens_gt":100000,"input":0.5,"output":2.5}]`,
		SupplierReferencePricesKey: `{"input":0,"cache_read":0,"cache_write":0,"cache_write_5m":0,"cache_write_1h":0,"output":0}`,
	}
	freeCfg, _ := ParseProviderContextTiersWithFallback(free, "", fallback)
	freeTier, _, _ := SelectProviderContextTier(freeCfg, 10000, "", false)
	if freeTier.Rates.Input != "0" || freeTier.Rates.Output != "0" {
		t.Fatalf("explicit free provider rates were overwritten: %+v", freeTier.Rates)
	}
}

func TestSupplierCacheWriteDurationInheritsResolvedGenericRate(t *testing.T) {
	doc := `{"currency":"USD","unit":"per_million_tokens","tiers":[{"service_tier":"standard","input_length_label":"<=100000","input":2,"output":8},{"service_tier":"standard","input_length_label":">100000","input":3,"output":12}]}`
	metadata := map[string]string{SupplierPricingTiersKey: doc}
	cfg, _ := ParseProviderContextTiers(metadata, "")
	if cfg == nil || len(cfg.Tiers) != 2 {
		t.Fatalf("expected supplier tiers, got %+v", cfg)
	}
	for i, want := range []string{"2", "3"} {
		tier := cfg.Tiers[i]
		if tier.Rates.CacheWrite != want || tier.Rates.CacheWrite5m != want || tier.Rates.CacheWrite1h != want {
			t.Fatalf("tier %d did not inherit resolved cache-write rate %q: %+v", i, want, tier.Rates)
		}
	}
	explicit := map[string]string{
		SupplierPricingTiersKey: `{"currency":"USD","unit":"per_million_tokens","tiers":[{"service_tier":"standard","input_length_label":"<=100000","input":2,"cache_write":0,"output":8}]}`,
	}
	zeroCfg, _ := ParseProviderContextTiers(explicit, "")
	if zeroCfg == nil || zeroCfg.Tiers[0].Rates.CacheWrite != "0" || zeroCfg.Tiers[0].Rates.CacheWrite5m != "0" || zeroCfg.Tiers[0].Rates.CacheWrite1h != "0" {
		t.Fatalf("explicit zero cache-write rate lost: %+v", zeroCfg)
	}
}
