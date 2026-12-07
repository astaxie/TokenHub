package server

import (
	"sort"
	"strings"
	"time"
)

type usageReportAggregate struct {
	user             AdminUser
	selectedRange    string
	end              time.Time
	location         *time.Location
	granularity      string
	earliest         time.Time
	summary          UsageSummary
	buckets          map[string]*UsageSummary
	dimensions       map[string]map[string]*UsageSummary
	projectsByID     map[string]Project
	keysByID         map[string]APIKey
	usersByID        map[string]AdminUser
	costCenters      map[string]string
	ownedKeyCount    map[string]int
	usedKeysByMember map[string]map[string]bool
}

func (s *Server) newUsageReportAggregate(user AdminUser, selectedRange string, end time.Time, location *time.Location) *usageReportAggregate {
	aggregate := &usageReportAggregate{
		user: user, selectedRange: selectedRange, end: end, location: location,
		granularity: usageReportGranularity(selectedRange, time.Time{}, end, location),
		buckets:     map[string]*UsageSummary{}, dimensions: map[string]map[string]*UsageSummary{},
		projectsByID: indexProjectsByID(s.store.ListProjects()), keysByID: map[string]APIKey{}, usersByID: map[string]AdminUser{},
		costCenters: map[string]string{}, ownedKeyCount: map[string]int{}, usedKeysByMember: map[string]map[string]bool{},
	}
	for _, dimension := range []string{"projects", "models", "providers", "provider_resources", "cost_centers", "api_keys", "members"} {
		aggregate.dimensions[dimension] = map[string]*UsageSummary{}
	}
	for _, user := range s.store.ListAdminUsers() {
		aggregate.usersByID[user.ID] = user
	}
	for _, key := range s.store.ListAPIKeys() {
		aggregate.keysByID[key.ID] = key
		owner := usageAttributionUserID(key, aggregate.projectsByID[key.ProjectID])
		if key.Status != StatusRevoked && canAttributeUsageToMember(user, aggregate.usersByID, owner) {
			aggregate.ownedKeyCount[owner]++
		}
	}
	// Resolve metadata before opening SQL cursors, including on single-connection
	// databases. Retained state grows with attribution dimensions, not requests.
	teamsByID, quotasByID := map[string]AdminResource{}, map[string]AdminResource{}
	for _, team := range s.store.ListResources("teams") {
		teamsByID[team.ID] = team
	}
	for _, quota := range s.store.ListResources("quota-policies") {
		quotasByID[quota.ID] = quota
	}
	for id, project := range aggregate.projectsByID {
		aggregate.costCenters[id] = costCenterForProject(project, teamsByID, quotasByID)
	}
	return aggregate
}

func (a *usageReportAggregate) observe(timestamp time.Time) {
	if !a.earliest.IsZero() && !timestamp.Before(a.earliest) {
		return
	}
	a.earliest = timestamp
	if a.granularity == "day" && usageReportGranularity(a.selectedRange, a.earliest, a.end, a.location) == "month" {
		monthly := map[string]*UsageSummary{}
		for date, bucket := range a.buckets {
			mergeUsageReportSummary(usageReportBucket(monthly, date[:7]+"-01"), *bucket)
		}
		a.buckets, a.granularity = monthly, "month"
	}
}

func (a *usageReportAggregate) addUsage(record UsageRecord) {
	a.observe(record.CreatedAt)
	addUsageReportTokens(&a.summary, record)
	addUsageReportTokens(usageReportBucket(a.buckets, usageReportBucketKey(record.CreatedAt, a.location, a.granularity)), record)
	member := usageReportMemberID(a.user, record, a.keysByID, a.projectsByID, a.usersByID)
	for dimension, key := range map[string]string{
		"projects": record.ProjectID, "models": record.ModelName, "providers": record.ProviderID,
		"provider_resources": record.ProviderResourceID, "cost_centers": a.costCenters[record.ProjectID],
		"api_keys": record.APIKeyID, "members": member,
	} {
		if key == "" {
			key = "unknown"
		}
		addUsageReportTokens(usageReportBucket(a.dimensions[dimension], key), record)
	}
	if a.usedKeysByMember[member] == nil {
		a.usedKeysByMember[member] = map[string]bool{}
	}
	if record.APIKeyID != "" {
		a.usedKeysByMember[member][record.APIKeyID] = true
	}
}

// addRollup folds one published rollup row: a closed day's totals for a single
// dimension, which the detail path would otherwise rebuild row by row.
func (a *usageReportAggregate) addRollup(row usageDailyRollup) {
	day, err := time.ParseInLocation("2006-01-02", row.BucketDay, a.location)
	if err != nil {
		return
	}
	a.observe(day)
	summary := usageGroupFromRollup(row).UsageSummary
	if row.Dimension == "projects" {
		// One dimension already covers every record, so its totals are the
		// global totals. Cost centers are derived from the project dimension.
		mergeUsageReportSummary(&a.summary, summary)
		mergeUsageReportSummary(usageReportBucket(a.buckets, usageReportBucketKey(day, a.location, a.granularity)), summary)
		mergeUsageReportSummary(usageReportBucket(a.dimensions["cost_centers"], usageReportDimensionKey(a.costCenters[row.ProjectID])), summary)
	}
	key := map[string]string{
		"projects":           row.ProjectID,
		"models":             row.ModelName,
		"providers":          row.ProviderID,
		"provider_resources": row.ProviderResourceID,
		"api_keys":           row.APIKeyID,
	}[row.Dimension]
	if row.Dimension == "members" {
		key = usageReportMemberID(a.user, UsageRecord{ProjectID: row.ProjectID, APIKeyID: row.APIKeyID, AttributedUserID: row.AttributedUserID}, a.keysByID, a.projectsByID, a.usersByID)
		if row.APIKeyID != "" {
			if a.usedKeysByMember[key] == nil {
				a.usedKeysByMember[key] = map[string]bool{}
			}
			a.usedKeysByMember[key][row.APIKeyID] = true
		}
	}
	mergeUsageReportSummary(usageReportBucket(a.dimensions[row.Dimension], usageReportDimensionKey(key)), summary)
}

func usageReportDimensionKey(key string) string {
	if key == "" {
		return "unknown"
	}
	return key
}

func (a *usageReportAggregate) addRequest(log UsageReportRequest) {
	a.observe(log.CreatedAt)
	bucket := usageReportBucket(a.buckets, usageReportBucketKey(log.CreatedAt, a.location, a.granularity))
	a.summary.RequestCount++
	bucket.RequestCount++
	if isOperationalError(log.StatusCode, log.ErrorCode) {
		a.summary.Errors++
		bucket.Errors++
	}
}

// addRequestRollup folds one published request rollup row, which stores the
// same whole-day counts the detail path rebuilds by streaming every log.
func (a *usageReportAggregate) addRequestRollup(row requestDailyRollup) {
	day, err := time.ParseInLocation("2006-01-02", row.BucketDay, a.location)
	if err != nil {
		return
	}
	a.observe(day)
	bucket := usageReportBucket(a.buckets, usageReportBucketKey(day, a.location, a.granularity))
	a.summary.RequestCount += row.RequestCount
	bucket.RequestCount += row.RequestCount
	a.summary.Errors += row.ErrorCount
	bucket.Errors += row.ErrorCount
}

func (a *usageReportAggregate) breakdown() map[string]any {
	return a.breakdownForVisibility(true)
}

func (a *usageReportAggregate) breakdownForVisibility(redactProviders bool) map[string]any {
	result := map[string]any{}
	for dimension, buckets := range a.dimensions {
		if redactProviders && !isPlatformAdminRole(a.user.Role) && (dimension == "providers" || dimension == "provider_resources") {
			continue
		}
		keys := make([]string, 0, len(buckets))
		for key := range buckets {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			left, right := buckets[keys[i]], buckets[keys[j]]
			if dimension == "members" {
				if left.TotalTokens != right.TotalTokens {
					return left.TotalTokens > right.TotalTokens
				}
				if left.UsageRecordCount != right.UsageRecordCount {
					return left.UsageRecordCount > right.UsageRecordCount
				}
			}
			if left.EstimatedCostUSD != right.EstimatedCostUSD {
				return left.EstimatedCostUSD > right.EstimatedCostUSD
			}
			if left.TotalTokens != right.TotalTokens {
				return left.TotalTokens > right.TotalTokens
			}
			return keys[i] < keys[j]
		})
		rows := make([]map[string]any, 0, len(keys))
		for _, key := range keys {
			bucket := buckets[key]
			row := map[string]any{
				"id": key, "request_count": bucket.UsageRecordCount, "input_tokens": bucket.InputTokens,
				"cached_input_tokens": bucket.CachedInputTokens, "cache_write_input_tokens": bucket.CacheWriteTokens,
				"cache_write_5m_input_tokens": bucket.CacheWrite5mTokens, "cache_write_1h_input_tokens": bucket.CacheWrite1hTokens,
				"input_audio_tokens": bucket.InputAudioTokens, "output_tokens": bucket.OutputTokens,
				"reasoning_output_tokens": bucket.ReasoningTokens, "output_audio_tokens": bucket.OutputAudioTokens,
				"accepted_prediction_tokens": bucket.AcceptedPredictionTokens, "rejected_prediction_tokens": bucket.RejectedPredictionTokens,
				"total_tokens": bucket.TotalTokens, "input_cost_usd": bucket.InputCostUSD,
				"cache_read_cost_usd": bucket.CacheReadCostUSD, "cache_write_cost_usd": bucket.CacheWriteCostUSD,
				"output_cost_usd": bucket.OutputCostUSD, "estimated_cost_usd": bucket.EstimatedCostUSD,
			}
			if dimension == "members" {
				row["owned_key_count"], row["used_key_count"] = a.ownedKeyCount[key], len(a.usedKeysByMember[key])
			}
			rows = append(rows, row)
		}
		result[dimension] = rows
	}
	return result
}

func usageReportMemberID(user AdminUser, record UsageRecord, keysByID map[string]APIKey, projectsByID map[string]Project, usersByID map[string]AdminUser) string {
	memberID := strings.TrimSpace(record.AttributedUserID)
	if !canAttributeUsageToMember(user, usersByID, memberID) {
		memberID = ""
	}
	if memberID == "" {
		if key, ok := keysByID[record.APIKeyID]; ok {
			candidate := usageAttributionUserID(key, projectsByID[key.ProjectID])
			if canAttributeUsageToMember(user, usersByID, candidate) {
				memberID = candidate
			}
		}
	}
	if memberID == "" {
		if project, ok := projectsByID[record.ProjectID]; ok && canAttributeUsageToMember(user, usersByID, project.OwnerUserID) {
			memberID = project.OwnerUserID
		}
	}
	if memberID == "" {
		return "unknown"
	}
	return memberID
}

func usageReportBucket(buckets map[string]*UsageSummary, key string) *UsageSummary {
	if buckets[key] == nil {
		buckets[key] = &UsageSummary{}
	}
	return buckets[key]
}

func addUsageReportTokens(summary *UsageSummary, record UsageRecord) {
	summary.UsageRecordCount++
	summary.InputTokens += record.InputTokens
	summary.CachedInputTokens += record.CachedInputTokens
	summary.CacheWriteTokens += record.CacheWriteTokens
	summary.CacheWrite5mTokens += record.CacheWrite5mTokens
	summary.CacheWrite1hTokens += record.CacheWrite1hTokens
	summary.InputAudioTokens += record.InputAudioTokens
	summary.OutputTokens += record.OutputTokens
	summary.ReasoningTokens += record.ReasoningTokens
	summary.OutputAudioTokens += record.OutputAudioTokens
	summary.AcceptedPredictionTokens += record.AcceptedPredictionTokens
	summary.RejectedPredictionTokens += record.RejectedPredictionTokens
	summary.TotalTokens += record.TotalTokens
	summary.InputCostUSD += record.InputCostUSD
	summary.CacheReadCostUSD += record.CacheReadCostUSD
	summary.CacheWriteCostUSD += record.CacheWriteCostUSD
	summary.OutputCostUSD += record.OutputCostUSD
	summary.EstimatedCostUSD += record.CostUSD
	summary.ProviderCostUSD += record.ProviderCostUSD
}

func mergeUsageReportSummary(summary *UsageSummary, other UsageSummary) {
	summary.RequestCount += other.RequestCount
	summary.UsageRecordCount += other.UsageRecordCount
	summary.InputTokens += other.InputTokens
	summary.CachedInputTokens += other.CachedInputTokens
	summary.CacheWriteTokens += other.CacheWriteTokens
	summary.CacheWrite5mTokens += other.CacheWrite5mTokens
	summary.CacheWrite1hTokens += other.CacheWrite1hTokens
	summary.InputAudioTokens += other.InputAudioTokens
	summary.OutputTokens += other.OutputTokens
	summary.ReasoningTokens += other.ReasoningTokens
	summary.OutputAudioTokens += other.OutputAudioTokens
	summary.AcceptedPredictionTokens += other.AcceptedPredictionTokens
	summary.RejectedPredictionTokens += other.RejectedPredictionTokens
	summary.TotalTokens += other.TotalTokens
	summary.InputCostUSD += other.InputCostUSD
	summary.CacheReadCostUSD += other.CacheReadCostUSD
	summary.CacheWriteCostUSD += other.CacheWriteCostUSD
	summary.OutputCostUSD += other.OutputCostUSD
	summary.EstimatedCostUSD += other.EstimatedCostUSD
	summary.ProviderCostUSD += other.ProviderCostUSD
	summary.Errors += other.Errors
}
