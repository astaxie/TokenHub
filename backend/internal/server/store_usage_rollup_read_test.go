package server

import (
	"context"
	"math"
	"reflect"
	"testing"
	"time"
)

func TestUsageRollupReadPathMatchesDetail(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	ctx := context.Background()
	timezone := "UTC"
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	firstDay := cutoff.AddDate(0, 0, -2)
	secondDay := cutoff.AddDate(0, 0, -1)
	records := []UsageRecord{
		{ID: "first-a", ProjectID: "project-a", APIKeyID: "key-a", AttributedUserID: "user-a", ModelName: "model-a", InputTokens: 100, TotalTokens: 120, CostUSD: 0.5, ProviderCostUSD: 0.25, CreatedAt: firstDay.Add(9 * time.Hour)},
		{ID: "first-b", ProjectID: "project-a", APIKeyID: "key-b", AttributedUserID: "user-b", ModelName: "model-b", InputTokens: 7, TotalTokens: 7, CreatedAt: firstDay.Add(10 * time.Hour)},
		{ID: "second-a", ProjectID: "project-b", APIKeyID: "key-a", AttributedUserID: "user-a", ModelName: "model-a", InputTokens: 33, TotalTokens: 33, CostUSD: 0.1, CreatedAt: secondDay.Add(11 * time.Hour)},
		{ID: "today-a", ProjectID: "project-a", APIKeyID: "key-a", AttributedUserID: "user-a", ModelName: "model-a", InputTokens: 5, TotalTokens: 5, CostUSD: 1e-9, CreatedAt: cutoff.Add(time.Hour)},
	}
	for _, record := range records {
		if err := store.db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, day := range []time.Time{firstDay, secondDay} {
		if err := store.RecomputeUsageRollupDay(ctx, day, timezone); err != nil {
			t.Fatal(err)
		}
	}
	dimensions := []string{"projects", "models", "members", "api_keys", "providers", "provider_resources"}
	for _, scope := range []UsageSummaryScope{
		{Global: true},
		{Global: true, CreatedAtFrom: firstDay, CreatedAtBefore: cutoff.AddDate(0, 0, 1)},
		{APIKeyIDs: []string{"key-a"}, CreatedAtFrom: firstDay, CreatedAtBefore: cutoff.AddDate(0, 0, 1)},
	} {
		want := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
			return store.StreamUsageGroups(ctx, scope, dimensions, visit)
		})
		// Compare every dimension to the original bounded or lifetime read.
		got := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
			return store.StreamUsageGroupsWithRollup(ctx, scope, timezone, dimensions, visit)
		})
		assertUsageGroupsEqual(t, got, want)
		for dimension, groups := range got {
			for _, group := range groups {
				if group.ProviderCostUSD != 0 || group.InputCostUSD != 0 || group.CacheReadCostUSD != 0 || group.CacheWriteCostUSD != 0 || group.OutputCostUSD != 0 {
					t.Fatalf("scope %+v dimension %s exposed internal cost metrics: %+v", scope, dimension, group.UsageSummary)
				}
			}
		}
	}
}

func TestUsageRollupReadPathStitchesPublishedDayWithMissingDay(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	ctx := context.Background()
	timezone := "UTC"
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	firstDay := cutoff.AddDate(0, 0, -2)
	secondDay := cutoff.AddDate(0, 0, -1)
	for _, record := range []UsageRecord{
		{ID: "first-a", ProjectID: "project-a", InputTokens: 40, TotalTokens: 40, CreatedAt: firstDay.Add(9 * time.Hour)},
		{ID: "second-a", ProjectID: "project-a", InputTokens: 2, TotalTokens: 2, CreatedAt: secondDay.Add(9 * time.Hour)},
	} {
		if err := store.db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RecomputeUsageRollupDay(ctx, firstDay, timezone); err != nil {
		t.Fatal(err)
	}
	// The second closed day is unpublished, so the answer must stitch the
	// published first day with the missing day's detail.
	groups := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, UsageSummaryScope{Global: true}, timezone, []string{"projects"}, visit)
	})
	project := groups["projects"][usageGroupLookupKey(UsageGroup{ProjectID: "project-a", ID: "project-a"})]
	if project.InputTokens != 42 || project.UsageRecordCount != 2 {
		t.Fatalf("stitched project totals = %+v, want one published day plus one detail day", project.UsageSummary)
	}
}

func TestUsageRollupReadPathHandlesEmptyRollupTable(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	ctx := context.Background()
	timezone := "UTC"
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	firstDay := cutoff.AddDate(0, 0, -2)
	// Nothing is published yet: this is the state of a fresh install while the
	// history backfill has not closed a single day. An all-time scope asks for
	// MIN(bucket_day) from an empty table, which is NULL; the read path must
	// answer from detail rows instead of failing the whole request.
	if err := store.db.Create(&UsageRecord{ID: "first-a", ProjectID: "project-a", InputTokens: 40, TotalTokens: 40, CreatedAt: firstDay.Add(9 * time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	groups := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, UsageSummaryScope{Global: true}, timezone, []string{"projects"}, visit)
	})
	project := groups["projects"][usageGroupLookupKey(UsageGroup{ProjectID: "project-a", ID: "project-a"})]
	if project.InputTokens != 40 || project.UsageRecordCount != 1 {
		t.Fatalf("empty-rollup project totals = %+v, want the detail rows", project.UsageSummary)
	}
}

func TestUsageRollupReadPathRequiresGlobalScope(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	ctx := context.Background()
	timezone := "UTC"
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	closedDay := cutoff.AddDate(0, 0, -1)
	if err := store.db.Create(&UsageRecord{ID: "closed", ProjectID: "project-a", InputTokens: 9, TotalTokens: 9, CreatedAt: closedDay.Add(9 * time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, closedDay, timezone); err != nil {
		t.Fatal(err)
	}
	scope := UsageSummaryScope{ProjectIDs: []string{"project-a"}}
	groups := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, scope, timezone, []string{"projects"}, visit)
	})
	project := groups["projects"][usageGroupLookupKey(UsageGroup{ProjectID: "project-a", ID: "project-a"})]
	if project.InputTokens != 9 {
		t.Fatalf("restricted scope tokens = %d, want detail rows because rollups carry no attribution", project.InputTokens)
	}
}

func collectUsageGroups(t *testing.T, stream func(visit func(string, UsageGroup)) error) map[string]map[string]UsageGroup {
	t.Helper()
	groups := map[string]map[string]UsageGroup{}
	if err := stream(func(dimension string, group UsageGroup) {
		if groups[dimension] == nil {
			groups[dimension] = map[string]UsageGroup{}
		}
		groups[dimension][usageGroupLookupKey(group)] = group
	}); err != nil {
		t.Fatal(err)
	}
	return groups
}

func usageGroupLookupKey(group UsageGroup) string {
	return group.ID + "|" + usageGroupKey(group)
}

func assertUsageGroupsEqual(t *testing.T, got, want map[string]map[string]UsageGroup) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("dimension count = %d, want %d", len(got), len(want))
	}
	for dimension, wantGroups := range want {
		gotGroups := got[dimension]
		if len(gotGroups) != len(wantGroups) {
			t.Fatalf("%s group count = %d, want %d", dimension, len(gotGroups), len(wantGroups))
		}
		for key, wantGroup := range wantGroups {
			gotGroup, ok := gotGroups[key]
			if !ok {
				t.Fatalf("%s group %q missing", dimension, key)
			}
			if gotGroup.UsageSummary.UsageRecordCount != wantGroup.UsageSummary.UsageRecordCount {
				t.Fatalf("%s group %q record count = %d, want %d", dimension, key, gotGroup.UsageSummary.UsageRecordCount, wantGroup.UsageSummary.UsageRecordCount)
			}
			if gotGroup.UsageSummary.TotalTokens != wantGroup.UsageSummary.TotalTokens {
				t.Fatalf("%s group %q total tokens = %d, want %d", dimension, key, gotGroup.UsageSummary.TotalTokens, wantGroup.UsageSummary.TotalTokens)
			}
			if math.Abs(gotGroup.UsageSummary.EstimatedCostUSD-wantGroup.UsageSummary.EstimatedCostUSD) > 1e-9 {
				t.Fatalf("%s group %q cost = %v, want %v", dimension, key, gotGroup.UsageSummary.EstimatedCostUSD, wantGroup.UsageSummary.EstimatedCostUSD)
			}
			rollupOnly := gotGroup.UsageSummary
			detailOnly := wantGroup.UsageSummary
			rollupOnly.UsageRecordCount, rollupOnly.TotalTokens, rollupOnly.EstimatedCostUSD = 0, 0, 0
			detailOnly.UsageRecordCount, detailOnly.TotalTokens, detailOnly.EstimatedCostUSD = 0, 0, 0
			if !reflect.DeepEqual(rollupOnly, detailOnly) {
				t.Fatalf("%s group %q summary = %+v, want %+v", dimension, key, gotGroup.UsageSummary, wantGroup.UsageSummary)
			}
		}
	}
}

func TestUsageRollupReadPathHandlesUnattributedProjectAndEmptyRange(t *testing.T) {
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
	day := cutoff.AddDate(0, 0, -1)
	// An empty project id is the "unknown" bucket: the rollup must still carry it.
	if err := store.db.Create(&UsageRecord{ID: "orphan", ProjectID: "", InputTokens: 3, TotalTokens: 3, CreatedAt: day.Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, day, "UTC"); err != nil {
		t.Fatal(err)
	}
	groups := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, UsageSummaryScope{Global: true}, "UTC", []string{"projects"}, visit)
	})
	unknown := groups["projects"][usageGroupLookupKey(UsageGroup{ProjectID: "", ID: ""})]
	if unknown.InputTokens != 3 {
		t.Fatalf("unknown project tokens = %d, want 3 from rollup", unknown.InputTokens)
	}
	// An empty range cannot use a rollup day and must simply answer nothing.
	empty := UsageSummaryScope{Global: true, CreatedAtFrom: day.Add(time.Hour), CreatedAtBefore: day.Add(time.Hour)}
	emptyGroups := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, empty, "UTC", []string{"projects"}, visit)
	})
	if len(emptyGroups["projects"]) != 0 {
		t.Fatalf("empty range groups = %+v, want none", emptyGroups["projects"])
	}
}

func TestUsageTimeseriesWithRollupFallbackUsesLocalDays(t *testing.T) {
	for _, zone := range []struct {
		name string
		date string
	}{
		{"Asia/Shanghai", "2025-01-02"},
		{"America/New_York", "2025-03-09"}, // A 23-hour day.
		{"America/New_York", "2025-11-02"}, // A 25-hour day.
	} {
		for _, enabled := range []bool{false, true} {
			for _, allTime := range []bool{false, true} {
				name := zone.name + "/" + zone.date + "/disabled"
				if enabled {
					name = zone.name + "/" + zone.date + "/unpublished"
				}
				if allTime {
					name += "/all-time"
				}
				t.Run(name, func(t *testing.T) {
					store := NewMemoryStoreWithConfig(Config{})
					defer func() {
						if err := store.Close(); err != nil {
							t.Errorf("close store: %v", err)
						}
					}()
					store.usageRollupEnabled = enabled
					loc, err := time.LoadLocation(zone.name)
					if err != nil {
						t.Fatal(err)
					}
					start, err := time.ParseInLocation("2006-01-02", zone.date, loc)
					if err != nil {
						t.Fatal(err)
					}
					next := start.AddDate(0, 0, 1)
					before := next.Add(2 * time.Hour)
					for _, record := range []UsageRecord{
						{ID: "early", ProjectID: "project-a", InputTokens: 3, CreatedAt: start.Add(time.Hour).UTC()},
						{ID: "late", ProjectID: "project-a", InputTokens: 5, CreatedAt: next.Add(-30 * time.Minute).UTC()},
						{ID: "next", ProjectID: "project-a", InputTokens: 7, CreatedAt: next.Add(time.Hour).UTC()},
						{ID: "excluded", ProjectID: "project-a", InputTokens: 100, CreatedAt: before.UTC()},
					} {
						if err := store.db.Create(&record).Error; err != nil {
							t.Fatal(err)
						}
					}
					scope := UsageSummaryScope{Global: true, CreatedAtFrom: start.Add(30 * time.Minute).UTC(), CreatedAtBefore: before.UTC()}
					if allTime {
						scope.CreatedAtFrom = time.Time{}
					}
					days, err := store.QueryUsageTimeseriesWithRollup(t.Context(), scope, zone.name)
					if err != nil {
						t.Fatal(err)
					}
					if len(days) != 2 || days[0].Date != zone.date || days[0].InputTokens != 8 || days[0].UsageRecordCount != 2 ||
						days[1].Date != next.Format("2006-01-02") || days[1].InputTokens != 7 || days[1].UsageRecordCount != 1 {
						t.Fatalf("local fallback days = %+v, want first day 2 records/8 tokens and next day 1 record/7 tokens", days)
					}
					// Restricted scopes retain the existing UTC query, even with a non-UTC dashboard.
					scope.Global = false
					scope.ProjectIDs = []string{"project-a"}
					want, err := store.QueryUsageTimeseries(t.Context(), scope)
					if err != nil {
						t.Fatal(err)
					}
					got, err := store.QueryUsageTimeseriesWithRollup(t.Context(), scope, zone.name)
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("restricted fallback = %+v, want unchanged UTC days %+v", got, want)
					}
				})
			}
		}
	}
}

func TestUsageTimeseriesWithRollupIncludesFutureDetail(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	ctx := context.Background()
	now := time.Now().UTC()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	closedDay := todayStart.AddDate(0, 0, -2)
	future := now.AddDate(0, 0, 1)
	for _, record := range []UsageRecord{
		{ID: "closed", ProjectID: "project-a", InputTokens: 3, TotalTokens: 3, CreatedAt: closedDay.Add(time.Hour)},
		{ID: "today", ProjectID: "project-a", InputTokens: 5, TotalTokens: 5, CreatedAt: now.Add(-time.Minute)},
		{ID: "future", ProjectID: "project-a", InputTokens: 7, TotalTokens: 7, CreatedAt: future},
	} {
		if err := store.db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RecomputeUsageRollupDay(ctx, closedDay, "UTC"); err != nil {
		t.Fatal(err)
	}
	scope := UsageSummaryScope{Global: true}
	want, err := store.QueryUsageTimeseries(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.QueryUsageTimeseriesWithRollup(ctx, scope, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rollup timeseries = %+v, want detail timeseries %+v", got, want)
	}
}

func TestUsageGroupKeyDistinguishesEmbeddedSeparator(t *testing.T) {
	left := UsageGroup{ProjectID: "a", AttributedUserID: "\x1fb\x1f", APIKeyID: "c"}
	right := UsageGroup{ProjectID: "a\x1f", AttributedUserID: "b\x1f", APIKeyID: "c"}
	if usageGroupKey(left) == usageGroupKey(right) {
		t.Fatalf("distinct member tuples share usage group key %q", usageGroupKey(left))
	}
	groups := map[string]UsageGroup{}
	mergeUsageGroup(groups, left)
	mergeUsageGroup(groups, right)
	if len(groups) != 2 {
		t.Fatalf("merged groups = %+v, want two separate member tuples", groups)
	}
}

func TestUsageTimeseriesWithRollupLabelsDashboardLocalDays(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	ctx := context.Background()
	timezone := "Asia/Shanghai"
	location, _, err := usageDailyLocation(timezone)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	localToday := now.In(location)
	todayStart := time.Date(localToday.Year(), localToday.Month(), localToday.Day(), 0, 0, 0, 0, location)
	yesterdayStart := todayStart.AddDate(0, 0, -1)
	records := []UsageRecord{
		// Late local evening yesterday; the UTC calendar day is already different.
		{ID: "closed", ProjectID: "project-a", InputTokens: 5, TotalTokens: 5, CreatedAt: todayStart.Add(-2 * time.Hour).UTC()},
		{ID: "today", ProjectID: "project-a", InputTokens: 7, TotalTokens: 7, CreatedAt: todayStart.Add(time.Hour).UTC()},
	}
	for _, record := range records {
		if err := store.db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RecomputeUsageRollupDay(ctx, yesterdayStart, timezone); err != nil {
		t.Fatal(err)
	}
	scope := UsageSummaryScope{Global: true, CreatedAtFrom: yesterdayStart, CreatedAtBefore: todayStart.AddDate(0, 0, 1)}
	days, err := store.QueryUsageTimeseriesWithRollup(ctx, scope, timezone)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{yesterdayStart.Format("2006-01-02"): 5, todayStart.Format("2006-01-02"): 7}
	if len(days) != len(want) {
		t.Fatalf("days = %+v, want %d entries", days, len(want))
	}
	for _, day := range days {
		tokens, ok := want[day.Date]
		if !ok {
			t.Fatalf("unexpected local day %q in %+v", day.Date, days)
		}
		if day.InputTokens != tokens {
			t.Fatalf("day %q tokens = %d, want %d", day.Date, day.InputTokens, tokens)
		}
	}
}
