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
