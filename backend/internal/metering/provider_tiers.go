package metering

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	SupplierPricingTiersKey     = "pricing_tiers"
	SupplierReferencePricesKey  = "reference_token_prices"
	SupplierOriginalCurrencyKey = "original_currency"
	SupplierOriginalUnitKey     = "original_unit"
	SupplierTierFeedbackReason  = "supplier_tier_feedback"
	ProviderLocalTierSource     = "local_config"
	ProviderSupplierTierSource  = "supplier_catalog"
	supplierUSDUnit             = "per_million_tokens"
)

var contextTierRateKeys = []string{
	"input", "cache_read", "cache_write", "cache_write_5m", "cache_write_1h", "output",
}

// ParseProviderContextTiers canonicalizes supplier catalog tier metadata into
// the same ContextTierConfig used by exact settlement and shadow evidence.
// Supported catalog shapes include pricing_tiers arrays (prompt_tokens_gt,
// input_tokens_lte/gt, input_length_label, service_tier), pricing_tiers objects
// with currency/unit/tiers, and reference_token_prices.tiers. Non-USD catalogs
// and unsupported units are ignored because procurement costs are settled in
// USD per million tokens.
func ParseProviderContextTiers(metadata map[string]string, serviceTier string) (*ContextTierConfig, string) {
	return ParseProviderContextTiersWithFallback(metadata, serviceTier, nil)
}

// ParseProviderContextTiersWithFallback additionally resolves uncovered token
// intervals from the provider model's configured USD/1M rates. sibling
// original_currency/original_unit metadata is checked for bare tier arrays so
// a non-USD catalog cannot be mistaken for USD rates.
func ParseProviderContextTiersWithFallback(metadata map[string]string, serviceTier string, fallback map[string]float64) (*ContextTierConfig, string) {
	if !supplierMetadataEnvelopeValid(metadata) {
		return nil, ""
	}
	referenceRaw := metadata[SupplierReferencePricesKey]
	if cfg := parseSupplierTiersField(metadata[SupplierPricingTiersKey], referenceRaw, serviceTier, fallback); cfg != nil {
		return cfg, ProviderSupplierTierSource
	}
	if cfg := parseReferencePriceTiers(referenceRaw, serviceTier, fallback); cfg != nil {
		return cfg, ProviderSupplierTierSource
	}
	return nil, ""
}

// SelectProviderContextTier resolves the applicable supplier service group from
// an upstream tier label, then enforces that group's prompt-token bounds with
// fail-closed behavior for missing usage. A service label never bypasses a
// context threshold.
func SelectProviderContextTier(cfg *ContextTierConfig, contextTokens int64, supplierTier string, unverified bool) (ContextTier, string, string) {
	if cfg == nil || len(cfg.Tiers) == 0 {
		return ContextTier{}, "", ""
	}
	if label := strings.TrimSpace(supplierTier); label != "" {
		prefix := strings.ToLower(label) + ":"
		group := &ContextTierConfig{}
		for _, tier := range cfg.Tiers {
			if strings.HasPrefix(strings.ToLower(tier.Name), prefix) {
				group.Tiers = append(group.Tiers, tier)
			}
		}
		if len(group.Tiers) > 0 {
			tier, name, reason := SelectContextTier(group, contextTokens, unverified)
			if reason == "" {
				reason = SupplierTierFeedbackReason
			}
			return tier, name, reason
		}
	}
	return SelectContextTier(cfg, contextTokens, unverified)
}

func supplierCurrencyUnitValid(currency, unit string) bool {
	if currency = strings.TrimSpace(currency); currency != "" && !strings.EqualFold(currency, "USD") {
		return false
	}
	if unit = strings.TrimSpace(unit); unit != "" && !strings.EqualFold(unit, supplierUSDUnit) {
		return false
	}
	return true
}

func supplierMetadataEnvelopeValid(metadata map[string]string) bool {
	return supplierCurrencyUnitValid(metadata[SupplierOriginalCurrencyKey], metadata[SupplierOriginalUnitKey])
}

func supplierEnvelopeValid(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw[0] != '{' {
		return true
	}
	var envelope struct {
		Currency string `json:"currency"`
		Unit     string `json:"unit"`
	}
	if json.Unmarshal([]byte(raw), &envelope) != nil {
		return false
	}
	return supplierCurrencyUnitValid(envelope.Currency, envelope.Unit)
}

func supplierEnvelopeTiers(raw string) ([]json.RawMessage, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || !supplierEnvelopeValid(raw) {
		return nil, false
	}
	var envelope struct {
		Tiers []json.RawMessage `json:"tiers"`
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err == nil {
		return envelope.Tiers, true
	}
	var entries []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, false
	}
	return entries, true
}

func parseSupplierTiersField(raw, referenceRaw, serviceTier string, fallback map[string]float64) *ContextTierConfig {
	entries, ok := supplierEnvelopeTiers(raw)
	if !ok || len(entries) == 0 {
		return nil
	}
	return buildSupplierTierConfig(entries, supplierMergeRates(supplierRatesFromJSON(referenceRaw), fallback), serviceTier)
}

func parseReferencePriceTiers(raw, serviceTier string, fallback map[string]float64) *ContextTierConfig {
	entries, ok := supplierEnvelopeTiers(raw)
	if !ok || len(entries) == 0 {
		return nil
	}
	return buildSupplierTierConfig(entries, supplierMergeRates(supplierRatesFromJSON(raw), fallback), serviceTier)
}

type supplierTierEntry struct {
	ServiceTier string
	Name        string
	Lower       int64
	Upper       int64
	Rates       map[string]float64
}

func supplierRatesFromJSON(raw string) map[string]float64 {
	result := make(map[string]float64)
	raw = strings.TrimSpace(raw)
	if raw == "" || !supplierEnvelopeValid(raw) {
		return result
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return result
	}
	for _, key := range contextTierRateKeys {
		message, ok := doc[key]
		if !ok {
			continue
		}
		var value float64
		if json.Unmarshal(message, &value) != nil || value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		result[key] = value
	}
	return result
}

func buildSupplierTierConfig(entries []json.RawMessage, base map[string]float64, serviceTier string) *ContextTierConfig {
	var parsed []supplierTierEntry
	for _, raw := range entries {
		var doc map[string]json.RawMessage
		if json.Unmarshal(raw, &doc) != nil || len(doc) == 0 {
			continue
		}
		entry := supplierTierEntry{
			ServiceTier: stringFromRawJSON(doc["service_tier"]),
			Lower:       optionalIntJSON(doc, "prompt_tokens_gt", "input_tokens_gt"),
			Upper:       optionalIntJSON(doc, "input_tokens_lte", "up_to_tokens"),
			Rates:       supplierRatesFromJSON(string(raw)),
		}
		if label := stringFromRawJSON(doc["input_length_label"]); label != "" {
			entry.Name = label
			if lower, upper, ok := parseSupplierTierLabel(label); ok {
				if entry.Lower == 0 {
					entry.Lower = lower
				}
				if entry.Upper == 0 {
					entry.Upper = upper
				}
			}
		}
		if tier := doc["tier"]; len(tier) > 0 {
			var meta map[string]json.RawMessage
			if json.Unmarshal(tier, &meta) == nil {
				if size := optionalIntJSON(meta, "size"); size > 0 && entry.Lower == 0 {
					entry.Lower = size
				}
			}
		}
		if entry.Name == "" {
			entry.Name = entry.ServiceTier
		}
		parsed = append(parsed, entry)
	}
	if len(parsed) == 0 {
		return nil
	}
	groups := make(map[string][]supplierTierEntry)
	var order []string
	for _, entry := range parsed {
		key := entry.ServiceTier
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], entry)
	}
	selected := ""
	if serviceTier != "" {
		for _, key := range order {
			if strings.EqualFold(key, serviceTier) {
				selected = key
				break
			}
		}
	}
	if selected == "" {
		for _, key := range order {
			if strings.EqualFold(key, "standard") {
				selected = key
				break
			}
		}
	}
	if selected == "" {
		selected = order[0]
	}
	return parseSupplierTierGroup(groups[selected], base, selected)
}

func parseSupplierTierGroup(entries []supplierTierEntry, base map[string]float64, serviceTier string) *ContextTierConfig {
	usable := make([]supplierTierEntry, 0, len(entries))
	for _, entry := range entries {
		if len(entry.Rates) == 0 && len(base) == 0 {
			continue
		}
		usable = append(usable, entry)
	}
	if len(usable) == 0 {
		return nil
	}
	sort.SliceStable(usable, func(i, j int) bool {
		return supplierTierSortKey(usable[i]) < supplierTierSortKey(usable[j])
	})
	var tiers []ContextTier
	addTier := func(upper int64, rates map[string]float64, name string) {
		resolved := make(map[string]float64, len(contextTierRateKeys))
		for _, key := range contextTierRateKeys {
			if value, ok := rates[key]; ok {
				resolved[key] = value
				continue
			}
			switch key {
			case "cache_write":
				resolved[key] = resolved["input"]
			case "cache_write_5m", "cache_write_1h":
				resolved[key] = resolved["cache_write"]
			}
		}
		decimal := Rates{}
		for _, key := range contextTierRateKeys {
			text := formatSupplierRate(resolved[key])
			switch key {
			case "input":
				decimal.Input = text
			case "cache_read":
				decimal.CacheRead = text
			case "cache_write":
				decimal.CacheWrite = text
			case "cache_write_5m":
				decimal.CacheWrite5m = text
			case "cache_write_1h":
				decimal.CacheWrite1h = text
			case "output":
				decimal.Output = text
			}
		}
		if serviceTier != "" {
			name = serviceTier + ":" + name
		}
		if name == "" {
			name = fmt.Sprintf("tier_%d", len(tiers))
		}
		tiers = append(tiers, ContextTier{Name: name, UpToTokens: upper, Rates: decimal})
	}
	baseRates := supplierMergeRates(base, nil)
	if len(usable) > 0 && usable[0].Lower > 0 && len(baseRates) > 0 {
		addTier(usable[0].Lower, baseRates, "standard")
	}
	last := &usable[len(usable)-1]
	if last.Upper > 0 {
		last.Upper = 0
	}
	for _, entry := range usable {
		addTier(entry.Upper, supplierMergeRates(entry.Rates, base), entry.Name)
	}
	if len(tiers) == 0 {
		return nil
	}
	cfg := &ContextTierConfig{Tiers: tiers}
	if ValidateContextTiers(cfg) != nil {
		return nil
	}
	return cfg
}

func supplierMergeRates(override, base map[string]float64) map[string]float64 {
	result := make(map[string]float64, len(contextTierRateKeys))
	for _, key := range contextTierRateKeys {
		if value, ok := override[key]; ok {
			result[key] = value
		} else if value, ok := base[key]; ok {
			result[key] = value
		}
	}
	return result
}

func supplierTierSortKey(entry supplierTierEntry) int64 {
	if entry.Upper > 0 {
		return entry.Upper
	}
	if entry.Lower > 0 {
		return entry.Lower
	}
	return math.MaxInt64
}

func formatSupplierRate(value float64) string {
	if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	text := strconv.FormatFloat(value, 'f', 12, 64)
	text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	if text == "" {
		return "0"
	}
	return text
}

func parseSupplierTierLabel(label string) (int64, int64, bool) {
	label = strings.TrimSpace(label)
	multiplier := int64(1)
	lowerLabel, upperLabel := "", ""
	switch {
	case strings.HasPrefix(label, "<="):
		upperLabel = strings.TrimSpace(strings.TrimPrefix(label, "<="))
	case strings.HasPrefix(label, ">"):
		lowerLabel = strings.TrimSpace(strings.TrimPrefix(label, ">"))
	default:
		return 0, 0, false
	}
	unit := strings.ToLower(upperLabel + lowerLabel)
	if strings.HasSuffix(unit, "m") {
		multiplier = 1_000_000
	} else if strings.HasSuffix(unit, "k") {
		multiplier = 1_000
	}
	digits := strings.TrimSuffix(strings.TrimSuffix(upperLabel+lowerLabel, "m"), "M")
	digits = strings.TrimSuffix(strings.TrimSuffix(digits, "k"), "K")
	value, err := strconv.ParseFloat(strings.TrimSpace(digits), 64)
	if err != nil || value <= 0 {
		return 0, 0, false
	}
	tokens := int64(math.Round(value * float64(multiplier)))
	if upperLabel != "" {
		return 0, tokens, true
	}
	return tokens, 0, true
}

func optionalIntJSON(doc map[string]json.RawMessage, keys ...string) int64 {
	for _, key := range keys {
		message, ok := doc[key]
		if !ok {
			continue
		}
		var value float64
		if json.Unmarshal(message, &value) == nil && value > 0 && !math.IsNaN(value) && !math.IsInf(value, 0) {
			return int64(math.Round(value))
		}
	}
	return 0
}

func stringFromRawJSON(message json.RawMessage) string {
	if len(message) == 0 {
		return ""
	}
	var value string
	if json.Unmarshal(message, &value) != nil {
		return ""
	}
	return value
}
