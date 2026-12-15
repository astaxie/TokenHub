package metering

import "testing"

func TestNativeSearchUnitsAreNotTokenRates(t *testing.T) {
	charge, err := PriceNative("search_unit", 2, "0.002", "USD", "")
	if err != nil || charge.USD != "0.004000000000" || charge.Lines[0].Kind != "search_unit" {
		t.Fatalf("charge=%+v err=%v", charge, err)
	}
	for _, quantity := range []int64{0, 1} {
		if _, err := PriceNative("search_unit", quantity, "", "USD", ""); err == nil {
			t.Fatal("missing rate treated as free")
		}
	}
	if _, err := PriceNative("search_unit", -1, "1", "USD", ""); err == nil {
		t.Fatal("negative quantity accepted")
	}
}

func TestPriceTextCharactersUsesVendorQuantum(t *testing.T) {
	// MiniMax speech-2.8-hd: CNY 3.50 per 10,000 characters.
	charge, err := PriceTextCharacters(25000, 10000, "3.5", "CNY", "0.14")
	if err != nil {
		t.Fatal(err)
	}
	if charge.Amount != "8.750000000000" || charge.USD != "1.225000000000" {
		t.Fatalf("unexpected charge: %+v", charge)
	}
	if len(charge.Lines) != 1 || charge.Lines[0].Kind != "character" || charge.Lines[0].Units != 25000 || charge.Lines[0].Quantity != "25000" {
		t.Fatalf("unexpected line: %+v", charge.Lines)
	}

	perCharacter, err := PriceTextCharacters(25000, 1, "0.00035", "USD", "")
	if err != nil || perCharacter.USD != "8.750000000000" {
		t.Fatalf("per-character rate disagreed with quantum rate: %+v err=%v", perCharacter, err)
	}
	if _, err := PriceTextCharacters(1, 0, "1", "USD", ""); err == nil {
		t.Fatal("zero quantum accepted")
	}
	if _, err := PriceTextCharacters(-1, 10000, "1", "USD", ""); err == nil {
		t.Fatal("negative quantity accepted")
	}
	if _, err := PriceTextCharacters(1, 10000, "", "USD", ""); err == nil {
		t.Fatal("missing rate treated as free")
	}
}
