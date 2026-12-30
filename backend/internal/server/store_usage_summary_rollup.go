package server

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// QueryUsageSummaryWithRollup answers the usage totals from the published daily
// rollups plus the detail segments that fill the rest of the scope, so an
// all-time summary no longer scans the whole usage table. Request counts still
// come from detail rows; only the usage side has a rollup read path.
//
// Rollup rows carry no attribution, so a restricted scope resolves no window and
// falls back to QueryUsageSummary unchanged.
func (s *GormStore) QueryUsageSummaryWithRollup(ctx context.Context, query UsageSummaryQuery, timezone string) (UsageSummary, error) {
	if !s.usageRollupEnabled {
		return s.QueryUsageSummary(ctx, query)
	}
	summary := UsageSummary{}
	err := s.withAnalyticsReadSnapshot(ctx, func(tx *gorm.DB) error {
		window, ok, err := resolveUsageRollupReadWindow(ctx, tx, query.UsageRecords, timezone, time.Now().UTC())
		if err != nil {
			return err
		}
		if ok {
			// One dimension already covers every record, so summing its
			// per-project rollup rows yields the global totals.
			groups, err := s.usageGroupsAcrossRollupWindow(ctx, tx, query.UsageRecords, window, "projects")
			if err != nil {
				return err
			}
			for _, group := range groups {
				mergeUsageReportSummary(&summary, group.UsageSummary)
			}
		} else {
			usage, err := queryUsageTotalsOnDB(ctx, tx, s.dbDriver, query.UsageRecords)
			if err != nil {
				return err
			}
			summary = usage
		}
		requestCount, errors, err := queryUsageRequestsOnDB(ctx, tx, s.dbDriver, query.RequestLogs)
		if err != nil {
			return err
		}
		summary.RequestCount, summary.Errors = requestCount, errors
		return ctx.Err()
	})
	if err != nil {
		return UsageSummary{}, err
	}
	return summary, nil
}
