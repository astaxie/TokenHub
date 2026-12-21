package server

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// streamUsageReportRequestsWithRollup derives coverage only from the request
// scope and published request buckets, never from usage history.
func (s *GormStore) streamUsageReportRequestsWithRollup(ctx context.Context, db *gorm.DB, scope UsageSummaryScope, timezone, granularity string, rollup func(requestDailyRollup), request func(UsageReportRequest)) error {
	if !scope.Global || granularity == "hour" {
		return s.streamUsageReportRequestsOnDB(ctx, db, scope, request)
	}
	loc, timezone, err := usageDailyLocation(timezone)
	if err != nil {
		return err
	}
	closedBefore, _, err := rollupDayBounds(time.Now(), timezone)
	if err != nil {
		return err
	}
	query := db.WithContext(ctx).Table("request_daily_rollups AS requests").Select("requests.*").
		Joins("JOIN usage_rollup_days AS days ON days.bucket_day = requests.bucket_day AND days.timezone = requests.timezone").
		Where("requests.timezone = ? AND days.status = ? AND requests.bucket_day < ?", timezone, "ready", closedBefore.In(loc).Format(bucketDayLayout))
	if !scope.CreatedAtFrom.IsZero() {
		first, _, err := rollupDayBounds(scope.CreatedAtFrom, timezone)
		if err != nil {
			return err
		}
		if first.Before(scope.CreatedAtFrom) {
			first = first.In(loc).AddDate(0, 0, 1)
		}
		query = query.Where("requests.bucket_day >= ?", first.In(loc).Format(bucketDayLayout))
	}
	if !scope.CreatedAtBefore.IsZero() {
		query = query.Where("requests.bucket_day < ?", scope.CreatedAtBefore.In(loc).Format(bucketDayLayout))
	}
	var rows []requestDailyRollup
	if err := query.Order("requests.bucket_day").Scan(&rows).Error; err != nil {
		return err
	}
	cursor := scope.CreatedAtFrom
	for _, row := range rows {
		row.BucketDay = normalizeBucketDay(row.BucketDay)
		day, err := time.ParseInLocation(bucketDayLayout, row.BucketDay, loc)
		if err != nil {
			return err
		}
		from, before, err := rollupDayBounds(day, timezone)
		if err != nil {
			return err
		}
		if cursor.IsZero() || cursor.Before(from) {
			gap := scope
			gap.CreatedAtFrom, gap.CreatedAtBefore = cursor, from
			if err := s.streamUsageReportRequestsOnDB(ctx, db, gap, request); err != nil {
				return err
			}
		}
		rollup(row)
		cursor = before
	}
	if scope.CreatedAtBefore.IsZero() || cursor.IsZero() || cursor.Before(scope.CreatedAtBefore) {
		tail := scope
		tail.CreatedAtFrom = cursor
		return s.streamUsageReportRequestsOnDB(ctx, db, tail, request)
	}
	return nil
}

type requestDailyMetrics struct {
	RequestCount int64
	SuccessCount int64
	ErrorCount   int64
	LatencySumMS int64
}

// queryRequestDailyMetrics aggregates the request logs of one closed day with the
// same filters the rollup writer uses, so validation compares like with like.
func queryRequestDailyMetrics(db *gorm.DB, from, before time.Time) (requestDailyMetrics, error) {
	var metrics requestDailyMetrics
	err := db.Model(&RequestLog{}).
		Where("created_at >= ? AND created_at < ?", from, before).
		Where("COALESCE(project_id, '') <> ?", "admin_playground").
		Select("COUNT(*) AS request_count, COALESCE(SUM(CASE WHEN status_code < 400 THEN 1 ELSE 0 END), 0) AS success_count, COALESCE(SUM(CASE WHEN " + operationalErrorSQL("") + " THEN 1 ELSE 0 END), 0) AS error_count, COALESCE(SUM(latency_ms), 0) AS latency_sum_ms").
		Scan(&metrics).Error
	return metrics, err
}

func recomputeRequestDailyRollup(tx *gorm.DB, bucketDay, timezone string, from, before time.Time) error {
	metrics, err := queryRequestDailyMetrics(tx, from, before)
	if err != nil {
		return err
	}
	if err := tx.Exec("DELETE FROM request_daily_rollups WHERE bucket_day = ? AND timezone = ?", bucketDay, timezone).Error; err != nil {
		return err
	}
	return tx.Create(&requestDailyRollup{
		BucketDay:    bucketDay,
		Timezone:     timezone,
		RequestCount: metrics.RequestCount,
		SuccessCount: metrics.SuccessCount,
		ErrorCount:   metrics.ErrorCount,
		LatencySumMS: metrics.LatencySumMS,
	}).Error
}
