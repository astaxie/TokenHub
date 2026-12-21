package server

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"time"

	"gorm.io/gorm"
)

// usageRollupCostTolerance is the absolute cost tolerance used when comparing a
// rollup against its detail rows. Costs are stored as doubles, so the two paths
// can sum the same amounts in a different order; integer metrics must match
// exactly.
const usageRollupCostTolerance = 1e-9

type usageRollupMismatch struct {
	Dimension string
	Key       string
	Field     string
	Rollup    string
	Detail    string
}

// ValidateUsageRollupDay compares a published day against the detail rows that
// produced it, dimension by dimension, across every integer and cost metric.
func (s *GormStore) ValidateUsageRollupDay(ctx context.Context, day time.Time, timezone string) ([]usageRollupMismatch, error) {
	return s.validateUsageRollupDayOnDB(ctx, s.db, day, timezone)
}

func (s *GormStore) validateUsageRollupDayOnDB(ctx context.Context, db *gorm.DB, day time.Time, timezone string) ([]usageRollupMismatch, error) {
	from, before, err := rollupDayBounds(day, timezone)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, err
	}
	bucketDay := day.In(loc).Format("2006-01-02")
	var mismatches []usageRollupMismatch
	for _, dimension := range usageRollupDimensions {
		rollupGroups, err := s.rollupGroupsForDayOnDB(ctx, db, bucketDay, timezone, dimension)
		if err != nil {
			return nil, err
		}
		detailGroups := map[string]UsageGroup{}
		if err := s.streamUsageGroupsOnDB(ctx, db, UsageSummaryScope{Global: true, CreatedAtFrom: from, CreatedAtBefore: before}, []string{dimension}, func(_ string, group UsageGroup) {
			mergeUsageGroup(detailGroups, group)
		}); err != nil {
			return nil, err
		}
		mismatches = append(mismatches, compareUsageRollupGroups(dimension, rollupGroups, detailGroups)...)
	}
	requestMismatches, err := s.validateRequestDailyRollupOnDB(ctx, db, bucketDay, timezone, from, before)
	if err != nil {
		return nil, err
	}
	return append(mismatches, requestMismatches...), nil
}

// validateRequestDailyRollup compares the request rollup for one closed day with
// the request logs that produced it. Request rollups carry no attribution, so
// this is a single-row comparison instead of a per-dimension one.
func (s *GormStore) validateRequestDailyRollupOnDB(ctx context.Context, db *gorm.DB, bucketDay, timezone string, from, before time.Time) ([]usageRollupMismatch, error) {
	var rollup requestDailyRollup
	if err := db.WithContext(ctx).Model(&requestDailyRollup{}).
		Where("bucket_day = ? AND timezone = ?", bucketDay, timezone).
		Take(&rollup).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return []usageRollupMismatch{{Dimension: "requests", Key: bucketDay, Field: "missing", Detail: "present"}}, nil
		}
		return nil, err
	}
	detail, err := queryRequestDailyMetrics(db.WithContext(ctx), from, before)
	if err != nil {
		return nil, err
	}
	mismatches := []usageRollupMismatch{}
	for _, field := range []struct {
		name           string
		rollup, detail int64
	}{
		{"request_count", rollup.RequestCount, detail.RequestCount},
		{"success_count", rollup.SuccessCount, detail.SuccessCount},
		{"error_count", rollup.ErrorCount, detail.ErrorCount},
		{"latency_sum_ms", rollup.LatencySumMS, detail.LatencySumMS},
	} {
		if field.rollup != field.detail {
			mismatches = append(mismatches, usageRollupMismatch{
				Dimension: "requests",
				Key:       bucketDay,
				Field:     field.name,
				Rollup:    fmt.Sprintf("%d", field.rollup),
				Detail:    fmt.Sprintf("%d", field.detail),
			})
		}
	}
	return mismatches, nil
}

func (s *GormStore) rollupGroupsForDay(ctx context.Context, bucketDay, timezone, dimension string) (map[string]UsageGroup, error) {
	return s.rollupGroupsForDayOnDB(ctx, s.db, bucketDay, timezone, dimension)
}

func (s *GormStore) rollupGroupsForDayOnDB(ctx context.Context, db *gorm.DB, bucketDay, timezone, dimension string) (map[string]UsageGroup, error) {
	var rows []usageDailyRollup
	if err := db.WithContext(ctx).Model(&usageDailyRollup{}).
		Where("dimension = ? AND timezone = ? AND bucket_day = ?", dimension, timezone, bucketDay).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	groups := map[string]UsageGroup{}
	for _, row := range rows {
		mergeUsageGroup(groups, usageGroupFromRollup(row))
	}
	return groups, nil
}

func compareUsageRollupGroups(dimension string, rollup, detail map[string]UsageGroup) []usageRollupMismatch {
	mismatches := []usageRollupMismatch{}
	for key, detailGroup := range detail {
		rollupGroup, ok := rollup[key]
		if !ok {
			mismatches = append(mismatches, usageRollupMismatch{Dimension: dimension, Key: key, Field: "missing", Detail: "present"})
			continue
		}
		mismatches = append(mismatches, compareUsageRollupSummary(dimension, key, rollupGroup.UsageSummary, detailGroup.UsageSummary)...)
	}
	for key := range rollup {
		if _, ok := detail[key]; !ok {
			mismatches = append(mismatches, usageRollupMismatch{Dimension: dimension, Key: key, Field: "extra", Rollup: "present"})
		}
	}
	return mismatches
}

func compareUsageRollupSummary(dimension, key string, rollup, detail UsageSummary) []usageRollupMismatch {
	mismatches := []usageRollupMismatch{}
	rollupIntegers, detailIntegers := rollup, detail
	rollupIntegers.InputCostUSD, rollupIntegers.CacheReadCostUSD, rollupIntegers.CacheWriteCostUSD, rollupIntegers.OutputCostUSD, rollupIntegers.EstimatedCostUSD, rollupIntegers.ProviderCostUSD = 0, 0, 0, 0, 0, 0
	detailIntegers.InputCostUSD, detailIntegers.CacheReadCostUSD, detailIntegers.CacheWriteCostUSD, detailIntegers.OutputCostUSD, detailIntegers.EstimatedCostUSD, detailIntegers.ProviderCostUSD = 0, 0, 0, 0, 0, 0
	if !reflect.DeepEqual(rollupIntegers, detailIntegers) {
		mismatches = append(mismatches, usageRollupMismatch{Dimension: dimension, Key: key, Field: "integer metrics", Rollup: fmt.Sprintf("%+v", rollupIntegers), Detail: fmt.Sprintf("%+v", detailIntegers)})
	}
	for _, cost := range []struct {
		name           string
		rollup, detail float64
	}{
		{"input_cost_usd", rollup.InputCostUSD, detail.InputCostUSD},
		{"cache_read_cost_usd", rollup.CacheReadCostUSD, detail.CacheReadCostUSD},
		{"cache_write_cost_usd", rollup.CacheWriteCostUSD, detail.CacheWriteCostUSD},
		{"output_cost_usd", rollup.OutputCostUSD, detail.OutputCostUSD},
		{"estimated_cost_usd", rollup.EstimatedCostUSD, detail.EstimatedCostUSD},
		{"provider_cost_usd", rollup.ProviderCostUSD, detail.ProviderCostUSD},
	} {
		if math.Abs(cost.rollup-cost.detail) > usageRollupCostTolerance {
			mismatches = append(mismatches, usageRollupMismatch{Dimension: dimension, Key: key, Field: cost.name, Rollup: fmt.Sprintf("%v", cost.rollup), Detail: fmt.Sprintf("%v", cost.detail)})
		}
	}
	return mismatches
}

// runUsageRollupBacklog recomputes up to limit missing closed days, newest first,
// so a long history backfill makes recent days readable before older ones and no
// day waits behind an unbounded full rewrite.
func (s *GormStore) runUsageRollupBacklog(ctx context.Context, timezone string, endDay time.Time, limit int) (int, error) {
	if limit <= 0 {
		return 0, nil
	}
	missing, err := s.missingUsageRollupDays(ctx, timezone, endDay, limit)
	if err != nil {
		return 0, err
	}
	for _, day := range missing {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		day := day
		// A cluster operation, not a completed-revision task: recomputing one day
		// is an absolute idempotent rewrite, so a recorded revision buys nothing
		// and actively lies whenever the rollup tables are emptied behind the
		// ledger — the day stays missing while the marker claims it was published,
		// which makes the caller's drain loop spin forever.
		if err := s.RunClusterOperation(ctx, "usage-rollup-backfill:"+timezone+":"+day.Format("2006-01-02"), func(taskCtx context.Context) error {
			return s.recomputeUsageRollupDay(taskCtx, day, timezone, true)
		}); err != nil {
			return 0, err
		}
	}
	return len(missing), nil
}

func (s *GormStore) missingUsageRollupDays(ctx context.Context, timezone string, endDay time.Time, limit int) ([]time.Time, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, err
	}
	var earliest time.Time
	for _, model := range []any{&UsageRecord{}, &RequestLog{}} {
		var oldest struct{ CreatedAt time.Time }
		err := s.db.WithContext(ctx).Model(model).Select("created_at").Order("created_at").Limit(1).Take(&oldest).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if !oldest.CreatedAt.IsZero() && (earliest.IsZero() || oldest.CreatedAt.Before(earliest)) {
			earliest = oldest.CreatedAt
		}
	}
	// A deletion can leave a pending day older than all remaining detail rows.
	var pending []string
	if err := s.db.WithContext(ctx).Model(&usageRollupDay{}).Where("timezone = ? AND status = ?", timezone, "pending").Order("bucket_day").Limit(1).Pluck("bucket_day", &pending).Error; err != nil {
		return nil, err
	}
	if len(pending) > 0 {
		day, err := time.ParseInLocation(bucketDayLayout, normalizeBucketDay(pending[0]), loc)
		if err != nil {
			return nil, err
		}
		if earliest.IsZero() || day.Before(earliest) {
			earliest = day
		}
	}
	if earliest.IsZero() {
		return nil, nil
	}
	var published []string
	if err := s.db.WithContext(ctx).Model(&usageRollupDay{}).
		Where("timezone = ? AND status = ?", timezone, "ready").Pluck("bucket_day", &published).Error; err != nil {
		return nil, err
	}
	ready := make(map[string]bool, len(published))
	for _, day := range published {
		ready[normalizeBucketDay(day)] = true
	}
	oldest := earliest.In(loc)
	oldestDay := time.Date(oldest.Year(), oldest.Month(), oldest.Day(), 0, 0, 0, 0, loc)
	last := endDay.In(loc)
	last = time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, loc)
	missing := make([]time.Time, 0, limit)
	for day := last.AddDate(0, 0, -1); !day.Before(oldestDay) && len(missing) < limit; day = day.AddDate(0, 0, -1) {
		if !ready[day.Format("2006-01-02")] {
			missing = append(missing, day)
		}
	}
	return missing, nil
}

// pruneUsageRollupsForOtherTimezones drops buckets computed for a previous
// dashboard timezone. Reads already ignore them, so this only reclaims space and
// keeps a later switch back from serving a stale bucket.
func (s *GormStore) pruneUsageRollupsForOtherTimezones(ctx context.Context, timezone string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM usage_daily_rollups WHERE timezone <> ?", timezone).Error; err != nil {
			return err
		}
		return tx.Exec("DELETE FROM usage_rollup_days WHERE timezone <> ?", timezone).Error
	})
}

// markUsageRollupDaysDirty invalidates published buckets that overlap a changed
// detail range. A pending day reads detail rows until recomputed; other ready
// days in the same query window continue using their published buckets.
// The one day cushion on each side absorbs every timezone offset, which avoids
// per-row timezone math here.
func markUsageRollupDaysDirty(db *gorm.DB, from, before time.Time) error {
	if from.IsZero() || !before.After(from) {
		return nil
	}
	first := from.UTC().AddDate(0, 0, -1).Format("2006-01-02")
	last := before.UTC().AddDate(0, 0, 1).Format("2006-01-02")
	if err := db.Model(&usageRollupDay{}).
		Where("bucket_day >= ? AND bucket_day <= ? AND status <> ?", first, last, "pending").
		Update("status", "pending").Error; err != nil {
		return fmt.Errorf("mark usage rollup dirty: %w", err)
	}
	return nil
}
