package metering

import (
	"fmt"
	"math/big"
	"sort"
)

// PricePerCall prices named per-call units (upstream server-side tool
// invocations) at per-unit decimal rates, one line per kind. Kinds without a
// configured rate are skipped: they are never billed and never an error.
func PricePerCall(rates map[string]string, counts map[string]int64, currency, fx string) (Charge, error) {
	result := Charge{Currency: currency, ExchangeRate: fx, Lines: []Line{}}
	if !currencyPattern.MatchString(currency) {
		return result, fmt.Errorf("currency must be a three-letter uppercase code")
	}
	kinds := make([]string, 0, len(counts))
	for kind, count := range counts {
		if count < 0 {
			return result, fmt.Errorf("%s units must be non-negative", kind)
		}
		if _, ok := rates[kind]; ok && count > 0 {
			kinds = append(kinds, kind)
		}
	}
	sort.Strings(kinds)
	total := new(big.Rat)
	for _, kind := range kinds {
		rate, err := Decimal(rates[kind])
		if err != nil {
			return result, fmt.Errorf("%s price missing or invalid", kind)
		}
		amount := new(big.Rat).Mul(rate, new(big.Rat).SetInt64(counts[kind]))
		total.Add(total, amount)
		result.Lines = append(result.Lines, Line{Kind: kind, Units: counts[kind], Rate: rates[kind], Amount: round(amount, false)})
	}
	result.Amount = round(total, false)
	if currency == "USD" {
		result.USD = result.Amount
		result.ExchangeRate = "1"
	} else if fx != "" {
		rate, err := Decimal(fx)
		if err != nil || rate.Sign() <= 0 {
			return Charge{}, fmt.Errorf("exchange rate must be positive")
		}
		result.USD = round(new(big.Rat).Mul(total, rate), false)
	}
	return result, nil
}

// MergeCharges appends the lines of extra into base and sums both amounts.
// The charges must share a currency; either side may carry no USD figure.
func MergeCharges(base, extra Charge) (Charge, error) {
	if len(extra.Lines) == 0 {
		return base, nil
	}
	if base.Currency != extra.Currency {
		return base, fmt.Errorf("cannot merge charges in different currencies")
	}
	amount, err := sumDecimalStrings(base.Amount, extra.Amount)
	if err != nil {
		return base, err
	}
	base.Lines = append(base.Lines, extra.Lines...)
	base.Amount = amount
	if base.USD != "" || extra.USD != "" {
		usd, err := sumDecimalStrings(base.USD, extra.USD)
		if err != nil {
			return base, err
		}
		base.USD = usd
	}
	return base, nil
}

func sumDecimalStrings(values ...string) (string, error) {
	total := new(big.Rat)
	for _, value := range values {
		if value == "" {
			continue
		}
		parsed, err := Decimal(value)
		if err != nil {
			return "", err
		}
		total.Add(total, parsed)
	}
	return round(total, false), nil
}
