package metering

import "testing"

func TestPricePerCallProducesOneLinePerPricedKind(t *testing.T) {
	charge, err := PricePerCall(
		map[string]string{"web_search_call": "0.03"},
		map[string]int64{"web_search_call": 2, "code_interpreter_call": 5},
		"USD", "",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(charge.Lines) != 1 {
		t.Fatalf("lines = %+v, want exactly the priced kind", charge.Lines)
	}
	line := charge.Lines[0]
	if line.Kind != "web_search_call" || line.Units != 2 || line.Rate != "0.03" {
		t.Fatalf("line = %+v", line)
	}
	if charge.Amount != "0.060000000000" || charge.USD != charge.Amount {
		t.Fatalf("amount = %q usd = %q", charge.Amount, charge.USD)
	}
}

func TestPricePerCallRejectsNegativeCounts(t *testing.T) {
	if _, err := PricePerCall(map[string]string{"a": "1"}, map[string]int64{"a": -1}, "USD", ""); err == nil {
		t.Fatal("negative counts must fail")
	}
}

func TestPricePerCallRejectsInvalidRate(t *testing.T) {
	if _, err := PricePerCall(map[string]string{"a": "abc"}, map[string]int64{"a": 1}, "USD", ""); err == nil {
		t.Fatal("invalid rate must fail")
	}
}

func TestMergeChargesSumsAmountsAndAppendsLines(t *testing.T) {
	base, err := Price(Rates{Input: "2", Output: "8"}, Units{Input: 1000, Output: 100}, "USD", "")
	if err != nil {
		t.Fatal(err)
	}
	extra, err := PricePerCall(map[string]string{"web_search_call": "0.03"}, map[string]int64{"web_search_call": 2}, "USD", "")
	if err != nil {
		t.Fatal(err)
	}
	merged, err := MergeCharges(base, extra)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged.Lines) != 3 {
		t.Fatalf("merged lines = %+v", merged.Lines)
	}
	if merged.Amount != "0.062800000000" || merged.USD != merged.Amount {
		t.Fatalf("merged amount = %q usd = %q, want token 0.0028 + calls 0.06", merged.Amount, merged.USD)
	}
}

func TestMergeChargesRejectsMixedCurrencies(t *testing.T) {
	usd := Charge{Currency: "USD", Amount: "1.000000000000"}
	cny := Charge{Currency: "CNY", Amount: "1.000000000000", Lines: []Line{{Kind: "x", Units: 1, Rate: "1", Amount: "1.000000000000"}}}
	if _, err := MergeCharges(usd, cny); err == nil {
		t.Fatal("mixed currencies must fail")
	}
}
