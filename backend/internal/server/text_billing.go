package server

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode"

	"tokenhub/backend/internal/metering"
)

// Speech synthesis vendors commonly price the request text instead of the
// returned audio, and they never report that count upstream. The gateway
// therefore measures the text it sends and prices that evidence natively.
const (
	textPriceKey        = "text_price_usd"
	textPriceQuantumKey = "text_price_quantum"
	textPriceUnitKey    = "text_price_unit"
	textPriceMetricKey  = "text_price_metric"

	textMetricCodepoint = "codepoint"
	textMetricCJKDouble = "cjk_double"
	textMetricUTF8Bytes = "utf8_bytes"
)

// TextUsageEvidence stores only the measured count, never the request text.
// Nil Quantity means the input could not be measured, not measured zero.
type TextUsageEvidence struct {
	Quantity    *int64 `json:"quantity,omitempty"`
	Unit        string `json:"unit"`
	Metric      string `json:"metric,omitempty"`
	Source      string `json:"source"`
	Unconfirmed bool   `json:"unconfirmed,omitempty"`
}

func validateTextPriceMetadata(metadata map[string]string) error {
	if metadata[textPriceUnitKey] == "" && metadata[textPriceKey] == "" && metadata[textPriceMetricKey] == "" {
		return nil
	}
	if metadata[textPriceUnitKey] != "character" {
		return NewHTTPError(400, "invalid_text_price", "text_price_unit must be character")
	}
	if _, err := metering.Decimal(metadata[textPriceKey]); err != nil {
		return NewHTTPError(400, "invalid_text_price", "text_price_usd must be a non-negative decimal")
	}
	if quantum := metadata[textPriceQuantumKey]; quantum != "" {
		if value, err := strconv.ParseInt(quantum, 10, 64); err != nil || value <= 0 {
			return NewHTTPError(400, "invalid_text_price", "text_price_quantum must be a positive integer")
		}
	}
	if _, ok := textPriceMetric(metadata); !ok {
		return NewHTTPError(400, "invalid_text_price", "text_price_metric must be codepoint, cjk_double, or utf8_bytes")
	}
	return nil
}

// textPriceMetric reports whether a model bills text length and which counting
// rule applies. It returns false when the model does not declare text pricing.
func textPriceMetric(metadata map[string]string) (string, bool) {
	if metadata[textPriceUnitKey] != "character" {
		return "", false
	}
	switch metric := metadata[textPriceMetricKey]; metric {
	case "":
		return textMetricCodepoint, true
	case textMetricCodepoint, textMetricCJKDouble, textMetricUTF8Bytes:
		return metric, true
	default:
		return "", false
	}
}

func textPriceQuantum(metadata map[string]string) int64 {
	value, err := strconv.ParseInt(metadata[textPriceQuantumKey], 10, 64)
	if err != nil || value <= 0 {
		return 1
	}
	return value
}

// countBillableText applies the vendor's counting rule. cjk_double matches
// MiniMax's published rule that one CJK character counts as two characters.
func countBillableText(text, metric string) int64 {
	switch metric {
	case textMetricUTF8Bytes:
		return int64(len(text))
	case textMetricCJKDouble:
		var count int64
		for _, r := range text {
			if billableCJK(r) {
				count += 2
			} else {
				count++
			}
		}
		return count
	default:
		return int64(len([]rune(text)))
	}
}

func billableCJK(r rune) bool {
	switch {
	case unicode.Is(unicode.Han, r),
		unicode.Is(unicode.Hiragana, r),
		unicode.Is(unicode.Katakana, r),
		unicode.Is(unicode.Hangul, r):
		return true
	default:
		return false
	}
}

// captureTextEvidence measures the `input` field that will be sent upstream.
// An empty metric means the request is not text-billed.
func captureTextEvidence(fields map[string]json.RawMessage, metric string) *TextUsageEvidence {
	if metric == "" {
		return nil
	}
	var text *string
	if raw, ok := fields["input"]; !ok || json.Unmarshal(raw, &text) != nil || text == nil {
		return &TextUsageEvidence{Unit: "character", Metric: metric, Source: "unreported"}
	}
	quantity := countBillableText(*text, metric)
	return &TextUsageEvidence{Quantity: &quantity, Unit: "character", Metric: metric, Source: "request"}
}

func textUsageBillable(usage Usage) bool {
	e := usage.TextEvidence
	return e != nil && e.Unit == "character"
}

func textUsageMeasured(usage Usage) bool {
	return textUsageBillable(usage) && usage.TextEvidence.Quantity != nil ||
		usage.providerTextEvidence != nil && usage.providerTextEvidence.Quantity != nil
}

// attributeTextUsage attaches the measured count and prices it against the
// public model. Failure to measure must not become a zero charge.
func (s *Server) attributeTextUsage(call CallContext, evidence *TextUsageEvidence, usage Usage) Usage {
	if evidence == nil {
		return usage
	}
	usage.TextEvidence = evidence
	usage = priceUsageAt(call.Model, usage, call.StartedAt)
	return usage
}

func priceTextEvidence(evidence *TextUsageEvidence, rate, quantum string) (metering.Charge, error) {
	if evidence == nil || evidence.Quantity == nil || *evidence.Quantity < 0 {
		return metering.Charge{}, errTextQuantityUnreported
	}
	if evidence.Unconfirmed {
		return metering.Charge{}, errTextSubmissionUnconfirmed
	}
	// The model metadata rate is always in USD, even on a non-USD token card.
	return metering.PriceTextCharacters(*evidence.Quantity, textPriceQuantum(map[string]string{textPriceQuantumKey: quantum}), rate, "USD", "")
}

func nativeTextCost(model Model, usage Usage) (float64, bool) {
	charge, err := priceTextEvidence(usage.TextEvidence, model.Metadata[textPriceKey], model.Metadata[textPriceQuantumKey])
	if err != nil {
		return 0, false
	}
	amount, err := strconv.ParseFloat(charge.USD, 64)
	return amount, err == nil
}

func shadowTextPrice(result meteringShadowCharge, usage Usage, price *meteringPriceSnapshot) meteringShadowCharge {
	evidence := result.TextEvidence
	result.Units, _ = meteringUnits(usage)
	if usage.MeteringRaw != nil {
		result.Units = *usage.MeteringRaw
	}
	if evidence == nil || evidence.Quantity == nil {
		result.Reason = "usage_presence_unknown"
		return result
	}
	result.UsageSource = evidence.Source
	if price == nil {
		result.Reason = "missing_price"
		return result
	}
	charge, err := priceTextEvidence(evidence, price.TextPrice, price.TextPriceQuantum)
	if err == errTextSubmissionUnconfirmed {
		result.Reason = "possibly_sent"
		return result
	}
	if err != nil {
		result.Reason = "native_unit_price_required"
		return result
	}
	result.Charge = &charge
	result.Status = "estimated"
	if usage.MeteringInvalid {
		result.Reason = "auxiliary_token_usage_invalid"
	}
	return result
}

func priceTextUsage(model Model, usage Usage) (Usage, bool) {
	if !textUsageBillable(usage) {
		return usage, false
	}
	usage.CostUSD, usage.InputCostUSD, usage.OutputCostUSD = 0, 0, 0
	usage.CacheReadCostUSD, usage.CacheWriteCostUSD = 0, 0
	if cost, known := nativeTextCost(model, usage); known {
		usage.InputCostUSD, usage.CostUSD = cost, cost
	}
	return usage, true
}

var (
	errTextQuantityUnreported    = &textPricingError{"text quantity unreported"}
	errTextSubmissionUnconfirmed = &textPricingError{"text submission unconfirmed"}
)

type textPricingError struct{ message string }

func (e *textPricingError) Error() string { return strings.TrimSpace(e.message) }

// applyNativePriceMetadata carries native (non-token) price keys from the model
// into a rate-card snapshot, so a card-based price keeps the same unit rates.
func applyNativePriceMetadata(price *meteringPriceSnapshot, model Model) {
	price.AudioPricePerSecond = model.Metadata[audioSecondPriceKey]
	price.SearchUnitPrice = model.Metadata[retrievalSearchUnitPriceKey]
	price.TextPrice = model.Metadata[textPriceKey]
	price.TextPriceQuantum = model.Metadata[textPriceQuantumKey]
	// A published rate card owns tool-call pricing whenever it configures one,
	// including an explicitly disabled card with rates. Only fall back to the
	// model metadata when the card has no per-call settings, so admission and
	// preview snapshots agree on the same published price.
	if !price.ToolCallEnabled && len(price.ToolCallRates) == 0 {
		price.ToolCallEnabled = model.Metadata[toolCallBillingEnabledKey] == "true"
		price.ToolCallRates = parseToolCallPrices(model.Metadata[toolCallPricesKey])
	}
	price.Modality = model.Modality
}
