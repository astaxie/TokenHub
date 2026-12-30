//go:build integration

package server

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// openUsageRollupPostgresStore opens a GormStore on an isolated PostgreSQL
// schema so usage rollup integration tests never touch a shared database.
func openUsageRollupPostgresStore(t *testing.T) *GormStore {
	t.Helper()
	pgURL := strings.TrimSpace(os.Getenv("TEST_POSTGRES_URL"))
	if pgURL == "" {
		t.Skip("TEST_POSTGRES_URL not set, skipping PostgreSQL integration test")
	}

	adminConfig := Config{DatabaseURL: pgURL, DBMaxOpenConns: 5, DBMaxIdleConns: 1}
	adminStore, err := NewStoreWithDialect(pgURL, adminConfig)
	if err != nil {
		t.Fatalf("open PostgreSQL admin store: %v", err)
	}
	t.Cleanup(func() { closeQuotaMigrationPostgresStore(t, adminStore) })

	schema := fmt.Sprintf("tokenhub_usage_rollup_%d", time.Now().UnixNano())
	if err := adminStore.db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatalf("create usage rollup schema: %v", err)
	}
	t.Cleanup(func() {
		if err := adminStore.db.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Errorf("drop usage rollup schema: %v", err)
		}
	})

	schemaURL, err := url.Parse(pgURL)
	if err != nil {
		t.Fatalf("parse PostgreSQL URL: %v", err)
	}
	query := schemaURL.Query()
	query.Set("search_path", schema)
	schemaURL.RawQuery = query.Encode()
	config := Config{
		DatabaseURL:              schemaURL.String(),
		DBMaxOpenConns:           5,
		DBMaxIdleConns:           1,
		UsageRollupEnabled:       true,
		ResourceFailureThreshold: 3,
		ResourceCooldownSeconds:  300,
		InFlightLeaseTTLSeconds:  30,
		ClusterLockTTLSeconds:    30,
	}
	store, err := NewStoreWithDialect(config.DatabaseURL, config)
	if err != nil {
		t.Fatalf("open PostgreSQL usage store: %v", err)
	}
	t.Cleanup(func() { closeQuotaMigrationPostgresStore(t, store) })
	return store
}

func seedUsageRollupRecords(t *testing.T, store *GormStore, records []UsageRecord) {
	t.Helper()
	if err := store.db.Create(&records).Error; err != nil {
		t.Fatalf("seed usage records: %v", err)
	}
}

// collectUsageGroupsErr mirrors collectUsageGroups without touching *testing.T,
// so concurrent readers can report failures through a channel instead.
func collectUsageGroupsErr(stream func(visit func(string, UsageGroup)) error) (map[string]map[string]UsageGroup, error) {
	groups := map[string]map[string]UsageGroup{}
	err := stream(func(dimension string, group UsageGroup) {
		if groups[dimension] == nil {
			groups[dimension] = map[string]UsageGroup{}
		}
		groups[dimension][usageGroupLookupKey(group)] = group
	})
	return groups, err
}

func TestUsageRollupPostgresNormalizesNullableDimensionIDs(t *testing.T) {
	assertUsageRollupNullableDimensionBacklog(t, openUsageRollupPostgresStore(t))
}

func TestUsageRollupPostgresMatchesDetailRows(t *testing.T) {
	store := openUsageRollupPostgresStore(t)

	ctx := context.Background()
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	seedUsageRollupRecords(t, store, []UsageRecord{
		{
			ID: NewID("usage"), RequestID: NewID("req"), ProjectID: "project-a", APIKeyID: "key-a",
			AttributedUserID: "user-a", ModelName: "model-a", ProviderID: "provider-a", ProviderResourceID: "resource-a",
			InputTokens: 5, OutputTokens: 7, ReasoningTokens: 1, TotalTokens: 13,
			InputCostUSD: 0.4, OutputCostUSD: 0.6, CostUSD: 1.0, ProviderCostUSD: 0.25,
			CreatedAt: day.Add(time.Hour),
		},
		{
			ID: NewID("usage"), RequestID: NewID("req"), ProjectID: "project-a", APIKeyID: "key-b",
			AttributedUserID: "user-b", ModelName: "model-a", ProviderID: "provider-a", ProviderResourceID: "resource-a",
			InputTokens: 3, OutputTokens: 2, TotalTokens: 5,
			InputCostUSD: 0.2, OutputCostUSD: 0.1, CostUSD: 0.3, ProviderCostUSD: 0.05,
			CreatedAt: day.Add(20 * time.Hour),
		},
		{
			ID: NewID("usage"), RequestID: NewID("req"), ProjectID: "project-b", APIKeyID: "key-c",
			AttributedUserID: "user-c", ModelName: "model-b", ProviderID: "provider-b", ProviderResourceID: "resource-b",
			InputTokens: 100, OutputTokens: 200, TotalTokens: 300,
			InputCostUSD: 2.0, OutputCostUSD: 3.0, CostUSD: 5.0, ProviderCostUSD: 1.0,
			CreatedAt: day.AddDate(0, 0, 1).Add(2 * time.Hour),
		},
	})

	if err := store.RecomputeUsageRollupDay(ctx, day, "UTC"); err != nil {
		t.Fatalf("recompute PostgreSQL usage rollup: %v", err)
	}

	var published usageRollupDay
	if err := store.db.Where("bucket_day = ? AND timezone = ?", day.Format("2006-01-02"), "UTC").Take(&published).Error; err != nil {
		t.Fatalf("read published rollup day: %v", err)
	}
	if published.Status != "ready" {
		t.Fatalf("rollup day status = %q, want ready", published.Status)
	}

	mismatches, err := store.ValidateUsageRollupDay(ctx, day, "UTC")
	if err != nil {
		t.Fatalf("validate PostgreSQL usage rollup: %v", err)
	}
	if len(mismatches) != 0 {
		t.Fatalf("rollup drift after recompute: %+v", mismatches)
	}

	timezone := "UTC"
	dimensions := []string{"projects", "models", "members"}
	scope := UsageSummaryScope{Global: true, CreatedAtFrom: day, CreatedAtBefore: day.AddDate(0, 0, 1)}
	detail, err := collectUsageGroupsErr(func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroups(ctx, scope, dimensions, visit)
	})
	if err != nil {
		t.Fatalf("stream detail groups: %v", err)
	}
	rollup, err := collectUsageGroupsErr(func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, scope, timezone, dimensions, visit)
	})
	if err != nil {
		t.Fatalf("stream rollup groups: %v", err)
	}
	assertUsageGroupsEqual(t, rollup, detail)

	days, err := store.QueryUsageTimeseriesWithRollup(ctx, scope, timezone)
	if err != nil {
		t.Fatalf("PostgreSQL rollup timeseries: %v", err)
	}
	if len(days) != 1 {
		t.Fatalf("timeseries day count = %d, want 1", len(days))
	}
	if days[0].TotalTokens != 18 {
		t.Fatalf("timeseries total tokens = %d, want 18", days[0].TotalTokens)
	}
}

func TestUsageRollupPostgresPublicationSerializesLateWrites(t *testing.T) {
	store := openUsageRollupPostgresStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	seedUsageRollupRecords(t, store, []UsageRecord{{ID: NewID("usage"), ProjectID: "project-a", CreatedAt: day.Add(time.Hour), TotalTokens: 5}})
	// Hold a late writer open before the first publication. The publisher may
	// not mark this bucket ready from a snapshot that excludes the writer.
	writer := store.db.WithContext(ctx).Begin()
	defer writer.Rollback()
	if err := writer.Create(&UsageRecord{ID: NewID("usage"), ProjectID: "project-a", CreatedAt: day.Add(2 * time.Hour), TotalTokens: 7}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, day, "UTC"); err == nil {
		t.Fatal("published with an uncommitted late insert")
	}
	if err := writer.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, day, "UTC"); err != nil {
		t.Fatal(err)
	}
	mismatches, err := store.ValidateUsageRollupDay(ctx, day, "UTC")
	if err != nil || len(mismatches) != 0 {
		t.Fatalf("recompute after writer: mismatches=%+v err=%v", mismatches, err)
	}
	// Writes into a disjoint hour must not block publication of this day.
	other := store.db.WithContext(ctx).Begin()
	defer other.Rollback()
	if err := other.Create(&RequestLog{ID: NewID("log"), CreatedAt: day.Add(48 * time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.RecomputeUsageRollupDay(ctx, day, "UTC"); err != nil {
		t.Fatalf("unrelated writer blocked historical publication: %v", err)
	}
}

func TestUsageRollupPostgresRecomputeStaysReadableForReaders(t *testing.T) {
	store := openUsageRollupPostgresStore(t)

	ctx := context.Background()
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	records := make([]UsageRecord, 0, 60)
	for i := 0; i < 60; i++ {
		records = append(records, UsageRecord{
			ID: NewID("usage"), RequestID: NewID("req"),
			ProjectID:        fmt.Sprintf("project-%02d", i%5),
			APIKeyID:         fmt.Sprintf("key-%02d", i%10),
			AttributedUserID: fmt.Sprintf("user-%02d", i%3),
			ModelName:        fmt.Sprintf("model-%02d", i%2),
			ProviderID:       "provider-a", ProviderResourceID: "resource-a",
			InputTokens: int64(i + 1), OutputTokens: int64(i + 2), TotalTokens: int64(2*i + 3),
			InputCostUSD: 0.01, OutputCostUSD: 0.02, CostUSD: 0.03, ProviderCostUSD: 0.01,
			CreatedAt: day.Add(time.Duration(i) * time.Minute),
		})
	}
	seedUsageRollupRecords(t, store, records)

	if err := store.RecomputeUsageRollupDay(ctx, day, "UTC"); err != nil {
		t.Fatalf("recompute PostgreSQL usage rollup: %v", err)
	}

	timezone := "UTC"
	dimensions := []string{"projects"}
	scope := UsageSummaryScope{Global: true, CreatedAtFrom: day, CreatedAtBefore: day.AddDate(0, 0, 1)}
	fingerprint := func(groups map[string]map[string]UsageGroup) (int, int64, int64) {
		groupCount := 0
		var tokens int64
		var records int64
		for _, dimensionGroups := range groups {
			groupCount += len(dimensionGroups)
			for _, group := range dimensionGroups {
				tokens += group.TotalTokens
				records += group.UsageRecordCount
			}
		}
		return groupCount, tokens, records
	}
	detail, err := collectUsageGroupsErr(func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroups(ctx, scope, dimensions, visit)
	})
	if err != nil {
		t.Fatalf("stream detail groups: %v", err)
	}
	wantGroups, wantTokens, wantRecords := fingerprint(detail)
	if wantGroups != 5 || wantTokens != 3720 || wantRecords != 60 {
		t.Fatalf("detail fingerprint = (%d,%d,%d), want (5,3720,60)", wantGroups, wantTokens, wantRecords)
	}

	for round := 0; round < 5; round++ {
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := store.RecomputeUsageRollupDay(ctx, day, timezone); err != nil {
				errs <- fmt.Errorf("round %d recompute: %w", round, err)
			}
		}()
		for reader := 0; reader < 3; reader++ {
			wg.Add(1)
			go func(reader int) {
				defer wg.Done()
				groups, err := collectUsageGroupsErr(func(visit func(string, UsageGroup)) error {
					return store.StreamUsageGroupsWithRollup(ctx, scope, timezone, dimensions, visit)
				})
				if err != nil {
					errs <- fmt.Errorf("round %d reader %d: %w", round, reader, err)
					return
				}
				gotGroups, gotTokens, gotRecords := fingerprint(groups)
				if gotGroups != wantGroups || gotTokens != wantTokens || gotRecords != wantRecords {
					errs <- fmt.Errorf("round %d reader %d got (%d,%d,%d), want (%d,%d,%d)", round, reader, gotGroups, gotTokens, gotRecords, wantGroups, wantTokens, wantRecords)
				}
			}(reader)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.RecomputeUsageRollupDay(canceled, day, timezone); err == nil {
		t.Fatal("canceled recompute returned no error")
	}
	groups, err := collectUsageGroupsErr(func(visit func(string, UsageGroup)) error {
		return store.StreamUsageGroupsWithRollup(ctx, scope, timezone, dimensions, visit)
	})
	if err != nil {
		t.Fatalf("stream rollup groups after canceled recompute: %v", err)
	}
	gotGroups, gotTokens, gotRecords := fingerprint(groups)
	if gotGroups != wantGroups || gotTokens != wantTokens || gotRecords != wantRecords {
		t.Fatalf("after canceled recompute got (%d,%d,%d), want (%d,%d,%d)", gotGroups, gotTokens, gotRecords, wantGroups, wantTokens, wantRecords)
	}
}
