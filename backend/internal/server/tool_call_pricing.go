package server

import (
	"encoding/json"
	"math/big"
	"strings"

	"tokenhub/backend/internal/metering"
)

const (
	// toolCallBillingEnabledKey gates per-call server tool charging. Only the
	// explicit string "true" enables it; anything else keeps token-only pricing.
	toolCallBillingEnabledKey = "tool_call_billing_enabled"
	// toolCallPricesKey holds a JSON map of tool kind to per-call USD price,
	// for example {"web_search_call":"0.03","tool_search":"0.005"}.
	toolCallPricesKey = "tool_call_prices_usd"
)

// parseToolCallPrices decodes the configured per-call price map. Entries with
// invalid decimal prices are dropped so a malformed row can never bill.
func parseToolCallPrices(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parsed := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil
	}
	rates := map[string]string{}
	for kind, price := range parsed {
		kind = strings.TrimSpace(kind)
		if kind == "" {
			continue
		}
		if _, err := metering.Decimal(strings.TrimSpace(price)); err != nil {
			continue
		}
		rates[kind] = strings.TrimSpace(price)
	}
	if len(rates) == 0 {
		return nil
	}
	return rates
}

// toolCallRates returns the effective per-call price map, or nil when the
// per-call billing switch is off.
func toolCallRates(metadata map[string]string) map[string]string {
	if len(metadata) == 0 || metadata[toolCallBillingEnabledKey] != "true" {
		return nil
	}
	return parseToolCallPrices(metadata[toolCallPricesKey])
}

// toolCallSurchargeUSD accumulates count times price per tool kind with exact
// decimal arithmetic. Kinds without a configured price are skipped, never
// billed and never an error.
func toolCallSurchargeUSD(rates map[string]string, counts map[string]int64) float64 {
	if len(rates) == 0 || len(counts) == 0 {
		return 0
	}
	total := new(big.Rat)
	for kind, count := range counts {
		if count <= 0 {
			continue
		}
		rate, ok := rates[kind]
		if !ok {
			continue
		}
		price, err := metering.Decimal(rate)
		if err != nil {
			continue
		}
		total.Add(total, new(big.Rat).Mul(price, new(big.Rat).SetInt64(count)))
	}
	value, _ := total.Float64()
	return value
}

// resetToolCallPricing clears a previously applied per-call surcharge so
// priceUsageAt can rebuild the total from scratch and stack the fee once.
func resetToolCallPricing(usage *Usage) {
	usage.ToolCallCostUSD = 0
	usage.toolCallPricingApplied = false
}

// applyToolCallPricing stacks per-call server tool charges on top of the
// token-based cost. The surcharge is recorded separately for audit. priceUsageAt
// is invoked on both the gateway completion path (finishCall) and the store
// persistence path (GormStore.FinishCall), so this addition must be idempotent
// for the same Usage value. The nonzero cost guard also protects a Usage that
// crossed a JSON boundary where the unexported marker is not preserved.
func applyToolCallPricing(model Model, usage Usage) Usage {
	if usage.toolCallPricingApplied || usage.ToolCallCostUSD > 0 {
		return usage
	}
	usage.toolCallPricingApplied = true
	usage.ToolCallCostUSD = toolCallSurchargeUSD(toolCallRates(model.Metadata), usage.ToolCalls)
	usage.CostUSD += usage.ToolCallCostUSD
	return usage
}
