package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

type usageDailyRollup struct {
	BucketDay                string  `gorm:"column:bucket_day"`
	Timezone                 string  `gorm:"column:timezone"`
	Dimension                string  `gorm:"column:dimension"`
	ProjectID                string  `gorm:"column:project_id"`
	ModelName                string  `gorm:"column:model_name"`
	AttributedUserID         string  `gorm:"column:attributed_user_id"`
	ProviderID               string  `gorm:"column:provider_id"`
	ProviderResourceID       string  `gorm:"column:provider_resource_id"`
	APIKeyID                 string  `gorm:"column:api_key_id"`
	UsageRecordCount         int64   `gorm:"column:usage_record_count"`
	InputTokens              int64   `gorm:"column:input_tokens"`
	CachedInputTokens        int64   `gorm:"column:cached_input_tokens"`
	CacheWriteTokens         int64   `gorm:"column:cache_write_tokens"`
	CacheWrite5mTokens       int64   `gorm:"column:cache_write5m_tokens"`
	CacheWrite1hTokens       int64   `gorm:"column:cache_write1h_tokens"`
	InputAudioTokens         int64   `gorm:"column:input_audio_tokens"`
	OutputTokens             int64   `gorm:"column:output_tokens"`
	ReasoningTokens          int64   `gorm:"column:reasoning_tokens"`
	OutputAudioTokens        int64   `gorm:"column:output_audio_tokens"`
	AcceptedPredictionTokens int64   `gorm:"column:accepted_prediction_tokens"`
	RejectedPredictionTokens int64   `gorm:"column:rejected_prediction_tokens"`
	TotalTokens              int64   `gorm:"column:total_tokens"`
	InputCostUSD             float64 `gorm:"column:input_cost_usd"`
	CacheReadCostUSD         float64 `gorm:"column:cache_read_cost_usd"`
	CacheWriteCostUSD        float64 `gorm:"column:cache_write_cost_usd"`
	OutputCostUSD            float64 `gorm:"column:output_cost_usd"`
	EstimatedCostUSD         float64 `gorm:"column:estimated_cost_usd"`
	ProviderCostUSD          float64 `gorm:"column:provider_cost_usd"`
}

type requestDailyRollup struct {
	BucketDay    string `gorm:"column:bucket_day"`
	Timezone     string `gorm:"column:timezone"`
	RequestCount int64  `gorm:"column:request_count"`
	SuccessCount int64  `gorm:"column:success_count"`
	ErrorCount   int64  `gorm:"column:error_count"`
	LatencySumMS int64  `gorm:"column:latency_sum_ms"`
}

func (usageDailyRollup) TableName() string { return "usage_daily_rollups" }

// localCalendarNoon returns local noon of the calendar date shown by t. Noon
// stays inside the date when a DST transition skips or repeats midnight, and
// AddDate on a noon value advances the calendar date reliably.
func localCalendarNoon(t time.Time, loc *time.Location) time.Time {
	local := t.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, loc)
}

// parseLocalCalendarNoon parses a stored YYYY-MM-DD bucket label as local noon
// of that date. Parsing at midnight can normalize to the previous date where a
// DST transition skips midnight.
func parseLocalCalendarNoon(value string, loc *time.Location) (time.Time, error) {
	parsed, err := time.Parse(bucketDayLayout, normalizeBucketDay(value))
	if err != nil {
		return time.Time{}, err
	}
	return time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 12, 0, 0, 0, loc), nil
}

func rollupDayBounds(day time.Time, timezone string) (time.Time, time.Time, error) {
	timezone = strings.TrimSpace(timezone)
	if timezone == "" {
		timezone = "UTC"
	}
	loc, err := time.LoadLocation(strings.TrimSpace(timezone))
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("load dashboard timezone %q: %w", timezone, err)
	}
	noon := localCalendarNoon(day, loc)
	// Resolve each boundary from its own calendar date so a skipped midnight
	// cannot make the end boundary fall before the start boundary.
	start := usageReportDayStart(noon, loc)
	before := usageReportDayStart(noon.AddDate(0, 0, 1), loc)
	return start.UTC(), before.UTC(), nil
}

var usageRollupDimensions = []string{"projects", "models", "members", "providers", "provider_resources", "api_keys"}

// RecomputeUsageRollupDay is the V1 absolute recomputation primitive. It only
// writes a closed day; callers decide when a bucket is eligible for publication.
func (s *GormStore) RecomputeUsageRollupDay(ctx context.Context, day time.Time, timezone string) error {
	return s.recomputeUsageRollupDay(ctx, day, timezone, false)
}

func (s *GormStore) recomputeUsageRollupDay(ctx context.Context, day time.Time, timezone string, validate bool) error {
	timezone = strings.TrimSpace(timezone)
	if timezone == "" {
		timezone = "UTC"
	}
	from, before, err := rollupDayBounds(day, timezone)
	if err != nil {
		return err
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return err
	}
	bucketDay := day.In(loc).Format("2006-01-02")
	// ponytail: one transaction holds the primary write lock for the whole day
	// rebuild; at 729k rows/day that extrapolates to ~7s from the benchmark's
	// 9.8µs/row. If a large day starts stalling gateway writes during the close,
	// switch to staging tables plus a generation switch instead of splitting the
	// read and the swap into separate transactions.
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dbDriver == "postgres" {
			// Do not wait while holding an exclusive lock on another hour: a
			// gateway transaction may span both hours. Retry on a later tick.
			var locked bool
			if err := tx.Raw("SELECT bool_and(pg_try_advisory_xact_lock(?, hour)) FROM generate_series(CAST(? AS integer), CAST(? AS integer)) AS hour", usageRollupLockNamespace, rollupLockHour(from), rollupLockHour(before.Add(-time.Nanosecond))).Scan(&locked).Error; err != nil {
				return err
			}
			if !locked {
				return fmt.Errorf("usage rollup day %s has concurrent detail writes", bucketDay)
			}
		}
		if err := tx.Exec("DELETE FROM usage_daily_rollups WHERE bucket_day = ? AND timezone = ?", bucketDay, timezone).Error; err != nil {
			return err
		}
		for _, dimension := range usageRollupDimensions {
			var rows []UsageGroup
			scope := UsageSummaryScope{Global: true, CreatedAtFrom: from, CreatedAtBefore: before}
			if err := s.streamUsageGroupsOnDB(ctx, tx, scope, []string{dimension}, func(_ string, group UsageGroup) { rows = append(rows, group) }); err != nil {
				return err
			}
			for _, group := range rows {
				row := newUsageDailyRollup(bucketDay, timezone, dimension, group)
				if err := tx.Create(&row).Error; err != nil {
					return err
				}
			}
		}
		if err := recomputeRequestDailyRollup(tx, bucketDay, timezone, from, before); err != nil {
			return err
		}
		if validate {
			mismatches, err := s.validateUsageRollupDayOnDB(ctx, tx, day, timezone)
			if err != nil {
				return err
			}
			if len(mismatches) > 0 {
				return fmt.Errorf("usage rollup validation mismatch day=%s timezone=%s mismatches=%d first=%+v", bucketDay, timezone, len(mismatches), mismatches[0])
			}
		}
		if err := tx.Exec("DELETE FROM usage_rollup_days WHERE bucket_day = ? AND timezone = ?", bucketDay, timezone).Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO usage_rollup_days (bucket_day, timezone, status, generation, updated_at, starts_at, ends_at) VALUES (?, ?, ?, ?, ?, ?, ?)", bucketDay, timezone, "ready", 1, time.Now().UTC(), from.UTC(), before.UTC()).Error
	})
}

func newUsageDailyRollup(day, timezone, dimension string, group UsageGroup) usageDailyRollup {
	return usageDailyRollup{BucketDay: day, Timezone: timezone, Dimension: dimension, ProjectID: group.ProjectID, ModelName: group.ModelName, AttributedUserID: group.AttributedUserID, ProviderID: group.ProviderID, ProviderResourceID: group.ProviderResourceID, APIKeyID: group.APIKeyID, UsageRecordCount: group.UsageRecordCount, InputTokens: group.InputTokens, CachedInputTokens: group.CachedInputTokens, CacheWriteTokens: group.CacheWriteTokens, CacheWrite5mTokens: group.CacheWrite5mTokens, CacheWrite1hTokens: group.CacheWrite1hTokens, InputAudioTokens: group.InputAudioTokens, OutputTokens: group.OutputTokens, ReasoningTokens: group.ReasoningTokens, OutputAudioTokens: group.OutputAudioTokens, AcceptedPredictionTokens: group.AcceptedPredictionTokens, RejectedPredictionTokens: group.RejectedPredictionTokens, TotalTokens: group.TotalTokens, InputCostUSD: group.InputCostUSD, CacheReadCostUSD: group.CacheReadCostUSD, CacheWriteCostUSD: group.CacheWriteCostUSD, OutputCostUSD: group.OutputCostUSD, EstimatedCostUSD: group.EstimatedCostUSD, ProviderCostUSD: group.ProviderCostUSD}
}
