package server

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// BenchmarkRecomputeUsageRollupDay measures how long a single-day absolute
// recompute holds the primary write transaction and how many rollup rows it
// produces. Run with -bench BenchmarkRecomputeUsageRollupDay -benchtime 5x.
func BenchmarkRecomputeUsageRollupDay(b *testing.B) {
	for _, size := range []int{2000, 20000} {
		b.Run(fmt.Sprintf("records=%d", size), func(b *testing.B) {
			benchmarkRecomputeUsageRollupDay(b, size)
		})
	}
}

func benchmarkRecomputeUsageRollupDay(b *testing.B, records int) {
	store := NewMemoryStoreWithConfig(Config{})
	defer func() {
		if err := store.Close(); err != nil {
			b.Errorf("close store: %v", err)
		}
	}()
	ctx := context.Background()
	now := time.Now().UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
	for i := 0; i < records; i++ {
		tokens := int64(i % 97)
		record := UsageRecord{
			ID:                 fmt.Sprintf("bench-%05d", i),
			ProjectID:          fmt.Sprintf("project-%02d", i%20),
			APIKeyID:           fmt.Sprintf("key-%03d", i%100),
			AttributedUserID:   fmt.Sprintf("user-%02d", i%10),
			ModelName:          fmt.Sprintf("model-%02d", i%5),
			ProviderID:         fmt.Sprintf("provider-%02d", i%3),
			ProviderResourceID: fmt.Sprintf("resource-%02d", i%4),
			InputTokens:        tokens,
			TotalTokens:        tokens,
			CostUSD:            float64(i%13) / 1000,
			CreatedAt:          day.Add(time.Duration(i) * time.Second),
		}
		if err := store.db.Create(&record).Error; err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := store.RecomputeUsageRollupDay(ctx, day, "UTC"); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	var rows int64
	if err := store.db.Model(&usageDailyRollup{}).Count(&rows).Error; err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(rows), "rollup_rows")
}

// BenchmarkUsageSummaryRead compares bounded SQL aggregation against the same
// ten published UTC days in SQLite. Request logs are omitted to isolate the
// usage read cost; inserts, publication and parity checks are outside the timer.
func BenchmarkUsageSummaryRead(b *testing.B) {
	for _, size := range []int{20000, 100000} {
		b.Run(fmt.Sprintf("records=%d", size), func(b *testing.B) {
			store := NewMemoryStoreWithConfig(Config{})
			defer func() {
				if err := store.Close(); err != nil {
					b.Errorf("close store: %v", err)
				}
			}()
			store.usageRollupEnabled = true
			ctx := context.Background()
			const days = 10
			from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
			records := make([]UsageRecord, size)
			for i := range records {
				tokens := int64(i%97 + 1)
				records[i] = UsageRecord{
					ID:                 fmt.Sprintf("read-bench-%06d", i),
					ProjectID:          fmt.Sprintf("project-%02d", i%20),
					APIKeyID:           fmt.Sprintf("key-%03d", i%100),
					AttributedUserID:   fmt.Sprintf("user-%02d", i%10),
					ModelName:          fmt.Sprintf("model-%02d", i%5),
					ProviderID:         fmt.Sprintf("provider-%02d", i%3),
					ProviderResourceID: fmt.Sprintf("resource-%02d", i%4),
					InputTokens:        tokens,
					OutputTokens:       2,
					TotalTokens:        tokens + 2,
					CostUSD:            float64(i%13) / 1024, // Exact binary fractions for parity.
					CreatedAt:          from.AddDate(0, 0, i/(size/days)).Add(time.Duration(i%(size/days)) * time.Second),
				}
			}
			if err := store.db.CreateInBatches(&records, 100).Error; err != nil {
				b.Fatal(err)
			}
			for day := 0; day < days; day++ {
				if err := store.RecomputeUsageRollupDay(ctx, from.AddDate(0, 0, day), "UTC"); err != nil {
					b.Fatal(err)
				}
			}
			scope := UsageSummaryScope{Global: true, CreatedAtFrom: from, CreatedAtBefore: from.AddDate(0, 0, days)}
			query := UsageSummaryQuery{UsageRecords: scope, RequestLogs: scope}
			window, ok, err := resolveUsageRollupReadWindow(ctx, store.analyticsDB, scope, "UTC", time.Now().UTC())
			if err != nil || !ok || len(window.rollupDays) != days || len(window.segments) != 0 {
				b.Fatalf("expected %d published days without detail segments: %+v, %v", days, window, err)
			}
			raw := func() (UsageSummary, error) { return store.QueryUsageSummary(ctx, query) }
			rollup := func() (UsageSummary, error) { return store.QueryUsageSummaryWithRollup(ctx, query, "UTC") }
			want, err := raw()
			if err != nil || want.UsageRecordCount != int64(size) {
				b.Fatalf("detail summary = %+v, error = %v", want, err)
			}
			got, err := rollup()
			if err != nil || got != want {
				b.Fatalf("rollup summary = %+v, want %+v, error = %v", got, want, err)
			}
			for _, method := range []struct {
				name string
				read func() (UsageSummary, error)
			}{{"raw", raw}, {"rollup", rollup}} {
				b.Run(method.name, func(b *testing.B) {
					b.ReportAllocs()
					for i := 0; i < b.N; i++ {
						if _, err := method.read(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}
