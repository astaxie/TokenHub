package server

import (
	"strconv"

	"tokenhub/backend/internal/metering"
)

func parseSupplierContextTiers(metadata map[string]string, serviceTier string) (*contextTierConfig, string) {
	return metering.ParseProviderContextTiers(metadata, serviceTier)
}

func parseProviderContextTiers(metadata map[string]string, serviceTier string) (*contextTierConfig, string) {
	if cfg, source := metering.ParseProviderContextTiers(metadata, serviceTier); cfg != nil {
		return cfg, source
	}
	cfg, err := parseContextTierConfig(metadata)
	if err != nil || cfg == nil {
		return nil, ""
	}
	return cfg, metering.ProviderLocalTierSource
}

func selectProviderContextTier(cfg *contextTierConfig, usage Usage, contextTokens int64) (contextTier, string, string) {
	return metering.SelectProviderContextTier(cfg, contextTokens, usage.SupplierTier, contextTierUsageUnverified(usage, contextTokens))
}

// applyProviderContextTiers prefers supplier catalog tiers for procurement
// cost and falls back to TokenHub's own provider-model tier configuration.
func applyProviderContextTiers(model ProviderModel, usage Usage) (ProviderModel, string) {
	cfg, _ := parseProviderContextTiers(model.Metadata, usage.SupplierTier)
	if cfg == nil {
		return model, ""
	}
	tier, name, _ := selectProviderContextTier(cfg, usage, usage.PromptTokens)
	parse := func(value string) float64 {
		parsed, _ := strconv.ParseFloat(value, 64)
		return parsed
	}
	model.InputPriceUSDPer1M = parse(tier.Rates.Input)
	model.CacheReadPriceUSDPer1M = parse(tier.Rates.CacheRead)
	model.CacheWritePriceUSDPer1M = parse(tier.Rates.CacheWrite)
	model.CacheWrite5mPriceUSDPer1M = parse(tier.Rates.CacheWrite5m)
	model.CacheWrite1hPriceUSDPer1M = parse(tier.Rates.CacheWrite1h)
	model.OutputPriceUSDPer1M = parse(tier.Rates.Output)
	model.CacheWritePriceConfigured = true
	model.CacheWrite5mPriceConfigured = true
	model.CacheWrite1hPriceConfigured = true
	return model, name
}
