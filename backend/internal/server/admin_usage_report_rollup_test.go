package server

import (
	"context"
	"net/http"
	"reflect"
	"testing"
	"time"
)

func TestUsageReportRollupMatchesDetail(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	ctx := context.Background()
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	firstDay := cutoff.AddDate(0, 0, -2)
	secondDay := cutoff.AddDate(0, 0, -1)
	records := []UsageRecord{
		{ID: "first-a", ProjectID: "project-a", APIKeyID: "key-a", AttributedUserID: "user-a", ModelName: "model-a", InputTokens: 100, OutputTokens: 20, TotalTokens: 120, CostUSD: 0.5, InputCostUSD: 0.3, OutputCostUSD: 0.15, CacheReadCostUSD: 0.04, CacheWriteCostUSD: 0.01, ProviderCostUSD: 0.25, CreatedAt: firstDay.Add(9 * time.Hour)},
		{ID: "first-b", ProjectID: "project-a", APIKeyID: "key-b", AttributedUserID: "user-b", ModelName: "model-b", InputTokens: 7, TotalTokens: 7, CostUSD: 0.02, InputCostUSD: 0.02, CreatedAt: firstDay.Add(10 * time.Hour)},
		{ID: "second-a", ProjectID: "project-b", APIKeyID: "key-a", AttributedUserID: "user-a", ModelName: "model-a", InputTokens: 33, TotalTokens: 33, CostUSD: 0.1, InputCostUSD: 0.06, OutputCostUSD: 0.04, CreatedAt: secondDay.Add(11 * time.Hour)},
		{ID: "today-a", ProjectID: "project-a", APIKeyID: "key-a", AttributedUserID: "user-a", ModelName: "model-a", InputTokens: 5, TotalTokens: 5, CostUSD: 1e-9, InputCostUSD: 1e-9, CreatedAt: cutoff.Add(time.Hour)},
	}
	for _, record := range records {
		if err := store.db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
	}
	logs := []RequestLog{
		usageSummaryLog("log-first-a", "project-a", "key-a", "user-a", http.StatusOK, firstDay.Add(9*time.Hour)),
		usageSummaryLog("log-first-b", "project-a", "key-b", "user-b", http.StatusOK, firstDay.Add(10*time.Hour)),
		usageSummaryLog("log-second-a", "project-b", "key-a", "user-a", http.StatusInternalServerError, secondDay.Add(11*time.Hour)),
		usageSummaryLog("log-today-a", "project-a", "key-a", "user-a", http.StatusOK, cutoff.Add(time.Hour)),
	}
	for index := range logs {
		logs[index].CommitSequence = int64(index + 1)
	}
	if err := store.db.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}
	server := New(store)
	user := AdminUser{Role: "admin"}
	detailReport, err := server.usageReportForUser(ctx, user, "7d", now)
	if err != nil {
		t.Fatal(err)
	}
	detailAll, err := server.usageReportForUser(ctx, user, "all", now)
	if err != nil {
		t.Fatal(err)
	}
	store.usageRollupEnabled = true
	// Publish only the days that hold records. The empty days in between are
	// unpublished and must be stitched from detail segments without changing the
	// report, which is exactly what a partial history backfill looks like.
	for _, day := range []time.Time{firstDay, secondDay} {
		if err := store.RecomputeUsageRollupDay(ctx, day, "UTC"); err != nil {
			t.Fatal(err)
		}
	}
	rollupReport, err := server.usageReportForUser(ctx, user, "7d", now)
	if err != nil {
		t.Fatal(err)
	}
	assertUsageReportRollupMatchesDetail(t, detailReport, rollupReport)
	rollupAll, err := server.usageReportForUser(ctx, user, "all", now)
	if err != nil {
		t.Fatal(err)
	}
	assertUsageReportRollupMatchesDetail(t, detailAll, rollupAll)
	if rollupAll["window_start"] != detailAll["window_start"] || rollupAll["granularity"] != detailAll["granularity"] {
		t.Fatalf("all-time rollup window/granularity = %v/%v, want %v/%v", rollupAll["window_start"], rollupAll["granularity"], detailAll["window_start"], detailAll["granularity"])
	}
}

func TestUsageReportRollupBackfillMatchesDetailAcrossSkippedMidnight(t *testing.T) {
	store := NewMemoryStore()
	t.Cleanup(func() { _ = store.Close() })
	timezone := "America/Santiago"
	store.CreateResource("settings", AdminResource{ID: gatewaySettingsID, Status: StatusActive, Fields: map[string]any{dashboardTimezoneField: timezone}})
	now := mustParseUsageReportTime(t, "2026-09-10T12:00:00Z")
	for _, record := range []struct {
		id     string
		tokens int64
		at     string
	}{
		{id: "before-transition", tokens: 1, at: "2026-09-05T04:30:00Z"},
		{id: "folded-midnight", tokens: 2, at: "2026-09-06T03:30:00Z"},
		{id: "transition-day", tokens: 4, at: "2026-09-06T04:30:00Z"},
		{id: "after-transition", tokens: 8, at: "2026-09-07T02:30:00Z"},
		{id: "next-morning", tokens: 16, at: "2026-09-07T03:30:00Z"},
	} {
		usage := UsageRecord{
			ID: record.id, ProjectID: "project-a", ModelName: "model-a",
			InputTokens: record.tokens, TotalTokens: record.tokens,
			CreatedAt: mustParseUsageReportTime(t, record.at),
		}
		if err := store.db.Create(&usage).Error; err != nil {
			t.Fatal(err)
		}
	}
	server := New(store)
	user := AdminUser{Role: "admin"}
	ctx := context.Background()
	detail, err := server.usageReportForUser(ctx, user, "7d", now)
	if err != nil {
		t.Fatal(err)
	}
	assertSantiagoReportSummary(t, detail, 31, 5)
	partialScope := UsageSummaryScope{
		Global:          true,
		CreatedAtFrom:   mustParseUsageReportTime(t, "2026-09-05T04:30:00Z"),
		CreatedAtBefore: mustParseUsageReportTime(t, "2026-09-09T03:00:00Z"),
	}
	partialDetail, err := store.QueryUsageTimeseriesWithRollup(ctx, partialScope, timezone)
	if err != nil {
		t.Fatal(err)
	}
	store.usageRollupEnabled = true
	target, err := usageRollupTarget(now, timezone)
	if err != nil {
		t.Fatal(err)
	}
	// Run the real scheduler cutoff through history: skipped midnights used to
	// duplicate one date and skip its neighbor during backfill.
	if _, err := store.runUsageRollupBacklog(ctx, timezone, target.AddDate(0, 0, 1), 90); err != nil {
		t.Fatal(err)
	}
	rolled, err := server.usageReportForUser(ctx, user, "7d", now)
	if err != nil {
		t.Fatal(err)
	}
	assertSantiagoReportSummary(t, rolled, 31, 5)
	assertUsageReportRollupMatchesDetail(t, detail, rolled)
	partialRolled, err := store.QueryUsageTimeseriesWithRollup(ctx, partialScope, timezone)
	if err != nil {
		t.Fatal(err)
	}
	nonEmpty := func(days []UsageDay) []UsageDay {
		result := make([]UsageDay, 0, len(days))
		for _, day := range days {
			if day.UsageRecordCount > 0 || day.TotalTokens > 0 {
				result = append(result, day)
			}
		}
		return result
	}
	if !reflect.DeepEqual(nonEmpty(partialRolled), nonEmpty(partialDetail)) {
		t.Fatalf("partial-window timeseries across skipped midnight = %+v, want detail %+v", nonEmpty(partialRolled), nonEmpty(partialDetail))
	}
}

func assertSantiagoReportSummary(t *testing.T, report map[string]any, tokens, records int64) {
	t.Helper()
	summary := report["summary"].(map[string]any)
	if summary["total_tokens"] != tokens || summary["usage_record_count"] != records {
		t.Fatalf("summary total tokens/records = %v/%v, want %d/%d",
			summary["total_tokens"], summary["usage_record_count"], tokens, records)
	}
}

func TestUsageReportRequestRollupsUseIndependentCoverage(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	ctx := context.Background()
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	first := cutoff.AddDate(0, 0, -3)
	published := cutoff.AddDate(0, 0, -1)
	if err := store.db.Create(&UsageRecord{ID: "later-usage", ProjectID: "project-a", CreatedAt: published.Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	for i, day := range []time.Time{first, first.AddDate(0, 0, 1), published, now.Add(-time.Minute)} {
		log := usageSummaryLog(day.Format(time.RFC3339Nano), "project-a", "key-a", "user-a", http.StatusInternalServerError, day)
		log.CommitSequence = int64(i + 1)
		if err := store.db.Create(&log).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RecomputeUsageRollupDay(ctx, published, "UTC"); err != nil {
		t.Fatal(err)
	}
	store.usageRollupEnabled = true
	for _, granularity := range []string{"day", "month", "hour"} {
		for _, restricted := range []bool{false, true} {
			scope := UsageSummaryScope{Global: !restricted}
			if restricted {
				scope.AttributedUserIDs = []string{"user-a"}
			}
			query := UsageSummaryQuery{UsageRecords: scope, RequestLogs: scope}
			var details, rolled, errors int64
			err := store.StreamUsageReportWithRollup(ctx, query, "UTC", granularity,
				func(usageDailyRollup) {}, func(row requestDailyRollup) { rolled += row.RequestCount; errors += row.ErrorCount },
				func(UsageRecord) {}, func(row UsageReportRequest) {
					details++
					if row.StatusCode >= 500 {
						errors++
					}
				}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if details+rolled != 4 || errors != 4 {
				t.Fatalf("granularity=%s restricted=%v: detail=%d rollup=%d errors=%d, want 4 requests/errors", granularity, restricted, details, rolled, errors)
			}
			if granularity != "hour" && !restricted && rolled != 1 {
				t.Fatalf("published request bucket not used: rolled=%d", rolled)
			}
		}
	}
	// Pending request buckets must fall back to logs without changing totals.
	if err := store.db.Model(&usageRollupDay{}).Where("bucket_day = ?", published.Format(bucketDayLayout)).Update("status", "pending").Error; err != nil {
		t.Fatal(err)
	}
	var fallbackCount int64
	global := UsageSummaryScope{Global: true}
	if err := store.StreamUsageReportWithRollup(ctx, UsageSummaryQuery{UsageRecords: global, RequestLogs: global}, "UTC", "day",
		func(usageDailyRollup) {}, func(requestDailyRollup) { t.Fatal("pending request bucket was used") }, func(UsageRecord) {}, func(UsageReportRequest) { fallbackCount++ }, nil); err != nil {
		t.Fatal(err)
	}
	if fallbackCount != 4 {
		t.Fatalf("pending fallback count = %d, want 4", fallbackCount)
	}
	if err := store.RecomputeUsageRollupDay(ctx, published, "UTC"); err != nil {
		t.Fatal(err)
	}
	// Republish the request-only day after deleting its usage records.
	if err := store.db.Where("1 = 1").Delete(&UsageRecord{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, published, "UTC"); err != nil {
		t.Fatal(err)
	}
	var requestOnlyCount int64
	if err := store.StreamUsageReportWithRollup(ctx, UsageSummaryQuery{UsageRecords: global, RequestLogs: global}, "UTC", "day",
		func(usageDailyRollup) {}, func(row requestDailyRollup) { requestOnlyCount += row.RequestCount }, func(UsageRecord) {}, func(UsageReportRequest) { requestOnlyCount++ }, nil); err != nil {
		t.Fatal(err)
	}
	if requestOnlyCount != 4 {
		t.Fatalf("request-only history count = %d, want 4", requestOnlyCount)
	}
	var count int64
	scope := UsageSummaryScope{Global: true, CreatedAtFrom: published.Add(time.Minute), CreatedAtBefore: published.Add(2 * time.Hour)}
	if err := store.StreamUsageReportWithRollup(ctx, UsageSummaryQuery{UsageRecords: UsageSummaryScope{Global: true}, RequestLogs: scope}, "UTC", "day",
		func(usageDailyRollup) {}, func(row requestDailyRollup) { count += row.RequestCount }, func(UsageRecord) {}, func(UsageReportRequest) { count++ }, nil); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("partial request scope included out-of-range bucket: %d", count)
	}
}

func TestUsageReportEmptyRequestRollupKeepsWindowEmpty(t *testing.T) {
	store := NewMemoryStore()
	t.Cleanup(func() { _ = store.Close() })
	server := &Server{store: store}
	now := time.Now().UTC()
	aggregate := server.newUsageReportAggregate(AdminUser{Role: "admin"}, "all", now, time.UTC)
	aggregate.addRequestRollup(requestDailyRollup{BucketDay: now.AddDate(0, 0, -100).Format(bucketDayLayout)})
	if !aggregate.earliest.IsZero() || len(aggregate.buckets) != 0 || aggregate.granularity != "day" {
		t.Fatalf("empty bucket changed report history: earliest=%s buckets=%v granularity=%s", aggregate.earliest, aggregate.buckets, aggregate.granularity)
	}
}

func assertUsageCostFieldsEqual(t *testing.T, label string, actual, expected map[string]any) {
	t.Helper()
	for _, key := range []string{"input_cost_usd", "cache_read_cost_usd", "cache_write_cost_usd", "output_cost_usd", "provider_cost_usd"} {
		if _, ok := actual[key]; ok {
			t.Fatalf("%s.%s unexpectedly exposed", label, key)
		}
		if _, ok := expected[key]; ok {
			t.Fatalf("%s.%s unexpectedly exposed by detail path", label, key)
		}
	}
}

func assertUsageReportRollupMatchesDetail(t *testing.T, want, got map[string]any) {
	t.Helper()
	assertUsageSummaryEqual(t, got["summary"].(map[string]any), want["summary"].(map[string]any))
	assertUsageCostFieldsEqual(t, "summary", got["summary"].(map[string]any), want["summary"].(map[string]any))
	byID := func(rows []map[string]any) map[string]map[string]any {
		result := map[string]map[string]any{}
		for _, row := range rows {
			result[row["id"].(string)] = row
		}
		return result
	}
	wantBreakdown := want["breakdown"].(map[string]any)
	gotBreakdown := got["breakdown"].(map[string]any)
	if len(gotBreakdown) != len(wantBreakdown) {
		t.Fatalf("breakdown dimensions = %d, want %d", len(gotBreakdown), len(wantBreakdown))
	}
	for dimension, wantRows := range wantBreakdown {
		wantByID := byID(wantRows.([]map[string]any))
		gotByID := byID(gotBreakdown[dimension].([]map[string]any))
		if len(gotByID) != len(wantByID) {
			t.Fatalf("%s breakdown rows = %d, want %d", dimension, len(gotByID), len(wantByID))
		}
		for id, wantRow := range wantByID {
			gotRow, ok := gotByID[id]
			if !ok {
				t.Fatalf("%s breakdown is missing %q", dimension, id)
			}
			for _, key := range []string{"request_count", "total_tokens", "output_tokens", "estimated_cost_usd"} {
				if usageSummaryNumber(t, gotRow[key]) != usageSummaryNumber(t, wantRow[key]) {
					t.Fatalf("%s[%s].%s = %v, want %v", dimension, id, key, gotRow[key], wantRow[key])
				}
			}
			assertUsageCostFieldsEqual(t, dimension+"["+id+"]", gotRow, wantRow)
		}
	}
	wantSeries := want["timeseries"].([]map[string]any)
	gotSeries := got["timeseries"].([]map[string]any)
	if len(gotSeries) != len(wantSeries) {
		t.Fatalf("timeseries points = %d, want %d", len(gotSeries), len(wantSeries))
	}
	for index, wantPoint := range wantSeries {
		gotPoint := gotSeries[index]
		if gotPoint["date"] != wantPoint["date"] {
			t.Fatalf("timeseries[%d].date = %v, want %v", index, gotPoint["date"], wantPoint["date"])
		}
		for _, key := range []string{"request_count", "total_tokens", "estimated_cost_usd"} {
			if usageSummaryNumber(t, gotPoint[key]) != usageSummaryNumber(t, wantPoint[key]) {
				t.Fatalf("timeseries[%s].%s = %v, want %v", wantPoint["date"], key, gotPoint[key], wantPoint[key])
			}
		}
	}
}
