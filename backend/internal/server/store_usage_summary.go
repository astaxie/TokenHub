package server

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"gorm.io/gorm"
)

type UsageSummaryScope struct {
	Global            bool
	AttributedUserIDs []string
	ProjectIDs        []string
	APIKeyIDs         []string
	CreatedAtFrom     time.Time
	CreatedAtBefore   time.Time
}

type UsageSummaryQuery struct {
	UsageRecords UsageSummaryScope
	RequestLogs  UsageSummaryScope
}

type UsageSummary struct {
	RequestCount             int64
	UsageRecordCount         int64
	InputTokens              int64
	CachedInputTokens        int64
	CacheWriteTokens         int64
	CacheWrite5mTokens       int64
	CacheWrite1hTokens       int64
	InputAudioTokens         int64
	OutputTokens             int64
	ReasoningTokens          int64
	OutputAudioTokens        int64
	AcceptedPredictionTokens int64
	RejectedPredictionTokens int64
	TotalTokens              int64
	InputCostUSD             float64
	CacheReadCostUSD         float64
	CacheWriteCostUSD        float64
	OutputCostUSD            float64
	EstimatedCostUSD         float64
	ProviderCostUSD          float64
	Errors                   int64
}

func (s *GormStore) QueryUsageSummary(ctx context.Context, query UsageSummaryQuery) (UsageSummary, error) {
	summary, err := queryUsageTotalsOnDB(ctx, s.analyticsDB, s.dbDriver, query.UsageRecords)
	if err != nil {
		return UsageSummary{}, err
	}
	requestCount, errors, err := queryUsageRequestsOnDB(ctx, s.analyticsDB, s.dbDriver, query.RequestLogs)
	if err != nil {
		return UsageSummary{}, err
	}
	summary.RequestCount, summary.Errors = requestCount, errors
	return summary, nil
}

// queryUsageTotalsOnDB sums usage detail rows for one scope without request
// counts, so the rollup read path can reuse it for the days a bucket does not
// cover.
func queryUsageTotalsOnDB(ctx context.Context, db *gorm.DB, driver string, scope UsageSummaryScope) (UsageSummary, error) {
	var usage struct {
		UsageRecordCount         int64
		InputTokens              int64
		CachedInputTokens        int64
		CacheWriteTokens         int64
		CacheWrite5mTokens       int64
		CacheWrite1hTokens       int64
		InputAudioTokens         int64
		OutputTokens             int64
		ReasoningTokens          int64
		OutputAudioTokens        int64
		AcceptedPredictionTokens int64
		RejectedPredictionTokens int64
		TotalTokens              int64
		InputCostUSD             float64
		CacheReadCostUSD         float64
		CacheWriteCostUSD        float64
		OutputCostUSD            float64
		EstimatedCostUSD         float64
		ProviderCostUSD          float64
	}
	usageQuery, err := applyUsageSummaryScope(db.WithContext(ctx).Model(&UsageRecord{}), driver, scope)
	if err != nil {
		return UsageSummary{}, err
	}
	if err := usageQuery.Select(usageGroupMetrics).Scan(&usage).Error; err != nil {
		return UsageSummary{}, err
	}
	return UsageSummary{
		UsageRecordCount:         usage.UsageRecordCount,
		InputTokens:              usage.InputTokens,
		CachedInputTokens:        usage.CachedInputTokens,
		CacheWriteTokens:         usage.CacheWriteTokens,
		CacheWrite5mTokens:       usage.CacheWrite5mTokens,
		CacheWrite1hTokens:       usage.CacheWrite1hTokens,
		InputAudioTokens:         usage.InputAudioTokens,
		OutputTokens:             usage.OutputTokens,
		ReasoningTokens:          usage.ReasoningTokens,
		OutputAudioTokens:        usage.OutputAudioTokens,
		AcceptedPredictionTokens: usage.AcceptedPredictionTokens,
		RejectedPredictionTokens: usage.RejectedPredictionTokens,
		TotalTokens:              usage.TotalTokens,
		InputCostUSD:             usage.InputCostUSD,
		CacheReadCostUSD:         usage.CacheReadCostUSD,
		CacheWriteCostUSD:        usage.CacheWriteCostUSD,
		OutputCostUSD:            usage.OutputCostUSD,
		EstimatedCostUSD:         usage.EstimatedCostUSD,
		ProviderCostUSD:          usage.ProviderCostUSD,
	}, nil
}

func queryUsageRequestsOnDB(ctx context.Context, db *gorm.DB, driver string, scope UsageSummaryScope) (int64, int64, error) {
	var requests struct {
		RequestCount int64
		Errors       int64
	}
	requestQuery, err := applyUsageSummaryScope(db.WithContext(ctx).Model(&RequestLog{}), driver, scope)
	if err != nil {
		return 0, 0, err
	}
	if err := requestQuery.Select(
		"COALESCE(SUM(CASE WHEN COALESCE(project_id, '') <> ? THEN 1 ELSE 0 END), 0) AS request_count, "+
			"COALESCE(SUM(CASE WHEN COALESCE(project_id, '') <> ? AND "+operationalErrorSQL("")+" THEN 1 ELSE 0 END), 0) AS errors",
		"admin_playground",
		"admin_playground",
	).Scan(&requests).Error; err != nil {
		return 0, 0, err
	}
	return requests.RequestCount, requests.Errors, nil
}

func applyUsageSummaryScope(db *gorm.DB, driver string, scope UsageSummaryScope) (*gorm.DB, error) {
	if !scope.CreatedAtFrom.IsZero() {
		db = db.Where("created_at >= ?", scope.CreatedAtFrom)
	}
	if !scope.CreatedAtBefore.IsZero() {
		db = db.Where("created_at < ?", scope.CreatedAtBefore)
	}
	if scope.Global {
		return db, nil
	}
	conditions := make([]string, 0, 3)
	args := make([]any, 0, 4)
	if len(scope.AttributedUserIDs) > 0 {
		condition, conditionArgs, err := usageSummaryMembershipCondition(driver, "attributed_user_id", scope.AttributedUserIDs)
		if err != nil {
			return nil, err
		}
		conditions = append(conditions, condition)
		args = append(args, conditionArgs...)
	}
	if len(scope.ProjectIDs) > 0 {
		condition, conditionArgs, err := usageSummaryMembershipCondition(driver, "project_id", scope.ProjectIDs)
		if err != nil {
			return nil, err
		}
		conditions = append(conditions, condition)
		args = append(args, conditionArgs...)
	}
	if len(scope.APIKeyIDs) > 0 {
		condition, conditionArgs, err := usageSummaryMembershipCondition(driver, "api_key_id", scope.APIKeyIDs)
		if err != nil {
			return nil, err
		}
		conditions = append(conditions, condition)
		args = append(args, conditionArgs...)
	}
	if len(conditions) == 0 {
		return db.Where("1 = 0"), nil
	}
	return db.Where("("+strings.Join(conditions, " OR ")+")", args...), nil
}

func usageSummaryMembershipCondition(driver string, column string, values []string) (string, []any, error) {
	encoded, err := json.Marshal(values)
	if err != nil {
		return "", nil, err
	}
	jsonValues := string(encoded)
	if driver == "postgres" {
		return column + " IN (SELECT value FROM jsonb_array_elements_text(CAST(? AS jsonb)))", []any{jsonValues}, nil
	}
	return column + " IN (SELECT value FROM json_each(?))", []any{jsonValues}, nil
}
