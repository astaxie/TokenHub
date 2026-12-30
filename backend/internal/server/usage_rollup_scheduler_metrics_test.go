package server

import (
	"fmt"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func newUsageRollupMetricsTestServer(t *testing.T) (*GormStore, *Server) {
	t.Helper()
	store := NewMemoryStoreWithConfig(Config{})
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	store.usageRollupEnabled = true
	return store, &Server{store: store, metrics: NewGatewayMetrics(false)}
}

func TestUsageRollupBacklogGaugeUpdatesAfterStartupCatchUp(t *testing.T) {
	store, server := newUsageRollupMetricsTestServer(t)
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	for _, daysAgo := range []int{2, 3} {
		day := cutoff.AddDate(0, 0, -daysAgo)
		if err := store.db.Create(&UsageRecord{
			ID:          "record-" + day.Format("2006-01-02"),
			ProjectID:   "project-a",
			InputTokens: 10,
			TotalTokens: 10,
			CreatedAt:   day.Add(9 * time.Hour),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	server.metrics.SetUsageRollupBacklogDays(7)
	server.catchUpUsageRollupBacklog(t.Context())

	if got := testutil.ToFloat64(server.metrics.usageRollupBacklog); got != 0 {
		t.Fatalf("usage rollup backlog gauge after complete startup catch-up = %v, want 0", got)
	}
}

func TestUsageRollupBacklogGaugeReportsIncompleteStartupCatchUp(t *testing.T) {
	store, server := newUsageRollupMetricsTestServer(t)
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	day := cutoff.AddDate(0, 0, -3)
	if err := store.db.Create(&UsageRecord{
		ID:          "record-" + day.Format("2006-01-02"),
		ProjectID:   "project-a",
		InputTokens: 10,
		TotalTokens: 10,
		CreatedAt:   day.Add(9 * time.Hour),
	}).Error; err != nil {
		t.Fatal(err)
	}
	// An already-expired budget stops the drain while the parent context stays
	// live, so the final probe must still report the remaining days.
	server.catchUpUsageRollupBacklogWithin(t.Context(), 0)

	if got := testutil.ToFloat64(server.metrics.usageRollupBacklog); got != 3 {
		t.Fatalf("usage rollup backlog gauge after incomplete startup catch-up = %v, want 3", got)
	}
	var published int64
	if err := store.db.Model(&usageRollupDay{}).Where("timezone = ?", "UTC").Count(&published).Error; err != nil {
		t.Fatal(err)
	}
	if published != 0 {
		t.Fatalf("published days after expired startup budget = %d, want 0", published)
	}
}

func TestUsageRollupBacklogGaugeTracksDailyDrain(t *testing.T) {
	store, server := newUsageRollupMetricsTestServer(t)
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	for daysAgo := 1; daysAgo <= 4; daysAgo++ {
		day := cutoff.AddDate(0, 0, -daysAgo)
		if err := store.db.Create(&UsageRecord{
			ID:          fmt.Sprintf("record-%d", daysAgo),
			ProjectID:   "project-a",
			InputTokens: 10,
			TotalTokens: 10,
			CreatedAt:   day.Add(9 * time.Hour),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := server.runUsageRollup(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(server.metrics.usageRollupBacklog); got != 1 {
		t.Fatalf("usage rollup backlog gauge after partial daily drain = %v, want 1", got)
	}
	if err := server.runUsageRollup(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(server.metrics.usageRollupBacklog); got != 0 {
		t.Fatalf("usage rollup backlog gauge after complete daily drain = %v, want 0", got)
	}
}

func TestUsageRollupBacklogGaugeRefreshesAfterFailedDailyDrain(t *testing.T) {
	store, server := newUsageRollupMetricsTestServer(t)
	now := time.Now().UTC()
	if err := store.db.Create(&UsageRecord{ID: "failed-day", CreatedAt: now.Truncate(24 * time.Hour).Add(-time.Hour), TotalTokens: 1}).Error; err != nil {
		t.Fatal(err)
	}
	// Failure in the recompute table does not prevent querying publication state.
	if err := store.db.Exec("DROP TABLE usage_daily_rollups").Error; err != nil {
		t.Fatal(err)
	}
	if err := server.runUsageRollup(t.Context(), now); err == nil {
		t.Fatal("expected failed daily recompute")
	}
	if got := testutil.ToFloat64(server.metrics.usageRollupBacklog); got != 1 {
		t.Fatalf("backlog after failed daily recompute = %v, want 1", got)
	}
}

func TestUsageRollupBacklogGaugeCapsAndKeepsValueOnProbeFailure(t *testing.T) {
	store, server := newUsageRollupMetricsTestServer(t)
	now := time.Now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	oldest := cutoff.AddDate(0, 0, -95)
	if err := store.db.Create(&UsageRecord{
		ID:          "oldest",
		ProjectID:   "project-a",
		InputTokens: 10,
		TotalTokens: 10,
		CreatedAt:   oldest.Add(9 * time.Hour),
	}).Error; err != nil {
		t.Fatal(err)
	}
	target, err := usageRollupTarget(now, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	endDay := target.AddDate(0, 0, 1)
	missing, ok := server.reportUsageRollupBacklog(t.Context(), store, "UTC", endDay)
	if !ok || len(missing) != usageRollupBacklogProbeLimit {
		t.Fatalf("capped backlog probe = (%v, %d), want (%v, %d)", ok, len(missing), true, usageRollupBacklogProbeLimit)
	}
	if got := testutil.ToFloat64(server.metrics.usageRollupBacklog); got != float64(usageRollupBacklogProbeLimit) {
		t.Fatalf("usage rollup backlog gauge at cap = %v, want %d", got, usageRollupBacklogProbeLimit)
	}

	if err := store.db.Exec("DROP TABLE usage_rollup_days").Error; err != nil {
		t.Fatal(err)
	}
	server.metrics.SetUsageRollupBacklogDays(4)
	if _, ok := server.reportUsageRollupBacklog(t.Context(), store, "UTC", endDay); ok {
		t.Fatal("backlog probe unexpectedly succeeded after dropping rollup state table")
	}
	if got := testutil.ToFloat64(server.metrics.usageRollupBacklog); got != 4 {
		t.Fatalf("usage rollup backlog gauge after failed probe = %v, want previous value 4", got)
	}
}
