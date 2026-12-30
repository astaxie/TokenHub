package server

import (
	"context"
	"testing"
	"time"
)

func TestRecomputeUsageRollupDayPersistsAtomicReadyBucket(t *testing.T) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("timezone data unavailable: %v", err)
	}
	if err := store.db.Create(&UsageRecord{ID: "in-day", ProjectID: "project-a", ModelName: "model-a", InputTokens: 11, TotalTokens: 17, CostUSD: 1.25, CreatedAt: time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&RequestLog{ID: "request-ok", ProjectID: "project-a", StatusCode: 200, LatencyMS: 12, CreatedAt: time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&RequestLog{ID: "request-error", ProjectID: "project-a", StatusCode: 500, LatencyMS: 30, CreatedAt: time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&RequestLog{ID: "request-cancelled", ProjectID: "project-a", StatusCode: 499, ErrorCode: "request_cancelled", LatencyMS: 8, CreatedAt: time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&RequestLog{ID: "playground", ProjectID: "admin_playground", StatusCode: 500, LatencyMS: 99, CreatedAt: time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&UsageRecord{ID: "out-day", InputTokens: 99, CreatedAt: time.Date(2026, 3, 9, 4, 30, 0, 0, time.UTC)}).Error; err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 3, 8, 12, 0, 0, 0, loc)
	if err := store.RecomputeUsageRollupDay(context.Background(), day, loc.String()); err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(context.Background(), day, loc.String()); err != nil {
		t.Fatal(err)
	}
	var rollupRows int64
	if err := store.db.Model(&usageDailyRollup{}).Where("bucket_day = ? AND timezone = ? AND dimension = ?", "2026-03-08", loc.String(), "projects").Count(&rollupRows).Error; err != nil {
		t.Fatal(err)
	}
	if rollupRows != 1 {
		t.Fatalf("project rollup rows = %d, want 1 after repeated recompute", rollupRows)
	}
	var row usageDailyRollup
	if err := store.db.Where("bucket_day = ? AND timezone = ? AND dimension = ? AND project_id = ?", "2026-03-08", loc.String(), "projects", "project-a").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.UsageRecordCount != 1 || row.InputTokens != 11 || row.TotalTokens != 17 || row.EstimatedCostUSD != 1.25 {
		t.Fatalf("rollup row = %+v, want one in-day record", row)
	}
	var requestRow requestDailyRollup
	if err := store.db.Where("bucket_day = ? AND timezone = ?", "2026-03-08", loc.String()).First(&requestRow).Error; err != nil {
		t.Fatal(err)
	}
	if requestRow.RequestCount != 3 || requestRow.SuccessCount != 1 || requestRow.ErrorCount != 1 || requestRow.LatencySumMS != 50 {
		t.Fatalf("request rollup row = %+v, want playground excluded", requestRow)
	}
	var status string
	if err := store.db.Table("usage_rollup_days").Select("status").Where("bucket_day = ? AND timezone = ?", "2026-03-08", loc.String()).Scan(&status).Error; err != nil {
		t.Fatal(err)
	}
	if status != "ready" {
		t.Fatalf("rollup status = %q, want ready", status)
	}
}
