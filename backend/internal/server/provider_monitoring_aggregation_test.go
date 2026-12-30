package server

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm/logger"
)

func monitoringParityFixture(now time.Time) []ProviderObservation {
	var rows []ProviderObservation
	for p := 0; p < 3; p++ {
		for i := 0; i < 240; i++ {
			source := []string{"gateway_request", "active_probe", "ignored"}[i%3]
			age := time.Duration(i)*4*time.Hour + time.Duration(i)*time.Millisecond
			if p == 1 {
				age += 25 * time.Hour
			}
			rows = append(rows, ProviderObservation{ID: fmt.Sprintf("monitoring-%d-%d", p, i), ProviderID: fmt.Sprintf("provider-%d", p), Source: source, Success: i%7 != 0, LatencyMS: int64(i%11-2) * 100, ErrorCode: fmt.Sprintf("error-%d", i), ObservedAt: now.Add(-age)})
		}
	}
	// Exercise exact cutoff inclusion, UTC midnight, future dates and even medians.
	for i, at := range []time.Time{now.Add(-24 * time.Hour), now.Add(-24*time.Hour - time.Microsecond), now.Add(-30 * 24 * time.Hour), now.Add(-30*24*time.Hour - time.Microsecond), startOfUTCDay(now), now.Add(48 * time.Hour), now.AddDate(1, 0, 0)} {
		rows = append(rows, ProviderObservation{ID: fmt.Sprintf("edge-%d", i), ProviderID: "provider-2", Source: "gateway_request", Success: i%2 == 0, LatencyMS: int64(101 + i), ObservedAt: at})
	}
	for i, latency := range []int64{40, 10, 20, 30, 0, -10} {
		rows = append(rows, ProviderObservation{ID: fmt.Sprintf("median-%d", i), ProviderID: "median", Source: "gateway_request", Success: true, LatencyMS: latency, ObservedAt: now.Add(-time.Duration(i+1) * time.Second)})
	}
	// Odd positive sample counts must keep the same lower-median convention.
	for i, latency := range []int64{90, 10, 20} {
		rows = append(rows, ProviderObservation{ID: fmt.Sprintf("median-odd-%d", i), ProviderID: "median-odd", Source: "gateway_request", Success: true, LatencyMS: latency, ObservedAt: now.Add(-time.Duration(i+1) * time.Second)})
	}
	rows = append(rows, ProviderObservation{ID: "median-odd-failed", ProviderID: "median-odd", Source: "gateway_request", Success: false, LatencyMS: 999, ObservedAt: now.Add(-time.Hour)})
	for i, at := range []time.Time{now.Add(-30*24*time.Hour + time.Microsecond), now.Add(-24 * time.Hour)} {
		rows = append(rows, ProviderObservation{ID: fmt.Sprintf("median-odd-window-%d", i), ProviderID: "median-odd", Source: "gateway_request", Success: true, LatencyMS: 5000, ObservedAt: at})
	}
	rows = append(rows, ProviderObservation{ID: "stale", ProviderID: "stale", Source: "active_probe", ErrorCode: "old_error", ObservedAt: now.Add(-48 * time.Hour)})
	// Legacy nullable columns can hold SQL NULL where Go zero values mean the
	// same failure/latency semantics: NULL success is unsuccessful and NULL
	// latency contributes no positive sample.
	rows = append(rows,
		ProviderObservation{ID: "legacy-null-success", ProviderID: "legacy-null", Source: "gateway_request", Success: false, LatencyMS: 123, ErrorCode: "", ObservedAt: now.Add(-time.Hour)},
		ProviderObservation{ID: "legacy-null-latency", ProviderID: "legacy-null", Source: "active_probe", Success: true, LatencyMS: 0, ErrorCode: "", ObservedAt: now.Add(-2 * time.Hour)},
	)
	return rows
}

func assertMonitoringAggregationParity(t *testing.T, store *GormStore) {
	t.Helper()
	now := time.Date(2026, 11, 12, 10, 23, 45, 0, time.UTC)
	rows := monitoringParityFixture(now)
	if err := store.db.CreateInBatches(rows, 100).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Exec("UPDATE provider_observations SET success = NULL, error_code = NULL WHERE id = ?", "legacy-null-success").Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Exec("UPDATE provider_observations SET latency_ms = NULL WHERE id = ?", "legacy-null-latency").Error; err != nil {
		t.Fatal(err)
	}
	ids := []string{"provider-0", "provider-1", "provider-2", "median", "median-odd", "stale", "legacy-null", "empty"}
	got, err := store.ProviderMonitoringObservations(context.Background(), now, ids)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		var probes, gateway, all []ProviderObservation
		for _, row := range rows {
			if row.ProviderID != id || row.ObservedAt.Before(now.Add(-30*24*time.Hour)) {
				continue
			}
			switch row.Source {
			case "active_probe":
				probes = append(probes, row)
			case "gateway_request":
				gateway = append(gateway, row)
			default:
				continue
			}
			all = append(all, row)
		}
		want := ProviderObservationSummary{ActiveProbe: observationMonitoringSignal(now, "active_probe", probes), Gateway: observationMonitoringSignal(now, "gateway_request", gateway), Trend: providerObservationTrend(now, all)}
		actual := got[id]
		// PostgreSQL drivers may return an equivalent instant in the local zone.
		for _, signal := range []*ProviderMonitoringSignal{&actual.ActiveProbe, &actual.Gateway} {
			if signal.ObservedAt != nil {
				utc := signal.ObservedAt.UTC()
				signal.ObservedAt = &utc
			}
		}
		if !reflect.DeepEqual(actual, want) {
			t.Fatalf("provider %s: got %+v; want %+v", id, got[id], want)
		}
	}
	if got["median"].Gateway.LatencyMS != 20 {
		t.Fatalf("lower median changed: %+v", got["median"].Gateway)
	}
	// 10, 20, 90 and the sample exactly at the 24h boundary: lower median is 20.
	if got["median-odd"].Gateway.LatencyMS != 20 || got["median-odd"].Gateway.Samples != 5 {
		t.Fatalf("lower median with odd samples changed: %+v", got["median-odd"].Gateway)
	}
}

func TestProviderMonitoringAggregationParity(t *testing.T) {
	store := NewMemoryStore()
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	assertMonitoringAggregationParity(t, store)
}

func TestProviderMonitoringAggregationCancellation(t *testing.T) {
	store := NewMemoryStore()
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.ProviderMonitoringObservations(ctx, time.Now(), []string{"provider"}); err == nil {
		t.Fatal("canceled query succeeded")
	}
}

type monitoringRowsLogger struct {
	logger.Interface
	maxRows int64
}

func (l *monitoringRowsLogger) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	_, rows := fc()
	if rows > l.maxRows {
		l.maxRows = rows
	}
}

// monitoringStatementCounter records how many statements one call issues.
type monitoringStatementCounter struct {
	logger.Interface
	statements int
}

func (c *monitoringStatementCounter) Trace(_ context.Context, _ time.Time, _ func() (string, int64), _ error) {
	c.statements++
}

// The request cost must not follow the number of reported providers: newest
// samples and lower medians are single window-function statements.
func TestProviderMonitoringAggregationStatementCountIsBounded(t *testing.T) {
	counts := make(map[int]int)
	for _, providers := range []int{1, 3, 10} {
		store, err := NewSQLiteStoreWithConfig("sqlite:"+filepath.Join(t.TempDir(), "tokenhub.db"), Config{Environment: "test"})
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		for p := 0; p < providers; p++ {
			for i := 0; i < 40; i++ {
				for _, source := range []string{"active_probe", "gateway_request"} {
					if err := store.db.Create(&ProviderObservation{
						ID:         fmt.Sprintf("scale-%d-%d-%s", p, i, source),
						ProviderID: fmt.Sprintf("provider-%d", p),
						Source:     source,
						Success:    i%5 != 0,
						LatencyMS:  int64(i%9 + 1),
						ObservedAt: now.Add(-time.Duration(i) * time.Hour),
					}).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		ids := make([]string, providers)
		for p := range ids {
			ids[p] = fmt.Sprintf("provider-%d", p)
		}
		counter := &monitoringStatementCounter{Interface: logger.Discard}
		store.analyticsDB.Logger = counter
		got, err := store.ProviderMonitoringObservations(context.Background(), now, ids)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != providers || got["provider-0"].Gateway.Samples == 0 {
			t.Fatalf("%d providers: incomplete summary %+v", providers, got)
		}
		counts[providers] = counter.statements
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}
	if counts[1] < 3 || counts[1] != counts[3] || counts[3] != counts[10] {
		t.Fatalf("statement count grows with providers: %v", counts)
	}
	t.Logf("statements per call: %v", counts)
}

func TestProviderMonitoringAggregationWithoutProviders(t *testing.T) {
	store := NewMemoryStore()
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	counter := &monitoringStatementCounter{Interface: logger.Discard}
	store.analyticsDB.Logger = counter
	got, err := store.ProviderMonitoringObservations(context.Background(), time.Now().UTC(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 || counter.statements != 0 {
		t.Fatalf("empty provider list issued %d statements: %+v", counter.statements, got)
	}
}

func seedMonitoringHistory(tb testing.TB, store *GormStore, count int, now time.Time) {
	tb.Helper()
	for start := 0; start < count; start += 100 {
		rows := make([]ProviderObservation, 0, 100)
		for i := start; i < start+100 && i < count; i++ {
			rows = append(rows, ProviderObservation{ID: fmt.Sprintf("history-%d", i), ProviderID: "history", Source: "gateway_request", Success: i%20 != 0, LatencyMS: int64(i%1000 + 1), ObservedAt: now.Add(-time.Duration(i%720) * time.Hour)})
		}
		if err := store.db.CreateInBatches(rows, 100).Error; err != nil {
			tb.Fatal(err)
		}
	}
}

func TestProviderMonitoringAggregationReturnsBoundedRows(t *testing.T) {
	store := NewMemoryStore()
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	now := time.Now().UTC()
	seedMonitoringHistory(t, store, 10000, now)
	log := &monitoringRowsLogger{Interface: logger.Discard}
	store.analyticsDB.Logger = log
	got, err := store.ProviderMonitoringObservations(context.Background(), now, []string{"history"})
	if err != nil {
		t.Fatal(err)
	}
	if got["history"].Gateway.Samples == 0 || log.maxRows > 32 {
		t.Fatalf("unbounded or empty aggregate: max rows=%d, summary=%+v", log.maxRows, got)
	}
	t.Logf("largest result set with 10000 observations: %d rows", log.maxRows)
}

// Monitoring reads must not consume the primary writer's connections.
func TestProviderMonitoringAggregationUsesReadPool(t *testing.T) {
	store, err := NewSQLiteStoreWithConfig("sqlite:"+filepath.Join(t.TempDir(), "tokenhub.db"), Config{Environment: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	now := time.Now().UTC()
	seedMonitoringHistory(t, store, 120, now)
	primary := &monitoringStatementCounter{Interface: logger.Discard}
	read := &monitoringStatementCounter{Interface: logger.Discard}
	store.db.Logger = primary
	store.analyticsDB.Logger = read
	if _, err := store.ProviderMonitoringObservations(context.Background(), now, []string{"history"}); err != nil {
		t.Fatal(err)
	}
	if primary.statements != 0 || read.statements == 0 {
		t.Fatalf("monitoring statements: primary %d, analytics %d", primary.statements, read.statements)
	}
}

// Monitoring must stay readable while the gateway keeps writing observations.
func TestProviderMonitoringAggregationCoversConcurrentWrites(t *testing.T) {
	store, err := NewSQLiteStoreWithConfig("sqlite:"+filepath.Join(t.TempDir(), "tokenhub.db"), Config{Environment: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	now := time.Now().UTC()
	seedMonitoringHistory(t, store, 500, now)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var writerWG sync.WaitGroup
	writerWG.Add(1)
	writeErr := make(chan error, 1)
	go func() {
		defer writerWG.Done()
		for i := 0; ctx.Err() == nil; i++ {
			store.RecordProviderObservation(ProviderObservation{ID: fmt.Sprintf("live-%d", i), ProviderID: "history", Source: "gateway_request", Success: true, LatencyMS: int64(i%50 + 1), ObservedAt: time.Now().UTC()})
		}
		writeErr <- nil
	}()
	reads, minSamples := 0, 0
	var latencies []time.Duration
	failures := 0
	for ctx.Err() == nil {
		started := time.Now()
		got, err := store.ProviderMonitoringObservations(ctx, now, []string{"history"})
		latencies = append(latencies, time.Since(started))
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			failures++
			continue
		}
		if samples := got["history"].Gateway.Samples; samples > 0 && (minSamples == 0 || samples < minSamples) {
			minSamples = samples
		}
		reads++
	}
	writerWG.Wait()
	if err := <-writeErr; err != nil {
		t.Fatal(err)
	}
	if reads == 0 || minSamples == 0 {
		t.Fatalf("concurrent reads: %d, smallest sample count %d", reads, minSamples)
	}
	p50, p95, p99 := latencyPercentiles(latencies)
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	t.Logf("%d reads during concurrent writes, %d failures, smallest window %d samples; p50=%s p95=%s p99=%s heap=%d KiB",
		reads, failures, minSamples, p50, p95, p99, stats.HeapAlloc/1024)
	if failures > 0 {
		t.Fatalf("%d monitoring reads failed while the gateway was writing", failures)
	}
}

func latencyPercentiles(samples []time.Duration) (time.Duration, time.Duration, time.Duration) {
	if len(samples) == 0 {
		return 0, 0, 0
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	at := func(percentile float64) time.Duration {
		index := int(math.Ceil(percentile/100*float64(len(sorted)))) - 1
		if index < 0 {
			index = 0
		}
		if index >= len(sorted) {
			index = len(sorted) - 1
		}
		return sorted[index]
	}
	return at(50), at(95), at(99)
}

func BenchmarkProviderMonitoringAggregation(b *testing.B) {
	for _, count := range []int{10000, 100000} {
		b.Run(fmt.Sprintf("rows_%d", count), func(b *testing.B) {
			store := NewMemoryStore()
			b.Cleanup(func() {
				if err := store.Close(); err != nil {
					b.Error(err)
				}
			})
			now := time.Now().UTC()
			seedMonitoringHistory(b, store, count, now)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := store.ProviderMonitoringObservations(context.Background(), now, []string{"history"}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
