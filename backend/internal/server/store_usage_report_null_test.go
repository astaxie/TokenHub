package server

import (
	"net/http"
	"testing"
	"time"
)

func TestUsageReportAcceptsLegacyNullDimensionStrings(t *testing.T) {
	now := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	user := AdminUser{Role: "admin"}

	t.Run("usage record", func(t *testing.T) {
		store := NewMemoryStore()
		t.Cleanup(func() { _ = store.Close() })
		record := usageSummaryRecord("legacy-null", "project-a", "key-a", "", 7, now.Add(-time.Hour))
		record.ModelName = "model-a"
		if err := store.db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.db.Exec("UPDATE usage_records SET api_key_id = NULL, provider_resource_id = NULL WHERE id = ?", record.ID).Error; err != nil {
			t.Fatal(err)
		}
		report, err := New(store).usageReportForUser(t.Context(), user, "today", now)
		if err != nil {
			t.Fatalf("usage report with legacy NULL dimensions: %v", err)
		}
		summary := report["summary"].(map[string]any)
		if summary["usage_record_count"] != int64(1) || summary["total_tokens"] != int64(12) {
			t.Fatalf("summary = %#v, want one record and 12 tokens", summary)
		}
	})

	t.Run("request log", func(t *testing.T) {
		store := NewMemoryStore()
		t.Cleanup(func() { _ = store.Close() })
		log := usageSummaryLog("legacy-null-log", "project-a", "key-a", "", http.StatusOK, now.Add(-time.Hour))
		if err := store.db.Create(&log).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.db.Exec("UPDATE request_logs SET error_code = NULL WHERE id = ?", log.ID).Error; err != nil {
			t.Fatal(err)
		}
		report, err := New(store).usageReportForUser(t.Context(), user, "today", now)
		if err != nil {
			t.Fatalf("usage report with legacy NULL error code: %v", err)
		}
		summary := report["summary"].(map[string]any)
		if summary["request_count"] != int64(1) || summary["errors"] != int64(0) {
			t.Fatalf("summary = %#v, want one successful request", summary)
		}
	})
}
