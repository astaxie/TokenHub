package server

import (
	"context"
	"testing"
	"time"
)

func TestUsageSummaryWithRollupMatchesClosedDayDetail(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	ctx := context.Background()
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	closed := cutoff.AddDate(0, 0, -2)
	records := []UsageRecord{
		usageSummaryRecord("summary_rollup_closed", "prj_rollup", "key_rollup", "usr_rollup", 100, closed.Add(9*time.Hour)),
		usageSummaryRecord("summary_rollup_today", "prj_rollup", "key_rollup", "usr_rollup", 25, cutoff.Add(time.Hour)),
		// All-history queries retain rows whose timestamps exceed the wall clock,
		// including when the unbounded tail joins an unpublished day.
		usageSummaryRecord("summary_rollup_future", "prj_rollup", "key_rollup", "usr_rollup", 50, now.AddDate(0, 0, 1)),
	}
	if err := store.db.Create(&records).Error; err != nil {
		t.Fatal(err)
	}
	logs := []RequestLog{
		usageSummaryLog("summary_rollup_closed", "prj_rollup", "key_rollup", "usr_rollup", 200, closed.Add(9*time.Hour)),
	}
	if err := store.db.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}
	query := UsageSummaryQuery{
		UsageRecords: UsageSummaryScope{Global: true},
		RequestLogs:  UsageSummaryScope{Global: true},
	}
	want, err := store.QueryUsageSummary(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, closed, "UTC"); err != nil {
		t.Fatal(err)
	}
	got, err := store.QueryUsageSummaryWithRollup(ctx, query, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("summary with rollup = %+v, want detail summary %+v", got, want)
	}
}

func TestUsageSummaryWithRollupKeepsRestrictedScopesOnDetail(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	ctx := context.Background()
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	closed := cutoff.AddDate(0, 0, -1)
	records := []UsageRecord{
		usageSummaryRecord("summary_rollup_visible", "prj_rollup", "key_rollup", "usr_visible", 100, closed.Add(9*time.Hour)),
		usageSummaryRecord("summary_rollup_other", "prj_rollup", "key_rollup", "usr_other", 50, closed.Add(10*time.Hour)),
	}
	if err := store.db.Create(&records).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, closed, "UTC"); err != nil {
		t.Fatal(err)
	}
	global, err := store.QueryUsageSummaryWithRollup(ctx, UsageSummaryQuery{
		UsageRecords: UsageSummaryScope{Global: true},
	}, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if global.UsageRecordCount != 2 || global.InputTokens != 150 {
		t.Fatalf("global rollup summary = %+v, want both closed days", global)
	}
	restricted, err := store.QueryUsageSummaryWithRollup(ctx, UsageSummaryQuery{
		UsageRecords: UsageSummaryScope{AttributedUserIDs: []string{"usr_visible"}},
	}, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	// Restricted viewers must not inherit global totals from ready rollups.
	if restricted.UsageRecordCount != 1 || restricted.InputTokens != 100 {
		t.Fatalf("restricted rollup summary = %+v, want visible detail only", restricted)
	}
}
