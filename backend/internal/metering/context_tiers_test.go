package metering

import "testing"

func testTiersJSON() string {
	return `{"tiers":[
		{"name":"standard","up_to_tokens":32000,"rates":{"input":"1","cache_read":"0.1","cache_write":"1.25","cache_write_5m":"1.5","cache_write_1h":"2","output":"4"}},
		{"name":"long","up_to_tokens":128000,"rates":{"input":"2","cache_read":"0.2","cache_write":"2.5","cache_write_5m":"3","cache_write_1h":"4","output":"8"}},
		{"name":"ultra","up_to_tokens":0,"rates":{"input":"4","cache_read":"0.4","cache_write":"5","cache_write_5m":"6","cache_write_1h":"8","output":"16"}}
	]}`
}

func TestSelectContextTierBoundaries(t *testing.T) {
	cfg, err := ParseContextTiers(testTiersJSON())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tokens int64
		want   string
		rate   string
	}{
		{0, "standard", "1"},
		{32000, "standard", "1"},
		{32001, "long", "2"},
		{128000, "long", "2"},
		{128001, "ultra", "4"},
		{1000000, "ultra", "4"},
	} {
		got, name, reason := SelectContextTier(cfg, tc.tokens, false)
		if name != tc.want || got.Rates.Input != tc.rate || reason != "" {
			t.Fatalf("tokens=%d: got name=%q rate=%q reason=%q, want name=%q rate=%q", tc.tokens, name, got.Rates.Input, reason, tc.want, tc.rate)
		}
	}
	_, name, reason := SelectContextTier(cfg, 0, true)
	if name != "ultra" || reason != UnverifiedTierReason {
		t.Fatalf("unverified usage must fall back to highest tier: name=%q reason=%q", name, reason)
	}
}

func TestContextTiersPricingMatchesCharge(t *testing.T) {
	cfg, err := ParseContextTiers(testTiersJSON())
	if err != nil {
		t.Fatal(err)
	}
	base := Rates{Input: "1", CacheRead: "0.1", CacheWrite: "1.25", CacheWrite5m: "1.5", CacheWrite1h: "2", Output: "4"}
	units := Units{Input: 1000, CacheRead: 100, Output: 100}
	low, lowTier, _ := ContextTierRates(base, cfg, 1000, false)
	high, highTier, _ := ContextTierRates(base, cfg, 200000, false)
	if lowTier != "standard" || highTier != "ultra" {
		t.Fatalf("tiers = %q / %q", lowTier, highTier)
	}
	lowCharge, err := Price(low, units, "USD", "")
	if err != nil {
		t.Fatal(err)
	}
	highCharge, err := Price(high, units, "USD", "")
	if err != nil {
		t.Fatal(err)
	}
	if lowCharge.Amount != "0.001410000000" || highCharge.Amount != "0.005640000000" {
		t.Fatalf("charge amounts low=%s high=%s", lowCharge.Amount, highCharge.Amount)
	}
}

func TestValidateContextTiersRejectsInvalidConfig(t *testing.T) {
	cases := []string{
		`{"tiers":[]}`,
		`{"tiers":[{"up_to_tokens":0,"rates":{"input":"1","cache_read":"0.1","cache_write":"1","cache_write_5m":"1","cache_write_1h":"1","output":"1"}},{"up_to_tokens":1000,"rates":{"input":"2","cache_read":"0.2","cache_write":"2","cache_write_5m":"2","cache_write_1h":"2","output":"2"}}]}`,
		`{"tiers":[{"up_to_tokens":1000,"rates":{"input":"1","cache_read":"0.1","cache_write":"1","cache_write_5m":"1","cache_write_1h":"1","output":"1"}},{"up_to_tokens":1000,"rates":{"input":"2","cache_read":"0.2","cache_write":"2","cache_write_5m":"2","cache_write_1h":"2","output":"2"}}]}`,
		`{"tiers":[{"up_to_tokens":2000,"rates":{"input":"1","cache_read":"0.1","cache_write":"1","cache_write_5m":"1","cache_write_1h":"1","output":"1"}},{"up_to_tokens":1000,"rates":{"input":"2","cache_read":"0.2","cache_write":"2","cache_write_5m":"2","cache_write_1h":"2","output":"2"}}]}`,
		`{"tiers":[{"up_to_tokens":1000,"rates":{"input":"-1","cache_read":"0.1","cache_write":"1","cache_write_5m":"1","cache_write_1h":"1","output":"1"}}]}`,
		`{"tiers":[{"up_to_tokens":1000,"rates":{"input":"1","cache_read":"0.1","cache_write":"1","cache_write_5m":"1","cache_write_1h":"1"}}]}`,
		`{"tiers":[{"up_to_tokens":-1,"rates":{"input":"1","cache_read":"0.1","cache_write":"1","cache_write_5m":"1","cache_write_1h":"1","output":"1"}}]}`,
		`{"tiers":[{"up_to_tokens":32000,"rates":{"input":"1","cache_read":"0.1","cache_write":"1","cache_write_5m":"1","cache_write_1h":"1","output":"1"}},{"up_to_tokens":128000,"rates":{"input":"2","cache_read":"0.2","cache_write":"2","cache_write_5m":"2","cache_write_1h":"2","output":"2"}}]}`,
	}
	for i, raw := range cases {
		if _, err := ParseContextTiers(raw); err == nil {
			t.Fatalf("case %d: invalid tier config accepted: %s", i, raw)
		}
	}
}
