package server

import (
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestUsageRollupLateInsertFallsBackAndBackfills(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -2)
	if err := store.db.Create(&UsageRecord{ID: "first", ProjectID: "project-a", InputTokens: 12, TotalTokens: 12, CreatedAt: day.Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(t.Context(), day, "UTC"); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&UsageRecord{ID: "late", ProjectID: "project-a", InputTokens: 5, TotalTokens: 5, CreatedAt: day.Add(2 * time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	var status string
	if err := store.db.Model(&usageRollupDay{}).Where("bucket_day = ?", day.Format(bucketDayLayout)).Pluck("status", &status).Error; err != nil || status != "pending" {
		t.Fatalf("late usage status = %q, error = %v", status, err)
	}
	check := func() {
		t.Helper()
		groups := collectUsageGroups(t, func(visit func(string, UsageGroup)) error {
			return store.StreamUsageGroupsWithRollup(t.Context(), UsageSummaryScope{Global: true}, "UTC", []string{"projects"}, visit)
		})
		if got := groups["projects"][usageGroupLookupKey(UsageGroup{ID: "project-a", ProjectID: "project-a"})].InputTokens; got != 17 {
			t.Fatalf("usage after late write = %d, want 17", got)
		}
	}
	check() // Pending day must not serve the stale published 12 tokens.
	if n, err := store.runUsageRollupBacklog(t.Context(), "UTC", day.AddDate(0, 0, 1), 1); err != nil || n != 1 {
		t.Fatalf("repair = (%d, %v), want (1, nil)", n, err)
	}
	check()
	if mismatches, err := store.ValidateUsageRollupDay(t.Context(), day, "UTC"); err != nil || len(mismatches) != 0 {
		t.Fatalf("repaired rollup mismatch = (%v, %v)", mismatches, err)
	}
}

func TestUsageRollupRepairsYesterdayOnSameDay(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	store.usageRollupEnabled = true
	now := time.Now().UTC()
	today := now.Truncate(24 * time.Hour)
	yesterday := today.AddDate(0, 0, -1)
	if err := store.db.Create(&UsageRecord{ID: "first", ProjectID: "project-a", InputTokens: 12, TotalTokens: 12, CreatedAt: yesterday.Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	server := NewWithConfig(store, Config{})
	if err := server.runUsageRollup(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&UsageRecord{ID: "late", ProjectID: "project-a", InputTokens: 5, TotalTokens: 5, CreatedAt: yesterday.Add(2 * time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	var status string
	if err := store.db.Model(&usageRollupDay{}).Where("bucket_day = ?", yesterday.Format(bucketDayLayout)).Pluck("status", &status).Error; err != nil || status != "pending" {
		t.Fatalf("late write status = %q, error = %v", status, err)
	}
	if err := server.runUsageRollup(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Model(&usageRollupDay{}).Where("bucket_day = ?", yesterday.Format(bucketDayLayout)).Pluck("status", &status).Error; err != nil || status != "ready" {
		t.Fatalf("same-day repair status = %q, error = %v", status, err)
	}
	if mismatches, err := store.ValidateUsageRollupDay(t.Context(), yesterday, "UTC"); err != nil || len(mismatches) != 0 {
		t.Fatalf("repaired yesterday mismatch = (%v, %v)", mismatches, err)
	}
}

func TestUsageRollupMutationTriggers(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	t.Cleanup(func() { _ = store.Close() })
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -3)
	next := day.AddDate(0, 0, 1)
	if err := store.db.Create(&UsageRecord{ID: "move", ProjectID: "project-a", InputTokens: 12, CreatedAt: day.Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&RequestLog{ID: "delete", CreatedAt: next.Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	publish := func() {
		t.Helper()
		for _, bucket := range []time.Time{day, next} {
			if err := store.RecomputeUsageRollupDay(t.Context(), bucket, "UTC"); err != nil {
				t.Fatal(err)
			}
		}
	}
	assertStatus := func(bucket time.Time, want string) {
		t.Helper()
		var row usageRollupDay
		if err := store.db.Where("bucket_day = ? AND timezone = ?", bucket.Format(bucketDayLayout), "UTC").Take(&row).Error; err != nil || row.Status != want {
			t.Fatalf("bucket %s status=%q want=%q err=%v", bucket, row.Status, want, err)
		}
	}
	publish()
	// SQL (as emitted by legacy binaries) bypasses GORM's model callbacks.
	if err := store.db.Exec("UPDATE usage_records SET created_at = ? WHERE id = 'move'", next.Add(2*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	assertStatus(day, "pending")
	assertStatus(next, "pending")
	publish()
	if err := store.db.Exec("UPDATE request_logs SET status_code = 503 WHERE id = 'delete'").Error; err != nil {
		t.Fatal(err)
	}
	assertStatus(day, "ready")
	assertStatus(next, "pending")
	publish()
	if err := store.db.Exec("DELETE FROM request_logs WHERE id = 'delete'").Error; err != nil {
		t.Fatal(err)
	}
	assertStatus(next, "pending")
	publish()
	if err := store.db.Exec("DELETE FROM usage_records WHERE id = 'move'").Error; err != nil {
		t.Fatal(err)
	}
	assertStatus(next, "pending")
	missing, err := store.missingUsageRollupDays(t.Context(), "UTC", next.AddDate(0, 0, 1), 2)
	if err != nil || len(missing) != 1 || !missing[0].Equal(next) {
		t.Fatalf("backfill after all detail deleted: %v err=%v", missing, err)
	}
}

func TestRequestOnlyHistoryRollupBacklog(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	t.Cleanup(func() { _ = store.Close() })
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -2)
	if err := store.db.Create(&RequestLog{ID: "request-only", CreatedAt: day.Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	missing, err := store.missingUsageRollupDays(t.Context(), "UTC", day.AddDate(0, 0, 1), 1)
	if err != nil || len(missing) != 1 || !missing[0].Equal(day) {
		t.Fatalf("request-only backlog: %v err=%v", missing, err)
	}
}

func TestRequestRollupInvalidationUsesExactDayAndTransaction(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	local := time.Now().In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	yesterday := today.AddDate(0, 0, -1)
	older := today.AddDate(0, 0, -2)
	for _, day := range []time.Time{older, yesterday} {
		if err := store.RecomputeUsageRollupDay(t.Context(), day, loc.String()); err != nil {
			t.Fatal(err)
		}
	}
	status := func(day time.Time) string {
		t.Helper()
		var row usageRollupDay
		if err := store.db.Where("bucket_day = ? AND timezone = ?", day.Format(bucketDayLayout), loc.String()).Take(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row.Status
	}
	if err := store.db.Create(&RequestLog{ID: "today", CreatedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	if got := status(yesterday); got != "ready" {
		t.Fatalf("normal current-day insert invalidated yesterday: %s", got)
	}
	rollback := errors.New("rollback")
	err = store.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&RequestLog{ID: "rolled-back", CreatedAt: yesterday.Add(time.Hour).UTC()}).Error; err != nil {
			return err
		}
		var day usageRollupDay
		if err := tx.Where("bucket_day = ? AND timezone = ?", yesterday.Format(bucketDayLayout), loc.String()).Take(&day).Error; err != nil {
			return err
		}
		if day.Status != "pending" {
			t.Fatalf("late insert did not invalidate bucket inside transaction: %s", day.Status)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if got := status(yesterday); got != "ready" {
		t.Fatalf("rollback retained invalidation: %s", got)
	}
	var count int64
	if err := store.db.Model(&RequestLog{}).Where("id = ?", "rolled-back").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("rolled-back log count = %d, error = %v", count, err)
	}
	logs := []*RequestLog{
		{ID: "late", CreatedAt: yesterday.Add(time.Hour).UTC()},
		{ID: "today-batch", CreatedAt: time.Now().UTC()},
	}
	if err := store.db.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if got := status(yesterday); got != "pending" {
		t.Fatalf("late batch insert status = %s, want pending", got)
	}
	if got := status(older); got != "ready" {
		t.Fatalf("adjacent day incorrectly invalidated: %s", got)
	}
}
