package server

import (
	"context"
	"testing"
	"time"
)

// TestUsageRollupTimezoneSwitchMatchesDetail rewrites the published buckets after
// the dashboard timezone changes and checks the new buckets still equal the
// detail rows they were built from.
func TestUsageRollupTimezoneSwitchMatchesDetail(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	ctx := context.Background()
	location, _, err := usageDailyLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	local := now.In(location)
	todayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	yesterdayStart := todayStart.AddDate(0, 0, -1)
	records := []UsageRecord{
		// Both records sit on the same Tokyo day but on two different UTC days.
		{ID: "morning", ProjectID: "project-a", InputTokens: 5, TotalTokens: 5, CreatedAt: yesterdayStart.Add(10 * time.Hour).UTC()},
		{ID: "evening", ProjectID: "project-a", InputTokens: 7, TotalTokens: 7, CreatedAt: yesterdayStart.Add(23 * time.Hour).UTC()},
	}
	for _, record := range records {
		if err := store.db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RecomputeUsageRollupDay(ctx, yesterdayStart, "Asia/Tokyo"); err != nil {
		t.Fatal(err)
	}
	tokyoScope := UsageSummaryScope{Global: true, CreatedAtFrom: yesterdayStart.UTC(), CreatedAtBefore: todayStart.UTC()}
	tokyoGroups := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, tokyoScope, "Asia/Tokyo", []string{"projects"}, visit)
	})
	if got := tokyoGroups["projects"][usageGroupLookupKey(UsageGroup{ProjectID: "project-a", ID: "project-a"})].InputTokens; got != 12 {
		t.Fatalf("Tokyo day tokens = %d, want 12", got)
	}

	// Switching to UTC invalidates the Tokyo bucket; reads must fall back to
	// detail until the UTC days are republished.
	if err := store.pruneUsageRollupsForOtherTimezones(ctx, "UTC"); err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		day := record.CreatedAt.UTC()
		day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
		if err := store.RecomputeUsageRollupDay(ctx, day, "UTC"); err != nil {
			t.Fatal(err)
		}
	}
	utcFrom := time.Date(records[0].CreatedAt.Year(), records[0].CreatedAt.Month(), records[0].CreatedAt.Day(), 0, 0, 0, 0, time.UTC)
	utcScope := UsageSummaryScope{Global: true, CreatedAtFrom: utcFrom, CreatedAtBefore: utcFrom.AddDate(0, 0, 2)}
	detail := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroups(ctx, utcScope, []string{"projects"}, visit)
	})
	rebuilt := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, utcScope, "UTC", []string{"projects"}, visit)
	})
	assertUsageGroupsEqual(t, rebuilt, detail)
}
