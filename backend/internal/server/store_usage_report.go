package server

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

type UsageReportRequest struct {
	CreatedAt  time.Time
	ErrorCode  string
	StatusCode int
}

// StreamUsageReportRecords applies permissions and the half-open window in SQL.
// Visitors consume one projected row at a time without retaining the raw history.
func (s *GormStore) StreamUsageReportRecords(ctx context.Context, query UsageSummaryQuery, usage func(UsageRecord), request func(UsageReportRequest)) error {
	if err := s.streamUsageReportUsage(ctx, query.UsageRecords, usage); err != nil {
		return err
	}
	return s.streamUsageReportRequests(ctx, query.RequestLogs, request)
}

// StreamUsageReportWithRollup serves published closed days from the daily
// rollups and only the surrounding detail segments from detail rows, so a wide
// report range no longer streams its whole history through the caller. Request
// counts follow the same split for day and month buckets; hour buckets stay on
// detail because request rollups store whole days.
func (s *GormStore) StreamUsageReportWithRollup(ctx context.Context, query UsageSummaryQuery, timezone, granularity string, rollup func(usageDailyRollup), requestRollup func(requestDailyRollup), usage func(UsageRecord), request func(UsageReportRequest), observe func(time.Time)) error {
	if !s.usageRollupEnabled {
		return s.StreamUsageReportRecords(ctx, query, usage, request)
	}
	return s.withAnalyticsReadSnapshot(ctx, func(tx *gorm.DB) error {
		// Preserve the exact earliest source timestamp (and therefore the report
		// granularity) instead of substituting a rollup day's midnight.
		if observe != nil {
			for _, source := range []struct {
				scope UsageSummaryScope
				model any
			}{
				{query.UsageRecords, &UsageRecord{}},
				{query.RequestLogs, &RequestLog{}},
			} {
				if !source.scope.Global || !source.scope.CreatedAtFrom.IsZero() {
					continue
				}
				oldest, err := applyUsageSummaryScope(tx.WithContext(ctx).Model(source.model), s.dbDriver, source.scope)
				if err != nil {
					return err
				}
				if _, isRequest := source.model.(*RequestLog); isRequest {
					oldest = oldest.Where("COALESCE(project_id, '') <> ?", "admin_playground")
				}
				var row struct{ CreatedAt time.Time }
				if err := oldest.Select("created_at").Order("created_at").Limit(1).Scan(&row).Error; err != nil {
					return err
				}
				if !row.CreatedAt.IsZero() {
					observe(row.CreatedAt)
				}
			}
		}
		window, ok, err := resolveUsageRollupReadWindow(ctx, tx, query.UsageRecords, timezone, time.Now().UTC())
		if err != nil {
			return err
		}
		if !ok {
			if err := s.streamUsageReportUsageOnDB(ctx, tx, query.UsageRecords, usage); err != nil {
				return err
			}
			return s.streamUsageReportRequestsWithRollup(ctx, tx, query.RequestLogs, timezone, granularity, requestRollup, request)
		}
		if len(window.rollupDays) > 0 {
			var rows []usageDailyRollup
			if err := tx.WithContext(ctx).Model(&usageDailyRollup{}).
				Where("timezone = ? AND bucket_day IN ?", window.timezone, window.rollupDays).
				Order("dimension, bucket_day").Find(&rows).Error; err != nil {
				return err
			}
			for _, row := range rows {
				row.BucketDay = normalizeBucketDay(row.BucketDay)
				rollup(row)
			}
		}
		for _, segment := range window.segments {
			segmentScope := query.UsageRecords
			segmentScope.CreatedAtFrom = segment.from
			segmentScope.CreatedAtBefore = segment.before
			if err := s.streamUsageReportUsageOnDB(ctx, tx, segmentScope, usage); err != nil {
				return err
			}
		}
		return s.streamUsageReportRequestsWithRollup(ctx, tx, query.RequestLogs, timezone, granularity, requestRollup, request)
	})
}

func (s *GormStore) streamUsageReportUsage(ctx context.Context, scope UsageSummaryScope, visit func(UsageRecord)) error {
	return s.streamUsageReportUsageOnDB(ctx, s.analyticsDB, scope, visit)
}

func (s *GormStore) streamUsageReportUsageOnDB(ctx context.Context, db *gorm.DB, scope UsageSummaryScope, visit func(UsageRecord)) (resultErr error) {
	snapshot := *s
	snapshot.analyticsDB = db
	query, err := applyUsageSummaryScope(db.WithContext(ctx).Model(&UsageRecord{}), s.dbDriver, scope)
	if err != nil {
		return err
	}
	rows, err := query.Select("COALESCE(project_id, '') AS project_id, COALESCE(api_key_id, '') AS api_key_id, COALESCE(attributed_user_id, '') AS attributed_user_id, COALESCE(model_name, '') AS model_name, COALESCE(provider_id, '') AS provider_id, COALESCE(provider_resource_id, '') AS provider_resource_id, input_tokens, cached_input_tokens, cache_write_tokens, cache_write5m_tokens, cache_write1h_tokens, input_audio_tokens, output_tokens, reasoning_tokens, output_audio_tokens, accepted_prediction_tokens, rejected_prediction_tokens, total_tokens, input_cost_usd, cache_read_cost_usd, cache_write_cost_usd, output_cost_usd, cost_usd, provider_cost_usd, created_at").Rows()
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var record UsageRecord
		if err := snapshot.analyticsDB.ScanRows(rows, &record); err != nil {
			return err
		}
		visit(record)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return ctx.Err()
}

func (s *GormStore) streamUsageReportRequests(ctx context.Context, scope UsageSummaryScope, visit func(UsageReportRequest)) error {
	return s.streamUsageReportRequestsOnDB(ctx, s.analyticsDB, scope, visit)
}

func (s *GormStore) streamUsageReportRequestsOnDB(ctx context.Context, db *gorm.DB, scope UsageSummaryScope, visit func(UsageReportRequest)) (resultErr error) {
	query, err := applyUsageSummaryScope(db.WithContext(ctx).Model(&RequestLog{}), s.dbDriver, scope)
	if err != nil {
		return err
	}
	rows, err := query.Where("COALESCE(project_id, '') <> ?", "admin_playground").Select("created_at, status_code, COALESCE(error_code, '') AS error_code").Rows()
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var log UsageReportRequest
		if err := db.ScanRows(rows, &log); err != nil {
			return err
		}
		visit(log)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return ctx.Err()
}
