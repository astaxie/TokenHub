package server

import (
	"context"
	"testing"
	"time"
)

func TestUsageRollupBacklogFillsNewestMissingDayFirst(t *testing.T) {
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
	days := []time.Time{cutoff.AddDate(0, 0, -3), cutoff.AddDate(0, 0, -2), cutoff.AddDate(0, 0, -1)}
	for index, day := range days {
		if err := store.db.Create(&UsageRecord{
			ID:          "record-" + day.Format("2006-01-02"),
			ProjectID:   "project-a",
			InputTokens: int64(10 * (index + 1)),
			TotalTokens: int64(10 * (index + 1)),
			CreatedAt:   day.Add(9 * time.Hour),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RecomputeUsageRollupDay(ctx, days[2], timezone); err != nil {
		t.Fatal(err)
	}
	missing, err := store.missingUsageRollupDays(ctx, timezone, cutoff, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 2 || !missing[0].Equal(days[1]) || !missing[1].Equal(days[0]) {
		t.Fatalf("missing days = %v, want newest-first %v %v", missing, days[1], days[0])
	}
	filled, err := store.runUsageRollupBacklog(ctx, timezone, cutoff, 1)
	if err != nil {
		t.Fatal(err)
	}
	if filled != 1 {
		t.Fatalf("backfilled = %d, want 1", filled)
	}
	if _, err := store.rollupGroupsForDay(ctx, days[1].Format("2006-01-02"), timezone, "projects"); err != nil {
		t.Fatal(err)
	}
	remaining, err := store.missingUsageRollupDays(ctx, timezone, cutoff, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || !remaining[0].Equal(days[0]) {
		t.Fatalf("remaining missing days = %v, want only %v", remaining, days[0])
	}
}

func TestUsageRollupBacklogValidatesBeforePublishing(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	ctx := context.Background()
	cutoff := time.Now().UTC().Truncate(24 * time.Hour)
	day := cutoff.AddDate(0, 0, -1)
	if err := store.db.Create(&UsageRecord{ID: "record", ProjectID: "project-a", InputTokens: 12, TotalTokens: 12, CreatedAt: day.Add(9 * time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	// Corrupt a generated row inside the transaction: validation must reject it
	// before a ready marker can expose it to readers.
	if err := store.db.Exec(`CREATE TRIGGER corrupt_rollup AFTER INSERT ON usage_daily_rollups
		WHEN NEW.dimension = 'projects' BEGIN
		UPDATE usage_daily_rollups SET input_tokens = input_tokens + 1
		WHERE bucket_day = NEW.bucket_day AND timezone = NEW.timezone AND dimension = NEW.dimension;
		END`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.runUsageRollupBacklog(ctx, "UTC", cutoff, 1); err == nil {
		t.Fatal("corrupted backfill should fail validation")
	}
	var ready, rows int64
	if err := store.db.Model(&usageRollupDay{}).Where("status = ?", "ready").Count(&ready).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Model(&usageDailyRollup{}).Count(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if ready != 0 || rows != 0 {
		t.Fatalf("failed validation published ready=%d rows=%d", ready, rows)
	}
	groups := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, UsageSummaryScope{Global: true}, "UTC", []string{"projects"}, visit)
	})
	if groups["projects"][usageGroupLookupKey(UsageGroup{ProjectID: "project-a", ID: "project-a"})].InputTokens != 12 {
		t.Fatalf("detail fallback after failed validation = %+v", groups)
	}
	if err := store.db.Exec("DROP TRIGGER corrupt_rollup").Error; err != nil {
		t.Fatal(err)
	}
	filled, err := store.runUsageRollupBacklog(ctx, "UTC", cutoff, 1)
	if err != nil || filled != 1 {
		t.Fatalf("retry backfill = (%d, %v), want (1, nil)", filled, err)
	}
	mismatches, err := store.ValidateUsageRollupDay(ctx, day, "UTC")
	if err != nil || len(mismatches) != 0 {
		t.Fatalf("validated retry = (%+v, %v), want no mismatch", mismatches, err)
	}
}

func TestValidateUsageRollupDayReportsDrift(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	ctx := context.Background()
	timezone := "UTC"
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	day := cutoff.AddDate(0, 0, -1)
	if err := store.db.Create(&UsageRecord{ID: "published", ProjectID: "project-a", InputTokens: 12, TotalTokens: 12, CostUSD: 0.25, CreatedAt: day.Add(9 * time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, day, timezone); err != nil {
		t.Fatal(err)
	}
	mismatches, err := store.ValidateUsageRollupDay(ctx, day, timezone)
	if err != nil {
		t.Fatal(err)
	}
	if len(mismatches) != 0 {
		t.Fatalf("mismatches after recompute = %+v, want none", mismatches)
	}
	// Simulate an out-of-band write that bypasses the transactional invalidation hook.
	if err := store.db.Exec("INSERT INTO usage_records (id, project_id, input_tokens, total_tokens, created_at) VALUES (?, ?, ?, ?, ?)", "late", "project-a", 5, 5, day.Add(10*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	mismatches, err = store.ValidateUsageRollupDay(ctx, day, timezone)
	if err != nil {
		t.Fatal(err)
	}
	if len(mismatches) == 0 {
		t.Fatal("mismatches after late write = none, want the projects dimension to drift")
	}
}

func TestValidateUsageRollupDayReportsRequestDrift(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	ctx := context.Background()
	timezone := "UTC"
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	day := cutoff.AddDate(0, 0, -1)
	if err := store.db.Create(&UsageRecord{ID: "published", ProjectID: "project-a", InputTokens: 12, TotalTokens: 12, CreatedAt: day.Add(9 * time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	logs := []RequestLog{
		{ID: "ok", RequestID: "ok", CommitSequence: 1, ProjectID: "project-a", StatusCode: 200, LatencyMS: 12, CreatedAt: day.Add(9 * time.Hour)},
		{ID: "error", RequestID: "error", CommitSequence: 2, ProjectID: "project-a", StatusCode: 500, ErrorCode: "internal_error", LatencyMS: 30, CreatedAt: day.Add(10 * time.Hour)},
		{ID: "playground", RequestID: "playground", CommitSequence: 3, ProjectID: "admin_playground", StatusCode: 500, ErrorCode: "internal_error", LatencyMS: 99, CreatedAt: day.Add(11 * time.Hour)},
	}
	if err := store.db.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, day, timezone); err != nil {
		t.Fatal(err)
	}
	mismatches, err := store.ValidateUsageRollupDay(ctx, day, timezone)
	if err != nil {
		t.Fatal(err)
	}
	if len(mismatches) != 0 {
		t.Fatalf("mismatches after recompute = %+v, want none", mismatches)
	}
	// Simulate an out-of-band request write, bypassing the transactional hook.
	if err := store.db.Exec("INSERT INTO request_logs (id, request_id, commit_sequence, project_id, status_code, latency_ms, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)", "late", "late", 4, "project-a", 200, 5, day.Add(12*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	mismatches, err = store.ValidateUsageRollupDay(ctx, day, timezone)
	if err != nil {
		t.Fatal(err)
	}
	if len(mismatches) != 3 {
		t.Fatalf("mismatches after late request = %+v, want request_count, success_count and latency_sum_ms to drift", mismatches)
	}
	for _, mismatch := range mismatches {
		if mismatch.Dimension != "requests" {
			t.Fatalf("mismatch dimension = %q, want only the requests rollup to drift: %+v", mismatch.Dimension, mismatches)
		}
	}
	if mismatches[0].Field != "request_count" || mismatches[0].Rollup != "2" || mismatches[0].Detail != "3" {
		t.Fatalf("request_count mismatch = %+v, want rollup 2 vs detail 3", mismatches[0])
	}
}

func TestUsageRollupDirtyDayFallsBackToDetail(t *testing.T) {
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
	day := cutoff.AddDate(0, 0, -1)
	if err := store.db.Create(&UsageRecord{ID: "record", ProjectID: "project-a", InputTokens: 4, TotalTokens: 4, CreatedAt: day.Add(9 * time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, day, timezone); err != nil {
		t.Fatal(err)
	}
	if err := markUsageRollupDaysDirty(store.db, day.Add(9*time.Hour), day.Add(10*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := store.db.Model(&usageRollupDay{}).Where("bucket_day = ?", day.Format("2006-01-02")).Pluck("status", &status).Error; err != nil {
		t.Fatal(err)
	}
	if status != "pending" {
		t.Fatalf("status after dirty = %q, want pending", status)
	}
	groups := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, UsageSummaryScope{Global: true}, timezone, []string{"projects"}, visit)
	})
	project := groups["projects"][usageGroupLookupKey(UsageGroup{ProjectID: "project-a", ID: "project-a"})]
	if project.InputTokens != 4 {
		t.Fatalf("tokens while dirty = %d, want detail total 4", project.InputTokens)
	}
	if err := store.RecomputeUsageRollupDay(ctx, day, timezone); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Model(&usageRollupDay{}).Where("bucket_day = ?", day.Format("2006-01-02")).Pluck("status", &status).Error; err != nil {
		t.Fatal(err)
	}
	if status != "ready" {
		t.Fatalf("status after republish = %q, want ready", status)
	}
}

func TestPruneUsageRollupsDropsPreviousTimezone(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	ctx := context.Background()
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	day := cutoff.AddDate(0, 0, -1)
	if err := store.db.Create(&UsageRecord{ID: "record", ProjectID: "project-a", InputTokens: 3, TotalTokens: 3, CreatedAt: day.Add(9 * time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, day, "UTC"); err != nil {
		t.Fatal(err)
	}
	if err := store.pruneUsageRollupsForOtherTimezones(ctx, "Europe/Berlin"); err != nil {
		t.Fatal(err)
	}
	var rows int64
	if err := store.db.Model(&usageDailyRollup{}).Where("timezone = ?", "UTC").Count(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("stale UTC rollup rows = %d, want pruned", rows)
	}
	// Falling back to detail rows must still answer the same totals.
	groups := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, UsageSummaryScope{Global: true}, "Europe/Berlin", []string{"projects"}, visit)
	})
	project := groups["projects"][usageGroupLookupKey(UsageGroup{ProjectID: "project-a", ID: "project-a"})]
	if project.InputTokens != 3 {
		t.Fatalf("tokens after prune = %d, want the detail total", project.InputTokens)
	}
}

func TestUsageRollupStartupCatchUpPublishesHistoryInOneBoot(t *testing.T) {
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
	days := []time.Time{cutoff.AddDate(0, 0, -3), cutoff.AddDate(0, 0, -2)}
	for index, day := range days {
		if err := store.db.Create(&UsageRecord{
			ID:          "record-" + day.Format("2006-01-02"),
			ProjectID:   "project-a",
			InputTokens: int64(10 * (index + 1)),
			TotalTokens: int64(10 * (index + 1)),
			CreatedAt:   day.Add(9 * time.Hour),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	// A daily tick would leave a long history unpublished after a migration.
	// One boot has to close the gap.
	(&Server{store: store}).catchUpUsageRollupBacklog(ctx)

	target, err := usageRollupTarget(now, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	remaining, err := store.missingUsageRollupDays(ctx, "UTC", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 0 {
		t.Fatalf("history still unpublished after startup catch-up: %v", remaining)
	}
	var published int64
	if err := store.db.Model(&usageRollupDay{}).Where("timezone = ? AND status = ?", "UTC", "ready").Count(&published).Error; err != nil {
		t.Fatal(err)
	}
	if published != int64(len(days)+1) {
		t.Fatalf("published days = %d, want %d including yesterday", published, len(days)+1)
	}
}

func TestUsageRollupStartupCatchUpRespectsTheSwitch(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	ctx := context.Background()
	day := time.Now().UTC().AddDate(0, 0, -2)
	if err := store.db.Create(&UsageRecord{ID: "record", ProjectID: "project-a", InputTokens: 5, TotalTokens: 5, CreatedAt: day}).Error; err != nil {
		t.Fatal(err)
	}
	// usageRollupEnabled stays false, mirroring a deployment that switched it off.
	(&Server{store: store}).catchUpUsageRollupBacklog(ctx)

	var published int64
	if err := store.db.Model(&usageRollupDay{}).Count(&published).Error; err != nil {
		t.Fatal(err)
	}
	if published != 0 {
		t.Fatalf("published days with the rollup switch off = %d, want 0", published)
	}
}

func TestUsageRollupStartupCatchUpStopsOnCanceledBoot(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	day := time.Now().UTC().AddDate(0, 0, -2)
	if err := store.db.Create(&UsageRecord{ID: "record", ProjectID: "project-a", InputTokens: 5, TotalTokens: 5, CreatedAt: day}).Error; err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	// A shutdown during boot must end the drain, not run the whole history.
	(&Server{store: store}).catchUpUsageRollupBacklog(canceled)

	var published int64
	if err := store.db.Model(&usageRollupDay{}).Count(&published).Error; err != nil {
		t.Fatal(err)
	}
	if published != 0 {
		t.Fatalf("published days after a canceled boot = %d, want 0", published)
	}
}

// TestUsageRollupStartupCatchUpIgnoresStaleTaskMarkers covers a rollup table that
// was emptied behind an intact ledger: the per-day completed markers from an
// earlier run survive while no day is published, so a revision-gated rewrite
// would skip every day, report progress, and leave reads on detail rows.
func TestUsageRollupStartupCatchUpIgnoresStaleTaskMarkers(t *testing.T) {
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
	days := []time.Time{cutoff.AddDate(0, 0, -3), cutoff.AddDate(0, 0, -2)}
	for _, day := range days {
		if err := store.db.Create(&UsageRecord{
			ID:          "record-" + day.Format("2006-01-02"),
			ProjectID:   "project-a",
			InputTokens: 10,
			TotalTokens: 10,
			CreatedAt:   day.Add(9 * time.Hour),
		}).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.db.Create(&ClusterTaskState{
			Name:        "usage-rollup-backfill:" + timezone + ":" + day.Format("2006-01-02"),
			Revision:    day.Unix(),
			CompletedAt: time.Now().UTC(),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}

	(&Server{store: store}).catchUpUsageRollupBacklog(ctx)

	target, err := usageRollupTarget(now, timezone)
	if err != nil {
		t.Fatal(err)
	}
	remaining, err := store.missingUsageRollupDays(ctx, timezone, target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 0 {
		t.Fatalf("stale task markers blocked the backfill: %v", remaining)
	}
	var published int64
	if err := store.db.Model(&usageRollupDay{}).Where("timezone = ? AND status = ?", timezone, "ready").Count(&published).Error; err != nil {
		t.Fatal(err)
	}
	if published != int64(len(days)+1) {
		t.Fatalf("published days = %d, want %d including yesterday", published, len(days)+1)
	}
}

// TestUsageRollupBackfillAcceptsPostgresDateText covers the dialect split on
// bucket_day: SQLite stores it as TEXT ("2026-11-25"), PostgreSQL stores DATE
// and hands Go a time.Time that database/sql renders as RFC3339
// ("2026-11-25T00:00:00Z"). Both spellings have to mark the day published, or
// every boot rewrites the whole history and still reports it as missing.
func TestUsageRollupBackfillAcceptsPostgresDateText(t *testing.T) {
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
	days := []time.Time{cutoff.AddDate(0, 0, -2), cutoff.AddDate(0, 0, -1)}
	for _, day := range days {
		if err := store.db.Create(&UsageRecord{
			ID:          "record-" + day.Format("2006-01-02"),
			ProjectID:   "project-a",
			InputTokens: 10,
			TotalTokens: 10,
			CreatedAt:   day.Add(9 * time.Hour),
		}).Error; err != nil {
			t.Fatal(err)
		}
		// Write the spelling PostgreSQL produces instead of the SQLite one.
		if err := store.db.Exec(
			"INSERT INTO usage_rollup_days (bucket_day, timezone, status, generation, updated_at, starts_at, ends_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
			day.Format("2006-01-02")+"T00:00:00Z", timezone, "ready", 1, now, day, day.AddDate(0, 0, 1),
		).Error; err != nil {
			t.Fatal(err)
		}
	}

	missing, err := store.missingUsageRollupDays(ctx, timezone, cutoff, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 0 {
		t.Fatalf("published day reported missing from a PostgreSQL date spelling: %v", missing)
	}

	filled, err := store.runUsageRollupBacklog(ctx, timezone, cutoff, 10)
	if err != nil {
		t.Fatal(err)
	}
	if filled != 0 {
		t.Fatalf("backfilled days = %d, want 0", filled)
	}
}

func TestUsageRollupBacklogNormalizesNullableDimensionIDs(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	assertUsageRollupNullableDimensionBacklog(t, store)
}

func assertUsageRollupNullableDimensionBacklog(t *testing.T, store *GormStore) {
	t.Helper()
	store.usageRollupEnabled = true
	ctx := context.Background()
	timezone := "UTC"
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	olderDay := cutoff.AddDate(0, 0, -2)
	day := cutoff.AddDate(0, 0, -1)
	records := []UsageRecord{
		{ID: "older", ProjectID: "project-a", ModelName: "model-a", InputTokens: 10, TotalTokens: 10, CreatedAt: olderDay.Add(9 * time.Hour)},
		{ID: "legacy-null", InputTokens: 5, TotalTokens: 5, CostUSD: 0.25, CreatedAt: day.Add(9 * time.Hour)},
		{ID: "current-empty", InputTokens: 7, TotalTokens: 7, CostUSD: 0.5, CreatedAt: day.Add(10 * time.Hour)},
		{ID: "attributed", ProjectID: "project-a", ModelName: "model-a", APIKeyID: "key-a", AttributedUserID: "user-a", ProviderID: "provider-a", ProviderResourceID: "resource-a", InputTokens: 3, TotalTokens: 3, CostUSD: 0.125, CreatedAt: day.Add(11 * time.Hour)},
	}
	if err := store.db.Create(&records).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Exec("UPDATE usage_records SET project_id = NULL, model_name = NULL, provider_id = NULL, provider_resource_id = NULL, api_key_id = NULL, attributed_user_id = NULL WHERE id = ?", "legacy-null").Error; err != nil {
		t.Fatal(err)
	}
	filled, err := store.runUsageRollupBacklog(ctx, timezone, cutoff, 10)
	if err != nil {
		t.Fatalf("backfill mixed nullable IDs: %v", err)
	}
	if filled != 2 {
		t.Fatalf("backfilled days = %d, want 2", filled)
	}
	for _, d := range []time.Time{olderDay, day} {
		mismatches, err := store.ValidateUsageRollupDay(ctx, d, timezone)
		if err != nil {
			t.Fatal(err)
		}
		if len(mismatches) != 0 {
			t.Fatalf("day %s mismatches = %+v, want none", d.Format("2006-01-02"), mismatches)
		}
	}
	for _, dimension := range usageRollupDimensions {
		groups, err := store.rollupGroupsForDay(ctx, day.Format("2006-01-02"), timezone, dimension)
		if err != nil {
			t.Fatal(err)
		}
		if len(groups) != 2 {
			t.Fatalf("%s rollup groups = %+v, want empty and attributed rows", dimension, groups)
		}
		group := groups[usageGroupKey(UsageGroup{})]
		if group.InputTokens != 12 || group.TotalTokens != 12 || group.UsageRecordCount != 2 || group.EstimatedCostUSD != 0.75 {
			t.Fatalf("%s empty rollup = %+v, want 12 tokens, 2 records and $0.75", dimension, group)
		}
	}
	filled, err = store.runUsageRollupBacklog(ctx, timezone, cutoff, 10)
	if err != nil || filled != 0 {
		t.Fatalf("repeat backfill = (%d, %v), want (0, nil)", filled, err)
	}
}
