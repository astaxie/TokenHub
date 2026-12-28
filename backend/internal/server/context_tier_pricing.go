package server

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"tokenhub/backend/internal/metering"
)

const (
	contextTierEnabledKey       = "context_tier_pricing_enabled"
	contextTierPricesKey        = "context_tier_prices_usd"
	contextTierUnverifiedReason = metering.UnverifiedTierReason
	contextTierInvalidReason    = "context_tier_config_invalid"
)

type contextTier = metering.ContextTier
type contextTierConfig = metering.ContextTierConfig

func parseContextTierConfig(metadata map[string]string) (*contextTierConfig, error) {
	if strings.TrimSpace(metadata[contextTierEnabledKey]) != "true" {
		return nil, nil
	}
	raw := strings.TrimSpace(metadata[contextTierPricesKey])
	if raw == "" {
		return nil, fmt.Errorf("%s is required when %s is true", contextTierPricesKey, contextTierEnabledKey)
	}
	cfg, err := metering.ParseContextTiers(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", contextTierPricesKey, err)
	}
	return cfg, nil
}

func validateContextTierConfig(cfg *contextTierConfig) error {
	return metering.ValidateContextTiers(cfg)
}

func selectContextTier(cfg *contextTierConfig, contextTokens int64, unverified bool) (contextTier, string, string) {
	return metering.SelectContextTier(cfg, contextTokens, unverified)
}

func contextTierUsageUnverified(usage Usage, contextTokens int64) bool {
	if usage.MeteringInvalid {
		return true
	}
	// A chat completion cannot consume output tokens with zero prompt tokens.
	// The admission-side input estimate proves there was real input, so an
	// upstream that omitted prompt_tokens must not land in the cheapest tier.
	return contextTokens == 0 && usage.CompletionTokens > 0 && usage.EstimatedInputTokens > 0
}

func resolvedContextTierRates(rates metering.Rates, cfg *contextTierConfig, contextTokens int64, unverified bool) (metering.Rates, string, string) {
	return metering.ContextTierRates(rates, cfg, contextTokens, unverified)
}

func withInputEstimate(usage Usage, call CallContext) Usage {
	if usage.EstimatedInputTokens == 0 {
		usage.EstimatedInputTokens = call.EstimatedInputTokens
	}
	return usage
}

func firstOptionalInt64(values []int64) int64 {
	if len(values) > 0 {
		return values[0]
	}
	return 0
}

func stripContextTierMetadata(metadata map[string]string) map[string]string {
	if len(metadata) == 0 {
		return metadata
	}
	result := make(map[string]string, len(metadata))
	for key, value := range metadata {
		if key == contextTierEnabledKey || key == contextTierPricesKey {
			continue
		}
		result[key] = value
	}
	return result
}

func validateContextTierPricingMetadata(metadata map[string]string) error {
	if strings.TrimSpace(metadata[contextTierEnabledKey]) != "true" {
		return nil
	}
	if metadata[modelPricingModeKey] == "provider" {
		return NewHTTPError(400, "invalid_context_tier_pricing", "context tier pricing requires pricing_mode=custom")
	}
	if _, err := parseContextTierConfig(metadata); err != nil {
		return NewHTTPError(400, "invalid_context_tier_pricing", err.Error())
	}
	return nil
}

// resolvePricedModel composes time-window pricing with context tier overrides.
func resolvePricedModel(model Model, usage Usage, at time.Time) (Model, string) {
	model = modelPriceAt(model, at)
	if model.Metadata[modelPricingModeKey] == "provider" {
		return model, ""
	}
	model, tier, _ := applyContextTiers(model, usage)
	return model, tier
}

// applyContextTiers overrides the six resolved model rates with the selected
// tier's absolute rates. It runs after modelPriceAt so time windows and tiers
// compose deterministically, and it is pure so repeated priceUsageAt calls
// cannot double-charge.
func applyContextTiers(model Model, usage Usage) (Model, string, string) {
	cfg, err := parseContextTierConfig(model.Metadata)
	if err != nil {
		return model, "", contextTierInvalidReason
	}
	if cfg == nil {
		return model, "", ""
	}
	tokens := usage.PromptTokens
	tier, name, reason := selectContextTier(cfg, tokens, contextTierUsageUnverified(usage, tokens))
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
	model.Metadata = withConfiguredCacheReadPrice(model.Metadata, true)
	model.CacheWritePriceConfigured = true
	model.CacheWrite5mPriceConfigured = true
	model.CacheWrite1hPriceConfigured = true
	return model, name, reason
}

// estimateRequestInputTokens produces an admission-side heuristic lower bound
// used only to detect missing upstream prompt_tokens. It never computes charges.
func estimateRequestInputTokens(payload any) int64 {
	switch request := payload.(type) {
	case ChatCompletionRequest:
		input := saturatingAddNonNegative(estimateChatMessagesTokens(request.Messages), estimateJSONTokens(request.Tools))
		input = saturatingAddNonNegative(input, estimateJSONTokens(request.ToolChoice))
		return saturatingAddNonNegative(input, estimateJSONTokens(request.ResponseFormat))
	case ResponsesRequest:
		input := EstimateTextTokens(strings.TrimSpace(request.Instructions + "\n" + ResponsesInputText(request.Input)))
		input = saturatingAddNonNegative(input, estimateRawJSONTokens(request.raw["tools"]))
		return saturatingAddNonNegative(input, estimateRawJSONTokens(request.raw["text"]))
	case SystemOneRequest:
		return systemOneTokenReservation(request)
	case anthropicMessagesRequest:
		return estimateAnthropicInputTokens(request.Raw)
	case EmbeddingsRequest:
		return embeddingTokenReservation(request.Input)
	case map[string]json.RawMessage:
		input := saturatingAddNonNegative(estimateRawJSONTokens(request["input"]), estimateRawJSONTokens(request["tools"]))
		input = saturatingAddNonNegative(input, estimateRawJSONTokens(request["text"]))
		if instructions := request["instructions"]; len(instructions) > 0 {
			input = saturatingAddNonNegative(input, estimateJSONTokens(instructions))
		}
		for _, key := range []string{"system", "messages", "tool_choice"} {
			input = saturatingAddNonNegative(input, estimateRawJSONTokens(request[key]))
		}
		return input
	default:
		return estimateJSONTokens(payload)
	}
}
