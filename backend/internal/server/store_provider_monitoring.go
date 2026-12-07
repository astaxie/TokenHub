package server

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// ProviderObservationSummary contains bounded monitoring output, never raw history.
type ProviderObservationSummary struct {
	ActiveProbe ProviderMonitoringSignal
	Gateway     ProviderMonitoringSignal
	Trend       []string
}

type providerObservationBucket struct {
	ProviderID        string
	Source            string
	Day               string
	Total             int64
	Successes         int64
	Recent            int64
	RecentSuccesses   int64
	PositiveLatencies int64
}

// providerObservationSample is the newest observation for one provider/source.
type providerObservationSample struct {
	ProviderID string
	Source     string
	Success    bool
	ErrorCode  string
	ObservedAt time.Time
}

type providerObservationMedian struct {
	ProviderID string
	Source     string
	LatencyMS  int64
}

// ProviderMonitoringObservations aggregates at most 32 UTC day buckets per
// provider/source. Exact lower medians and latest samples are selected by SQL;
// the application never materializes historical observations or latency arrays.
// The work runs on the analytics/read pool so monitoring cannot occupy the
// primary writer, and it issues a fixed number of statements regardless of how
// many providers are reported.
func (s *GormStore) ProviderMonitoringObservations(ctx context.Context, now time.Time, providerIDs []string) (map[string]ProviderObservationSummary, error) {
	var result map[string]ProviderObservationSummary
	err := s.withAnalyticsReadSnapshot(ctx, func(tx *gorm.DB) error {
		var err error
		result, err = s.providerMonitoringObservations(ctx, tx, now, providerIDs)
		return err
	})
	return result, err
}

func (s *GormStore) providerMonitoringObservations(ctx context.Context, db *gorm.DB, now time.Time, providerIDs []string) (map[string]ProviderObservationSummary, error) {
	result := make(map[string]ProviderObservationSummary, len(providerIDs))
	if len(providerIDs) == 0 {
		return result, nil
	}
	sources := []string{"active_probe", "gateway_request"}
	cutoff := now.UTC().Add(-30 * 24 * time.Hour)
	recent := now.UTC().Add(-24 * time.Hour)
	daySQL := "strftime('%Y-%m-%d', observed_at)"
	if db.Dialector.Name() == "postgres" {
		daySQL = "to_char(observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD')"
	}
	// Future-dated samples retain existing signal semantics but cannot create an
	// unbounded number of day groups. They do not belong to the 30-day trend.
	daySQL = "CASE WHEN observed_at >= ? THEN '' ELSE " + daySQL + " END"
	var buckets []providerObservationBucket
	err := db.WithContext(ctx).Model(&ProviderObservation{}).
		Select("provider_id, source, "+daySQL+" AS day, COUNT(*) AS total, SUM(CASE WHEN success THEN 1 ELSE 0 END) AS successes, SUM(CASE WHEN observed_at >= ? THEN 1 ELSE 0 END) AS recent, SUM(CASE WHEN observed_at >= ? AND success THEN 1 ELSE 0 END) AS recent_successes, SUM(CASE WHEN observed_at >= ? AND success AND latency_ms > 0 THEN 1 ELSE 0 END) AS positive_latencies", startOfUTCDay(now).Add(24*time.Hour), recent, recent, recent).
		Where("provider_id IN ? AND observed_at >= ? AND source IN ?", providerIDs, cutoff, sources).
		Group("provider_id, source, day").Scan(&buckets).Error
	if err != nil {
		return nil, err
	}

	// One statement for every newest sample and one for every lower median. Both
	// were previously issued per provider and per source, which made the request
	// cost grow linearly with the number of providers.
	var latest []providerObservationSample
	err = db.WithContext(ctx).Raw(`
WITH ranked AS (
  SELECT provider_id, source, success, error_code, observed_at,
         ROW_NUMBER() OVER (PARTITION BY provider_id, source ORDER BY observed_at DESC, id DESC) AS position
    FROM provider_observations
   WHERE provider_id IN ? AND source IN ? AND observed_at >= ?
)
SELECT provider_id, source, success, error_code, observed_at
  FROM ranked
 WHERE position = 1`, providerIDs, sources, cutoff).Scan(&latest).Error
	if err != nil {
		return nil, err
	}
	var medians []providerObservationMedian
	err = db.WithContext(ctx).Raw(`
WITH ranked AS (
  SELECT provider_id, source, latency_ms,
         ROW_NUMBER() OVER (PARTITION BY provider_id, source ORDER BY latency_ms) AS position,
         COUNT(*) OVER (PARTITION BY provider_id, source) AS samples
    FROM provider_observations
   WHERE provider_id IN ? AND source IN ? AND observed_at >= ? AND success = ? AND latency_ms > 0
)
SELECT provider_id, source, latency_ms
  FROM ranked
 WHERE position = (samples - 1) / 2 + 1`, providerIDs, sources, recent, true).Scan(&medians).Error
	if err != nil {
		return nil, err
	}

	type key struct{ provider, source string }
	latestByKey := make(map[key]providerObservationSample, len(latest))
	for _, row := range latest {
		latestByKey[key{row.ProviderID, row.Source}] = row
	}
	medianByKey := make(map[key]int64, len(medians))
	for _, row := range medians {
		medianByKey[key{row.ProviderID, row.Source}] = row.LatencyMS
	}
	totals := make(map[key]providerObservationBucket)
	days := make(map[string]map[string]providerObservationBucket)
	for _, bucket := range buckets {
		k := key{bucket.ProviderID, bucket.Source}
		total := totals[k]
		total.Recent += bucket.Recent
		total.RecentSuccesses += bucket.RecentSuccesses
		total.PositiveLatencies += bucket.PositiveLatencies
		totals[k] = total
		if days[bucket.ProviderID] == nil {
			days[bucket.ProviderID] = make(map[string]providerObservationBucket)
		}
		day := days[bucket.ProviderID][bucket.Day]
		day.Total += bucket.Total
		day.Successes += bucket.Successes
		days[bucket.ProviderID][bucket.Day] = day
	}
	for _, id := range providerIDs {
		summary := ProviderObservationSummary{Trend: make([]string, 30)}
		for _, source := range sources {
			signal := ProviderMonitoringSignal{State: "unknown", Source: source, Detail: "no_samples"}
			if total, ok := totals[key{id, source}]; ok {
				sample := latestByKey[key{id, source}]
				signal = providerMonitoringSignal(source, sample, medianByKey[key{id, source}], total)
			}
			if source == "active_probe" {
				summary.ActiveProbe = signal
			} else {
				summary.Gateway = signal
			}
		}
		for day := range summary.Trend {
			bucket := days[id][startOfUTCDay(now.AddDate(0, 0, day-29)).Format("2006-01-02")]
			summary.Trend[day] = "none"
			if bucket.Total == 0 {
				continue
			}
			rate := float64(bucket.Successes) / float64(bucket.Total) * 100
			switch {
			case rate >= 99:
				summary.Trend[day] = "success"
			case rate >= 90:
				summary.Trend[day] = "warning"
			default:
				summary.Trend[day] = "failure"
			}
		}
		result[id] = summary
	}
	return result, nil
}

func providerMonitoringSignal(source string, sample providerObservationSample, median int64, total providerObservationBucket) ProviderMonitoringSignal {
	observedAt := sample.ObservedAt
	signal := ProviderMonitoringSignal{State: "unknown", Source: source, Detail: "samples_stale", ErrorCode: sample.ErrorCode, ObservedAt: &observedAt}
	if total.Recent == 0 {
		return signal
	}
	signal.State = "healthy"
	signal.Detail = "observed"
	signal.Samples = int(total.Recent)
	signal.SuccessRate = float64(total.RecentSuccesses) / float64(total.Recent) * 100
	if source == "active_probe" && !sample.Success {
		signal.State = "degraded"
	} else if !sample.Success && signal.SuccessRate < 90 {
		signal.State = "down"
	} else if signal.SuccessRate < 99 {
		signal.State = "degraded"
	}
	if total.PositiveLatencies > 0 {
		// Match medianLatency's lower median, including even sample counts.
		signal.LatencyMS = median
	}
	return signal
}
