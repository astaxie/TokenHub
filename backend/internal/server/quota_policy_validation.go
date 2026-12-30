package server

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
)

var quotaIntegerFields = []string{"rate_limit_rpm", "token_limit_tpm", "daily_requests", "monthly_requests", "daily_tokens", "monthly_tokens", "max_concurrency"}
var quotaCostFields = []string{"daily_cost_usd", "monthly_cost_usd"}

func validateQuotaPolicyLimits(fields map[string]any) error {
	for _, key := range quotaIntegerFields {
		value, ok := fields[key]
		if !ok || validNonNegativeInt64(value) {
			continue
		}
		if key == "rate_limit_rpm" || key == "token_limit_tpm" {
			return NewHTTPError(http.StatusBadRequest, "invalid_quota_policy_rate_limit", "Quota policy RPM and TPM limits must be non-negative 64-bit integers")
		}
		return NewHTTPError(http.StatusBadRequest, "invalid_quota_policy_limit", key+" must be a non-negative 64-bit integer")
	}
	for _, key := range quotaCostFields {
		if value, ok := fields[key]; ok && !validQuotaCost(value) {
			return NewHTTPError(http.StatusBadRequest, "invalid_quota_policy_cost", key+" must be a non-negative decimal")
		}
	}
	return nil
}

func validQuotaCost(value any) bool {
	switch v := value.(type) {
	case string:
		// String costs are read as plain decimals by float64Field.
		raw := strings.TrimSpace(v)
		if strings.IndexFunc(raw, func(r rune) bool { return r != '.' && (r < '0' || r > '9') }) >= 0 {
			return false
		}
		n, err := strconv.ParseFloat(raw, 64)
		return err == nil && !math.IsInf(n, 0)
	case json.Number:
		n, err := v.Float64()
		return err == nil && n >= 0 && !math.IsInf(n, 0)
	case float64:
		return v >= 0 && !math.IsInf(v, 0)
	default:
		return validNonNegativeInt64(value)
	}
}

func validNonNegativeInt64(value any) bool {
	switch typed := value.(type) {
	case int:
		return typed >= 0
	case int64:
		return typed >= 0
	case float64:
		return !math.IsNaN(typed) && !math.IsInf(typed, 0) && typed >= 0 && typed < math.Exp2(63) && math.Trunc(typed) == typed
	case json.Number:
		parsed, err := strconv.ParseInt(string(typed), 10, 64)
		return err == nil && parsed >= 0
	case string:
		raw := strings.TrimSpace(typed)
		_, err := strconv.ParseUint(raw, 10, 63)
		return err == nil
	default:
		return false
	}
}
