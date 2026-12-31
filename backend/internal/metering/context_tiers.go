package metering

import (
	"encoding/json"
	"fmt"
)

const MaxContextTiers = 32
const UnverifiedTierReason = "usage_unverified_tier_fallback"

// ContextTier defines absolute USD/1M rates for one prompt-token interval
// (previous_up_to, up_to_tokens]. UpToTokens == 0 marks an unbounded final tier.
// All six rates are required so float64 settlement and big.Rat shadow evidence
// resolve to the same prices without deriving cache rates from input.
type ContextTier struct {
	Name       string `json:"name,omitempty"`
	UpToTokens int64  `json:"up_to_tokens"`
	Rates      Rates  `json:"rates"`
}

type ContextTierConfig struct {
	Tiers []ContextTier `json:"tiers"`
}

func ParseContextTiers(raw string) (*ContextTierConfig, error) {
	var cfg ContextTierConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	if err := ValidateContextTiers(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func ValidateContextTiers(cfg *ContextTierConfig) error {
	if cfg == nil || len(cfg.Tiers) == 0 {
		return fmt.Errorf("context tiers must contain at least one tier")
	}
	if len(cfg.Tiers) > MaxContextTiers {
		return fmt.Errorf("at most %d context tiers are supported", MaxContextTiers)
	}
	for i, tier := range cfg.Tiers {
		if tier.UpToTokens < 0 {
			return fmt.Errorf("tier %d: up_to_tokens must be non-negative", i)
		}
		if i < len(cfg.Tiers)-1 && tier.UpToTokens == 0 {
			return fmt.Errorf("tier %d: only the final tier may be unbounded", i)
		}
		if i > 0 && tier.UpToTokens != 0 && tier.UpToTokens <= cfg.Tiers[i-1].UpToTokens {
			return fmt.Errorf("tier %d: up_to_tokens must be strictly increasing", i)
		}
		if err := tier.Rates.Validate(true); err != nil {
			return fmt.Errorf("tier %d: %w", i, err)
		}
	}
	if cfg.Tiers[len(cfg.Tiers)-1].UpToTokens != 0 {
		return fmt.Errorf("final tier must be unbounded (up_to_tokens = 0)")
	}
	return nil
}

// SelectContextTier resolves the single tier covering contextTokens, or the
// highest tier when usage is unverified (fail-closed). Name is never empty.
func SelectContextTier(cfg *ContextTierConfig, contextTokens int64, unverified bool) (ContextTier, string, string) {
	if cfg == nil || len(cfg.Tiers) == 0 {
		return ContextTier{}, "", ""
	}
	if contextTokens < 0 {
		contextTokens = 0
	}
	index := len(cfg.Tiers) - 1
	if !unverified {
		for i, tier := range cfg.Tiers {
			if tier.UpToTokens == 0 || contextTokens <= tier.UpToTokens {
				index = i
				break
			}
		}
	}
	name := cfg.Tiers[index].Name
	if name == "" {
		name = fmt.Sprintf("tier_%d", index)
	}
	reason := ""
	if unverified {
		reason = UnverifiedTierReason
	}
	return cfg.Tiers[index], name, reason
}

func ContextTierRates(base Rates, cfg *ContextTierConfig, contextTokens int64, unverified bool) (Rates, string, string) {
	if cfg == nil || len(cfg.Tiers) == 0 {
		return base, "", ""
	}
	tier, name, reason := SelectContextTier(cfg, contextTokens, unverified)
	return tier.Rates, name, reason
}
