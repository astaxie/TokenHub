package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// UsageGroup contains aggregate metrics and only the attribution fields needed
// to resolve a dimension. It never carries request payloads or individual rows.
type UsageGroup struct {
	ID                 string
	ProjectID          string
	APIKeyID           string
	AttributedUserID   string
	ModelName          string
	ProviderID         string
	ProviderResourceID string
	UsageSummary
}

type UsageDay struct {
	Date string
	UsageSummary
}

const usageGroupMetrics = "COUNT(*) AS usage_record_count, " +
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
	"COALESCE(SUM(cost_usd), 0) AS estimated_cost_usd, " +
	"COALESCE(SUM(provider_cost_usd), 0) AS provider_cost_usd"

// Lifetime overview totals contain only the metrics provided by the upstream
// overview projection. Detailed rollups use the full usageGroupMetrics instead.
const overviewUsageGroupMetrics = "COALESCE(SUM(usage_record_count), 0) AS usage_record_count, " +
	"COALESCE(SUM(input_tokens), 0) AS input_tokens, " +
	"COALESCE(SUM(cached_input_tokens), 0) AS cached_input_tokens, " +
	"COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens, " +
	"COALESCE(SUM(output_tokens), 0) AS output_tokens, " +
	"COALESCE(SUM(reasoning_tokens), 0) AS reasoning_tokens, " +
	"COALESCE(SUM(total_tokens), 0) AS total_tokens, " +
	"COALESCE(SUM(estimated_cost_usd + cost_compensation), 0) AS estimated_cost_usd"

// StreamUsageGroups aggregates each requested dimension in SQL. Streaming the
// grouped rows also bounds temporary memory when attribution has many values.
func (s *GormStore) StreamUsageGroups(ctx context.Context, scope UsageSummaryScope, dimensions []string, visit func(string, UsageGroup)) error {
	return s.withAnalyticsReadSnapshot(ctx, func(tx *gorm.DB) error {
		return s.streamUsageGroupsOnDB(ctx, tx, scope, dimensions, func(dimension string, group UsageGroup) {
			visit(dimension, legacyUsageGroup(group))
		})
	})
}

// Only legacy breakdown metrics cross the group-stream boundary. Internal
// daily rollup computations still retain the complete accounting metrics.
func legacyUsageGroup(group UsageGroup) UsageGroup {
	summary := group.UsageSummary
	group.UsageSummary = UsageSummary{
		UsageRecordCount: summary.UsageRecordCount,
		InputTokens:      summary.InputTokens, CachedInputTokens: summary.CachedInputTokens,
		CacheWriteTokens: summary.CacheWriteTokens, OutputTokens: summary.OutputTokens,
		ReasoningTokens: summary.ReasoningTokens, TotalTokens: summary.TotalTokens,
		EstimatedCostUSD: summary.EstimatedCostUSD,
	}
	return group
}

func (s *GormStore) streamUsageGroupsOnDB(ctx context.Context, db *gorm.DB, scope UsageSummaryScope, dimensions []string, visit func(string, UsageGroup)) error {
	snapshot := *s
	snapshot.analyticsDB = db
	if s.dbDriver == "sqlite" && scope.CreatedAtFrom.IsZero() && scope.CreatedAtBefore.IsZero() {
		progress, err := snapshot.overviewProgress(ctx)
		if err != nil {
			return err
		}
		if progress.useRaw {
			if _, err := snapshot.querySQLiteOverviewRawSummary(ctx, UsageSummaryQuery{UsageRecords: scope}); err != nil {
				return err
			}
		}
	}
	for _, dimension := range dimensions {
		query, err := snapshot.usageGroupQuery(ctx, scope, dimension)
		if err != nil {
			return err
		}
		if err := snapshot.streamUsageGroupRows(ctx, query, func(group UsageGroup) { visit(dimension, group) }); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (s *GormStore) usageGroupQuery(ctx context.Context, scope UsageSummaryScope, dimension string) (*gorm.DB, error) {
	columns := map[string][]string{
		"projects":           {"project_id"},
		"models":             {"model_name"},
		"providers":          {"provider_id"},
		"provider_resources": {"provider_resource_id"},
		"api_keys":           {"api_key_id"},
		"members":            {"project_id", "api_key_id", "attributed_user_id"},
	}
	dimensionColumns, ok := columns[dimension]
	if !ok {
		return nil, fmt.Errorf("unsupported usage dimension %q", dimension)
	}
	base := s.analyticsDB.WithContext(ctx).Model(&UsageRecord{})
	metrics := usageGroupMetrics
	projected := false
	if scope.CreatedAtFrom.IsZero() && scope.CreatedAtBefore.IsZero() {
		progress, err := s.overviewProgress(ctx)
		if err != nil {
			return nil, err
		}
		if !progress.Ready {
			return nil, NewHTTPError(503, "overview_preparing", "Historical statistics are preparing")
		}
		if !progress.useRaw || s.dbDriver != "sqlite" {
			projected = true
			base = s.analyticsDB.WithContext(ctx).Table("overview_totals").Where("scope = ? AND source = ?", "tuple", "usage_records")
			metrics = overviewUsageGroupMetrics
		}
	}
	query, err := applyUsageSummaryScope(base, s.dbDriver, scope)
	if err != nil {
		return nil, err
	}
	// Legacy detail rows may store nullable IDs as SQL NULL while current
	// writers store empty strings. The overview projection is already normalized.
	groups, selection := make([]string, 0, len(dimensionColumns)), make([]string, 0, len(dimensionColumns)+1)
	for _, column := range dimensionColumns {
		expression := column
		if !projected {
			expression = "COALESCE(" + column + ", '')"
		}
		groups = append(groups, expression)
		selection = append(selection, expression+" AS "+column)
	}
	if dimension != "members" {
		selection = append(selection, groups[0]+" AS id")
	}
	query = query.Select(strings.Join(selection, ", ") + ", " + metrics).Group(strings.Join(groups, ", "))
	if projected {
		query = query.Having("SUM(usage_record_count) > 0")
	}
	return query, nil
}

func (s *GormStore) streamUsageGroupRows(ctx context.Context, query *gorm.DB, visit func(UsageGroup)) (resultErr error) {
	rows, err := query.Rows()
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var group UsageGroup
		if err := s.analyticsDB.ScanRows(rows, &group); err != nil {
			return err
		}
		visit(group)
	}
	return errors.Join(rows.Err(), ctx.Err())
}

func (s *GormStore) usageTimeseriesQuery(ctx context.Context, scope UsageSummaryScope) (*gorm.DB, error) {
	return s.usageTimeseriesQueryOnDB(ctx, s.analyticsDB, scope)
}

func (s *GormStore) usageTimeseriesQueryOnDB(ctx context.Context, db *gorm.DB, scope UsageSummaryScope) (*gorm.DB, error) {
	query, err := applyUsageSummaryScope(db.WithContext(ctx).Model(&UsageRecord{}), s.dbDriver, scope)
	if err != nil {
		return nil, err
	}
	day := "strftime('%Y-%m-%d', created_at)"
	if s.dbDriver == "postgres" {
		day = "to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD')"
	}
	return query.Select(day + " AS date, " + usageGroupMetrics).Group(day).Order("date"), nil
}

func (s *GormStore) QueryUsageTimeseries(ctx context.Context, scope UsageSummaryScope) ([]UsageDay, error) {
	query, err := s.usageTimeseriesQuery(ctx, scope)
	if err != nil {
		return nil, err
	}
	var days []UsageDay
	err = query.Scan(&days).Error
	return days, err
}
