package server

import (
	"context"
	"time"
)

const maximumUsageQueryDuration = 10 * time.Second

func (s *Server) usageSummaryForUser(ctx context.Context, user AdminUser) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, maximumUsageQueryDuration)
	defer cancel()
	s = s.usageQueryServer(ctx)
	summary, err := s.store.QueryUsageSummaryWithRollup(ctx, s.usageSummaryQueryForUser(user), s.dashboardTimezone())
	if err != nil {
		return nil, err
	}
	return usageSummaryPayload(summary), nil
}

func usageSummaryPayload(summary UsageSummary) map[string]any {
	return map[string]any{
		"request_count":               summary.RequestCount,
		"usage_record_count":          summary.UsageRecordCount,
		"input_tokens":                summary.InputTokens,
		"cached_input_tokens":         summary.CachedInputTokens,
		"cache_write_input_tokens":    summary.CacheWriteTokens,
		"cache_write_5m_input_tokens": summary.CacheWrite5mTokens,
		"cache_write_1h_input_tokens": summary.CacheWrite1hTokens,
		"input_audio_tokens":          summary.InputAudioTokens,
		"output_tokens":               summary.OutputTokens,
		"reasoning_output_tokens":     summary.ReasoningTokens,
		"output_audio_tokens":         summary.OutputAudioTokens,
		"accepted_prediction_tokens":  summary.AcceptedPredictionTokens,
		"rejected_prediction_tokens":  summary.RejectedPredictionTokens,
		"total_tokens":                summary.TotalTokens,
		"input_cost_usd":              summary.InputCostUSD,
		"cache_read_cost_usd":         summary.CacheReadCostUSD,
		"cache_write_cost_usd":        summary.CacheWriteCostUSD,
		"output_cost_usd":             summary.OutputCostUSD,
		"estimated_cost_usd":          summary.EstimatedCostUSD,
		"errors":                      summary.Errors,
	}
}

func (s *Server) usageSummaryQueryForUser(user AdminUser) UsageSummaryQuery {
	if s.canViewGlobalOperations(user) {
		global := UsageSummaryScope{Global: true}
		return UsageSummaryQuery{UsageRecords: global, RequestLogs: global}
	}

	apiKeyIDs := trueMapKeys(s.visibleAPIKeyIDSet(user))
	usageScope := UsageSummaryScope{
		AttributedUserIDs: usageAttributedUserIDs(user, s.store.ListAdminUsers()),
		APIKeyIDs:         apiKeyIDs,
	}
	requestScope := UsageSummaryScope{APIKeyIDs: apiKeyIDs}
	if normalizeAdminRole(user.Role) == "team_leader" {
		projectIDs := trueMapKeys(s.visibleProjectIDSet(user))
		usageScope.ProjectIDs = projectIDs
		requestScope.ProjectIDs = projectIDs
	}
	return UsageSummaryQuery{UsageRecords: usageScope, RequestLogs: requestScope}
}

func usageAttributedUserIDs(user AdminUser, users []AdminUser) []string {
	if normalizeAdminRole(user.Role) != "team_leader" {
		if user.ID == "" {
			return nil
		}
		return []string{user.ID}
	}
	usersByID := make(map[string]AdminUser, len(users))
	for _, item := range users {
		usersByID[item.ID] = item
	}
	ids := make([]string, 0, len(users))
	for _, item := range users {
		if canAttributeUsageToMember(user, usersByID, item.ID) {
			ids = append(ids, item.ID)
		}
	}
	return ids
}

// usageQueryServer scopes metadata and permission reads to the same deadline as
// the analytics queries. Keep this view limited to read-only usage helpers so no
// server mutexes or background workers are copied.
func (s *Server) usageQueryServer(ctx context.Context) *Server {
	if store, ok := s.store.(*GormStore); ok {
		return &Server{store: store.WithContext(ctx), config: s.config}
	}
	return s
}
