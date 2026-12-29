package server

import (
	"path/filepath"
	"testing"
	"time"
)

func TestUsageRollupMigrationUpgradesVersion21(t *testing.T) {
	path := "sqlite://" + filepath.Join(t.TempDir(), "rollup-v21.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.db.Exec("DELETE FROM schema_migrations WHERE version = 22").Error; err != nil {
		t.Fatal(err)
	}
	// Recreate the v21 schema by removing v22 triggers from the existing
	// detail tables as well as the rollup tables themselves.
	for _, table := range []string{"usage_records", "request_logs"} {
		for _, event := range []string{"insert", "update", "delete", "replace"} {
			if err := store.db.Exec("DROP TRIGGER usage_rollup_" + table + "_" + event).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, table := range []string{"usage_rollup_days", "usage_daily_rollups", "request_daily_rollups"} {
		if err := store.db.Exec("DROP TABLE " + table).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("upgrade version 21 database: %v", err)
	}
	defer func() {
		if err := upgraded.Close(); err != nil {
			t.Errorf("close upgraded store: %v", err)
		}
	}()
	var applied int64
	if err := upgraded.db.Raw("SELECT COUNT(*) FROM schema_migrations WHERE version = 22 AND name = ? AND dirty = 0", "add-usage-rollup-tables").Scan(&applied).Error; err != nil {
		t.Fatal(err)
	}
	if applied != 1 {
		t.Fatalf("clean rollup migration rows = %d, want 1", applied)
	}
	if err := VerifySchemaSemantics(t.Context(), path); err != nil {
		t.Fatalf("verify upgraded rollup schema: %v", err)
	}
}

func TestRollupDayBoundsUsesCalendarDayAcrossDST(t *testing.T) {
	for _, tc := range []struct {
		name  string
		zone  string
		year  int
		month time.Month
		day   int
		hours int
	}{
		{name: "spring forward", zone: "America/New_York", year: 2026, month: 3, day: 8, hours: 23},
		{name: "fall back", zone: "America/New_York", year: 2026, month: 11, day: 1, hours: 25},
		{name: "midnight spring forward", zone: "America/Santiago", year: 2026, month: 9, day: 6, hours: 23},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Skipf("timezone data unavailable: %v", err)
			}
			day := time.Date(tc.year, tc.month, tc.day, 12, 0, 0, 0, loc)
			from, before, err := rollupDayBounds(day, tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			if got := before.Sub(from); got != time.Duration(tc.hours)*time.Hour {
				t.Fatalf("day duration = %s, want %dh", got, tc.hours)
			}
			if start := from.In(loc); start.Format("2006-01-02") != day.Format("2006-01-02") {
				t.Fatalf("day start = %s, want local date %s", start, day.Format("2006-01-02"))
			}
			if end := before.In(loc); end.Format("2006-01-02") != day.AddDate(0, 0, 1).Format("2006-01-02") {
				t.Fatalf("day end = %s, want start of next local date", end)
			}
		})
	}
}

func TestUsageRollupTargetUsesPreviousLocalCalendarDay(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("timezone data unavailable: %v", err)
	}
	for _, now := range []time.Time{
		time.Date(2026, 3, 8, 12, 0, 0, 0, loc),
		time.Date(2026, 11, 1, 12, 0, 0, 0, loc),
	} {
		target, err := usageRollupTarget(now, loc.String())
		if err != nil {
			t.Fatal(err)
		}
		if got := target.In(loc).Format("2006-01-02"); got != now.In(loc).AddDate(0, 0, -1).Format("2006-01-02") {
			t.Fatalf("target day = %s, want previous local day", got)
		}
	}
}

func TestNextUsageRollupRunFollowsLocalClock(t *testing.T) {
	for _, tc := range []struct {
		name, zone, clock, now, want string
	}{
		{"before four", "Asia/Shanghai", "04:00", "2026-12-07T03:59:00+08:00", "2026-12-07T04:00:00+08:00"},
		{"after four", "Asia/Shanghai", "04:00", "2026-12-07T04:00:00+08:00", "2026-12-08T04:00:00+08:00"},
		{"custom", "UTC", "23:15", "2026-12-07T22:00:00Z", "2026-12-07T23:15:00Z"},
		{"spring forward", "America/New_York", "04:00", "2026-03-07T04:01:00-05:00", "2026-03-08T04:00:00-04:00"},
		{"fall back", "America/New_York", "04:00", "2026-10-31T04:01:00-04:00", "2026-11-01T04:00:00-05:00"},
		{"skipped DST hour", "America/New_York", "02:30", "2026-03-08T00:00:00-05:00", "2026-03-09T02:30:00-04:00"},
		{"repeated DST hour", "America/New_York", "01:30", "2026-11-01T00:00:00-04:00", "2026-11-01T01:30:00-04:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339, tc.now)
			if err != nil {
				t.Fatal(err)
			}
			want, err := time.Parse(time.RFC3339, tc.want)
			if err != nil {
				t.Fatal(err)
			}
			wait, err := nextUsageRollupRun(now, tc.zone, tc.clock)
			if err != nil {
				t.Fatal(err)
			}
			if got := now.Add(wait); !got.Equal(want) {
				t.Fatalf("next run = %s, want %s", got, want)
			}
		})
	}
	if _, err := nextUsageRollupRun(time.Now(), "invalid/timezone", "04:00"); err == nil {
		t.Fatal("unknown timezone accepted")
	}
}

func TestUsageRollupTargetRejectsUnknownTimezone(t *testing.T) {
	if _, err := usageRollupTarget(time.Now(), "Not/A_Timezone"); err == nil {
		t.Fatal("expected unknown timezone to fail")
	}
}
