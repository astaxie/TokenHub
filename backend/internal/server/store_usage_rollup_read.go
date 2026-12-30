package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

type usageRollupDay struct {
	BucketDay string `gorm:"column:bucket_day"`
	Timezone  string `gorm:"column:timezone"`
	Status    string `gorm:"column:status"`
}

// bucketDayLayout is the canonical in-Go form of a bucket_day value.
const bucketDayLayout = "2006-01-02"

// normalizeBucketDay reduces a bucket_day scanned into Go text to
// bucketDayLayout. SQLite stores the column as TEXT and returns it verbatim,
// while PostgreSQL stores it as DATE and lib/pq hands back a time.Time that
// database/sql renders as RFC3339 ("2026-11-26T00:00:00Z"). Normalizing on the
// Go side keeps both dialects producing the same map keys and date labels
// instead of branching the SQL on the dialect — SQLite has neither to_char nor
// a ::text cast.
func normalizeBucketDay(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= len(bucketDayLayout) {
		return value[:len(bucketDayLayout)]
	}
	return value
}

func (usageRollupDay) TableName() string { return "usage_rollup_days" }

// usageRollupReadWindow is the set of published local days a rollup can answer,
// plus the detail segments that fill in everything else in the requested scope.
type usageRollupReadWindow struct {
	timezone string
	// rollupDays are the published local days ("2006-01-02"), ascending. A day
	// that is unpublished or pending stays out, so a stale bucket is never read
	// in place of detail rows.
	rollupDays []string
	// segments hold the parts of the requested scope the rollup does not cover.
	segments []usageDetailSegment
}

type usageDetailSegment struct {
	from   time.Time
	before time.Time
}

// StreamUsageGroupsWithRollup serves fully published closed days from the daily
// rollups and everything else from usage detail rows.
//
// Rollup rows carry no attribution, so this never answers a restricted user:
// only the global scope may read them. Days that are not published are stitched
// from detail rows, so a half-backfilled history answers one unpublished day at a
// time instead of dropping the whole window back to a full detail scan.
func (s *GormStore) StreamUsageGroupsWithRollup(ctx context.Context, scope UsageSummaryScope, timezone string, dimensions []string, visit func(string, UsageGroup)) error {
	if !s.usageRollupEnabled {
		return s.StreamUsageGroups(ctx, scope, dimensions, visit)
	}
	legacyVisit := func(dimension string, group UsageGroup) { visit(dimension, legacyUsageGroup(group)) }
	return s.withAnalyticsReadSnapshot(ctx, func(tx *gorm.DB) error {
		window, ok, err := resolveUsageRollupReadWindow(ctx, tx, scope, timezone, time.Now().UTC())
		if err != nil {
			return err
		}
		if !ok {
			return s.streamUsageGroupsOnDB(ctx, tx, scope, dimensions, legacyVisit)
		}
		for _, dimension := range dimensions {
			groups, err := s.usageGroupsAcrossRollupWindow(ctx, tx, scope, window, dimension)
			if err != nil {
				return err
			}
			keys := make([]string, 0, len(groups))
			for key := range groups {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				legacyVisit(dimension, groups[key])
			}
		}
		return ctx.Err()
	})
}

func resolveUsageRollupReadWindow(ctx context.Context, db *gorm.DB, scope UsageSummaryScope, timezone string, now time.Time) (usageRollupReadWindow, bool, error) {
	if !scope.Global {
		return usageRollupReadWindow{}, false, nil
	}
	timezone = strings.TrimSpace(timezone)
	if timezone == "" {
		timezone = "UTC"
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return usageRollupReadWindow{}, false, fmt.Errorf("load dashboard timezone %q: %w", timezone, err)
	}
	// Only days that have finished in the dashboard timezone can have a closed
	// rollup; today is always served from detail rows. Calendar dates are kept
	// at local noon so a skipped or repeated midnight cannot revisit one date
	// and skip its neighbor.
	todayNoon := localCalendarNoon(now, loc)
	todayStart := usageReportDayStart(todayNoon, loc)
	endNoon := todayNoon
	if !scope.CreatedAtBefore.IsZero() && scope.CreatedAtBefore.Before(todayStart) {
		endNoon = localCalendarNoon(scope.CreatedAtBefore, loc)
	}
	var firstNoon time.Time
	if scope.CreatedAtFrom.IsZero() {
		// An all-time scope starts at whichever is older: the earliest detail row
		// or the earliest published bucket. Pruning detail rows must not push the
		// window start past the surviving rollups, or the oldest published days
		// would silently drop out of the answer.
		var oldest UsageRecord
		err := db.WithContext(ctx).Model(&UsageRecord{}).Select("created_at").Order("created_at").Limit(1).Take(&oldest).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return usageRollupReadWindow{}, false, err
		}
		var earliestBucket sql.NullString
		// MIN() over an empty set is NULL on both dialects, so the empty case is
		// read as NULL instead of coalescing to '': PostgreSQL rejects '' for a
		// DATE column (SQLSTATE 22007) while SQLite accepts it.
		if err := db.WithContext(ctx).Model(&usageRollupDay{}).Where("timezone = ? AND status = ?", timezone, "ready").
			Select("MIN(bucket_day)").Scan(&earliestBucket).Error; err != nil {
			return usageRollupReadWindow{}, false, err
		}
		bucket := normalizeBucketDay(earliestBucket.String)
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound) && bucket == "":
			return usageRollupReadWindow{}, false, nil
		case errors.Is(err, gorm.ErrRecordNotFound):
			parsed, parseErr := parseLocalCalendarNoon(bucket, loc)
			if parseErr != nil {
				return usageRollupReadWindow{}, false, nil
			}
			firstNoon = parsed
		default:
			firstNoon = localCalendarNoon(oldest.CreatedAt, loc)
			if bucket != "" {
				parsed, parseErr := parseLocalCalendarNoon(bucket, loc)
				if parseErr == nil && parsed.Before(firstNoon) {
					firstNoon = parsed
				}
			}
		}
	} else {
		fromNoon := localCalendarNoon(scope.CreatedAtFrom, loc)
		if usageReportDayStart(fromNoon, loc).Before(scope.CreatedAtFrom) {
			firstNoon = fromNoon.AddDate(0, 0, 1)
		} else {
			firstNoon = fromNoon
		}
	}
	if !firstNoon.Before(endNoon) {
		return usageRollupReadWindow{}, false, nil
	}
	var published []string
	if err := db.WithContext(ctx).Model(&usageRollupDay{}).
		Where("timezone = ? AND status = ? AND bucket_day >= ? AND bucket_day < ?", timezone, "ready", firstNoon.Format(bucketDayLayout), endNoon.Format(bucketDayLayout)).
		Pluck("bucket_day", &published).Error; err != nil {
		return usageRollupReadWindow{}, false, err
	}
	if len(published) == 0 {
		// Nothing is published in range: the detail path answers the whole scope in
		// one query, which is cheaper than one segment per day.
		return usageRollupReadWindow{}, false, nil
	}
	ready := make(map[string]bool, len(published))
	for _, day := range published {
		ready[normalizeBucketDay(day)] = true
	}
	window := usageRollupReadWindow{timezone: timezone}
	// Days that are unpublished or pending stay out of the rollup and become
	// detail segments, so one stale bucket costs that day only instead of the
	// whole requested window.
	var gapStart time.Time
	flush := func(before time.Time) {
		if gapStart.IsZero() {
			return
		}
		window.segments = append(window.segments, usageDetailSegment{from: gapStart.UTC(), before: before.UTC()})
		gapStart = time.Time{}
	}
	for dayNoon := firstNoon; dayNoon.Before(endNoon); dayNoon = dayNoon.AddDate(0, 0, 1) {
		label := dayNoon.Format(bucketDayLayout)
		dayStart := usageReportDayStart(dayNoon, loc)
		if ready[label] {
			flush(dayStart)
			window.rollupDays = append(window.rollupDays, label)
			continue
		}
		if gapStart.IsZero() {
			gapStart = dayStart
		}
	}
	endStart := usageReportDayStart(endNoon, loc)
	flush(endStart)
	firstStart := usageReportDayStart(firstNoon, loc)
	if !scope.CreatedAtFrom.IsZero() && scope.CreatedAtFrom.Before(firstStart) {
		window.segments = append(window.segments, usageDetailSegment{from: scope.CreatedAtFrom, before: firstStart.UTC()})
	}
	if scope.CreatedAtBefore.IsZero() || scope.CreatedAtBefore.After(endStart) {
		// Preserve unbounded all-history semantics, including rows whose
		// timestamps are ahead of the current clock.
		window.segments = append(window.segments, usageDetailSegment{from: endStart.UTC(), before: scope.CreatedAtBefore})
	}
	window.segments = mergeAdjacentSegments(window.segments)
	return window, true, nil
}

// mergeAdjacentSegments joins touching detail ranges so the read path issues one
// query per contiguous gap instead of one per day.
func mergeAdjacentSegments(segments []usageDetailSegment) []usageDetailSegment {
	if len(segments) < 2 {
		return segments
	}
	sort.Slice(segments, func(i, j int) bool { return segments[i].from.Before(segments[j].from) })
	merged := make([]usageDetailSegment, 0, len(segments))
	for _, segment := range segments {
		last := len(merged) - 1
		if last >= 0 && (merged[last].before.IsZero() || !segment.from.After(merged[last].before)) {
			if !merged[last].before.IsZero() && (segment.before.IsZero() || segment.before.After(merged[last].before)) {
				merged[last].before = segment.before
			}
			continue
		}
		merged = append(merged, segment)
	}
	return merged
}

// usageGroupsAcrossRollupWindow merges the published rollups for one dimension
// with the detail segments that fill the rest of the requested scope, so the
// caller sees one answer.
func (s *GormStore) usageGroupsAcrossRollupWindow(ctx context.Context, db *gorm.DB, scope UsageSummaryScope, window usageRollupReadWindow, dimension string) (map[string]UsageGroup, error) {
	groups := map[string]UsageGroup{}
	if len(window.rollupDays) > 0 {
		// Fold the days in SQL. A member-dimension rollup stores one row per
		// member per day, so reading every row into Go collapsed tens of
		// thousands of rows into a few hundred keys; grouping here returns the
		// keys directly and matches the detail path, which also sums in SQL.
		var rows []usageDailyRollup
		if err := db.WithContext(ctx).Model(&usageDailyRollup{}).
			Select(usageRollupGroupColumns+", "+usageRollupMetrics).
			Where("dimension = ? AND timezone = ? AND bucket_day IN ?", dimension, window.timezone, window.rollupDays).
			Group(usageRollupGroupColumns).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			mergeUsageGroup(groups, usageGroupFromRollup(row))
		}
	}
	for _, segment := range window.segments {
		segmentScope := scope
		segmentScope.CreatedAtFrom = segment.from
		segmentScope.CreatedAtBefore = segment.before
		if err := s.streamUsageGroupsOnDB(ctx, db, segmentScope, []string{dimension}, func(_ string, group UsageGroup) {
			mergeUsageGroup(groups, group)
		}); err != nil {
			return nil, err
		}
	}
	return groups, nil
}

// usageRollupGroupColumns is the rollup key without bucket_day: the columns
// usageGroupKey distinguishes, in the order the rollup primary key stores them.
// Summing over the remaining days of the window must not merge two of them.
const usageRollupGroupColumns = "dimension, project_id, model_name, attributed_user_id, " +
	"provider_id, provider_resource_id, api_key_id"

// usageRollupMetrics mirrors usageGroupMetrics against the rollup columns, which
// store the estimated cost as estimated_cost_usd rather than cost_usd.
const usageRollupMetrics = "COALESCE(SUM(usage_record_count), 0) AS usage_record_count, " +
	"COALESCE(SUM(input_tokens), 0) AS input_tokens, " +
	"COALESCE(SUM(cached_input_tokens), 0) AS cached_input_tokens, " +
	"COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens, " +
	"COALESCE(SUM(cache_write5m_tokens), 0) AS cache_write5m_tokens, " +
	"COALESCE(SUM(cache_write1h_tokens), 0) AS cache_write1h_tokens, " +
	"COALESCE(SUM(input_audio_tokens), 0) AS input_audio_tokens, " +
	"COALESCE(SUM(output_tokens), 0) AS output_tokens, " +
	"COALESCE(SUM(reasoning_tokens), 0) AS reasoning_tokens, " +
	"COALESCE(SUM(output_audio_tokens), 0) AS output_audio_tokens, " +
	"COALESCE(SUM(accepted_prediction_tokens), 0) AS accepted_prediction_tokens, " +
	"COALESCE(SUM(rejected_prediction_tokens), 0) AS rejected_prediction_tokens, " +
	"COALESCE(SUM(total_tokens), 0) AS total_tokens, " +
	"COALESCE(SUM(input_cost_usd), 0) AS input_cost_usd, " +
	"COALESCE(SUM(cache_read_cost_usd), 0) AS cache_read_cost_usd, " +
	"COALESCE(SUM(cache_write_cost_usd), 0) AS cache_write_cost_usd, " +
	"COALESCE(SUM(output_cost_usd), 0) AS output_cost_usd, " +
	"COALESCE(SUM(estimated_cost_usd), 0) AS estimated_cost_usd, " +
	"COALESCE(SUM(provider_cost_usd), 0) AS provider_cost_usd"

// QueryUsageTimeseriesWithRollup returns one row per local day, labelled in the
// dashboard timezone. Published closed days come from the rollups, whose day
// boundaries already follow that timezone including DST; the detail segments
// around the window are single local days by construction.
func (s *GormStore) QueryUsageTimeseriesWithRollup(ctx context.Context, scope UsageSummaryScope, timezone string) ([]UsageDay, error) {
	if !scope.Global {
		return s.QueryUsageTimeseries(ctx, scope)
	}
	timezone = strings.TrimSpace(timezone)
	if timezone == "" {
		timezone = "UTC"
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("load dashboard timezone %q: %w", timezone, err)
	}
	var days []UsageDay
	err = s.withAnalyticsReadSnapshot(ctx, func(tx *gorm.DB) error {
		var window usageRollupReadWindow
		var ok bool
		if s.usageRollupEnabled {
			var err error
			window, ok, err = resolveUsageRollupReadWindow(ctx, tx, scope, timezone, time.Now().UTC())
			if err != nil {
				return err
			}
		}
		if !ok {
			if timezone == "UTC" {
				query, err := s.usageTimeseriesQueryOnDB(ctx, tx, scope)
				if err != nil {
					return err
				}
				return query.Scan(&days).Error
			}
			from := scope.CreatedAtFrom
			if from.IsZero() {
				query, err := applyUsageSummaryScope(tx.WithContext(ctx).Model(&UsageRecord{}), s.dbDriver, scope)
				if err != nil {
					return err
				}
				var oldest UsageRecord
				if err := query.Select("created_at").Order("created_at").Limit(1).Take(&oldest).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return nil
					}
					return err
				}
				from = oldest.CreatedAt
			}
			window.segments = []usageDetailSegment{{from: from, before: scope.CreatedAtBefore}}
		}
		var rows []UsageDay
		// One dimension already covers every record, so its per-day totals are
		// the global per-day totals.
		if len(window.rollupDays) > 0 {
			if err := tx.WithContext(ctx).Model(&usageDailyRollup{}).
				Select("bucket_day AS date, "+usageRollupMetrics).
				Where("dimension = ? AND timezone = ? AND bucket_day IN ?", "projects", window.timezone, window.rollupDays).
				Group("bucket_day").Order("date").Scan(&rows).Error; err != nil {
				return err
			}
			for i := range rows {
				rows[i].Date = normalizeBucketDay(rows[i].Date)
			}
		}
		if timezone == "UTC" {
			// UTC days are already grouped by the existing detail query; keep its
			// sparse rows and exact semantics for every detail segment, including
			// an unbounded tail with future timestamps.
			for _, segment := range window.segments {
				segmentScope := scope
				segmentScope.CreatedAtFrom = segment.from
				segmentScope.CreatedAtBefore = segment.before
				query, err := s.usageTimeseriesQueryOnDB(ctx, tx, segmentScope)
				if err != nil {
					return err
				}
				var detailRows []UsageDay
				if err := query.Scan(&detailRows).Error; err != nil {
					return err
				}
				rows = append(rows, detailRows...)
			}
		} else {
			// A zero CreatedAtBefore means no upper bound; bound the trailing
			// segment so its local days can be split.
			limit := scope.CreatedAtBefore
			if limit.IsZero() {
				limit = time.Now().UTC()
				latestQuery, err := applyUsageSummaryScope(tx.WithContext(ctx).Model(&UsageRecord{}), s.dbDriver, scope)
				if err != nil {
					return err
				}
				var latest UsageRecord
				if err := latestQuery.Select("created_at").Order("created_at DESC").Limit(1).Scan(&latest).Error; err != nil {
					return err
				}
				if !latest.CreatedAt.IsZero() && latest.CreatedAt.Add(time.Nanosecond).After(limit) {
					limit = latest.CreatedAt.Add(time.Nanosecond)
				}
			}
			for _, segment := range window.segments {
				end := segment.before
				if end.IsZero() {
					end = limit
				}
				// Split the segment at local midnights so every detail day gets its own
				// label, even if a caller asks for a range wider than the published
				// window on both sides.
				for dayStart := segment.from; dayStart.Before(end); {
					dayEnd := nextLocalMidnight(dayStart, loc)
					if dayEnd.After(end) {
						dayEnd = end
					}
					label := dayStart.In(loc).Format("2006-01-02")
					segmentScope := scope
					segmentScope.CreatedAtFrom = dayStart.UTC()
					segmentScope.CreatedAtBefore = dayEnd.UTC()
					query, err := applyUsageSummaryScope(tx.WithContext(ctx).Model(&UsageRecord{}), s.dbDriver, segmentScope)
					if err != nil {
						return err
					}
					var total UsageDay
					if err := query.Select("? AS date, "+usageGroupMetrics, label).Scan(&total).Error; err != nil {
						return err
					}
					total.Date = label
					rows = append(rows, total)
					dayStart = dayEnd
				}
			}
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Date < rows[j].Date })
		days = rows
		return ctx.Err()
	})
	return days, err
}

// nextLocalMidnight returns the first instant of the next dashboard-local
// calendar date, advancing from local noon so a skipped midnight cannot make
// the boundary land inside the same date again.
func nextLocalMidnight(t time.Time, loc *time.Location) time.Time {
	return usageReportDayStart(localCalendarNoon(t, loc).AddDate(0, 0, 1), loc)
}

func usageGroupFromRollup(row usageDailyRollup) UsageGroup {
	group := UsageGroup{
		ProjectID:          row.ProjectID,
		APIKeyID:           row.APIKeyID,
		AttributedUserID:   row.AttributedUserID,
		ModelName:          row.ModelName,
		ProviderID:         row.ProviderID,
		ProviderResourceID: row.ProviderResourceID,
		UsageSummary: UsageSummary{
			UsageRecordCount:         row.UsageRecordCount,
			InputTokens:              row.InputTokens,
			CachedInputTokens:        row.CachedInputTokens,
			CacheWriteTokens:         row.CacheWriteTokens,
			CacheWrite5mTokens:       row.CacheWrite5mTokens,
			CacheWrite1hTokens:       row.CacheWrite1hTokens,
			InputAudioTokens:         row.InputAudioTokens,
			OutputTokens:             row.OutputTokens,
			ReasoningTokens:          row.ReasoningTokens,
			OutputAudioTokens:        row.OutputAudioTokens,
			AcceptedPredictionTokens: row.AcceptedPredictionTokens,
			RejectedPredictionTokens: row.RejectedPredictionTokens,
			TotalTokens:              row.TotalTokens,
			InputCostUSD:             row.InputCostUSD,
			CacheReadCostUSD:         row.CacheReadCostUSD,
			CacheWriteCostUSD:        row.CacheWriteCostUSD,
			OutputCostUSD:            row.OutputCostUSD,
			EstimatedCostUSD:         row.EstimatedCostUSD,
			ProviderCostUSD:          row.ProviderCostUSD,
		},
	}
	switch row.Dimension {
	case "projects":
		group.ID = row.ProjectID
	case "models":
		group.ID = row.ModelName
	case "providers":
		group.ID = row.ProviderID
	case "provider_resources":
		group.ID = row.ProviderResourceID
	case "api_keys":
		group.ID = row.APIKeyID
	}
	return group
}

func usageGroupKey(group UsageGroup) string {
	var b strings.Builder
	for _, value := range []string{
		group.ProjectID, group.ModelName, group.AttributedUserID,
		group.ProviderID, group.ProviderResourceID, group.APIKeyID,
	} {
		b.WriteString(strconv.Itoa(len(value)))
		b.WriteByte(':')
		b.WriteString(value)
	}
	return b.String()
}

func mergeUsageGroup(groups map[string]UsageGroup, group UsageGroup) {
	key := usageGroupKey(group)
	existing, ok := groups[key]
	if !ok {
		groups[key] = group
		return
	}
	mergeUsageReportSummary(&existing.UsageSummary, group.UsageSummary)
	if existing.ID == "" {
		existing.ID = group.ID
	}
	groups[key] = existing
}
