package server

import (
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"
)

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
