package server

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
)

type usageRollupScheduler struct {
	store Store
	run   func(context.Context, time.Time) error

	schedulerMu   sync.Mutex
	schedulerStop context.CancelFunc
	schedulerDone chan struct{}
}

func newUsageRollupScheduler(store Store, run func(context.Context, time.Time) error) *usageRollupScheduler {
	return &usageRollupScheduler{store: store, run: run}
}

func (s *usageRollupScheduler) RunDue(ctx context.Context, now time.Time) error {
	if s == nil || s.store == nil || s.run == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return s.run(ctx, now.UTC())
}

func (s *usageRollupScheduler) StartScheduler(runTime string, timezone func() string) {
	if s == nil {
		return
	}
	s.schedulerMu.Lock()
	if s.schedulerStop != nil {
		s.schedulerMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.schedulerStop = cancel
	s.schedulerDone = make(chan struct{})
	done := s.schedulerDone
	s.schedulerMu.Unlock()
	go func() {
		defer close(done)
		for {
			if ctx.Err() != nil {
				return
			}
			wait, err := nextUsageRollupRun(time.Now(), timezone(), runTime)
			if err != nil {
				log.Printf("[tokenhub] usage rollup scheduler failed: %v", err)
				return
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				if err := s.RunDue(ctx, time.Now()); err != nil && ctx.Err() == nil {
					log.Printf("[tokenhub] usage rollup scheduler failed: %v", err)
				}
			}
		}
	}()
}

// nextUsageRollupRun schedules by calendar date, not a 24-hour duration: DST
// changes must not shift the next local run. Nonexistent wall-clock times are
// skipped on the transition day instead of silently running at another hour.
func nextUsageRollupRun(now time.Time, timezone, runTime string) (time.Duration, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return 0, fmt.Errorf("load dashboard timezone %q: %w", timezone, err)
	}
	parsed, err := time.Parse("15:04", runTime)
	if err != nil {
		return 0, fmt.Errorf("invalid TOKENHUB_USAGE_ROLLUP_RUN_TIME %q: %w", runTime, err)
	}
	local := now.In(loc)
	for offset := 0; offset < 3; offset++ {
		day := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, loc).AddDate(0, 0, offset)
		candidate := time.Date(day.Year(), day.Month(), day.Day(), parsed.Hour(), parsed.Minute(), 0, 0, loc)
		clock := candidate.In(loc)
		if clock.Year() == day.Year() && clock.Month() == day.Month() && clock.Day() == day.Day() && clock.Hour() == parsed.Hour() && clock.Minute() == parsed.Minute() && candidate.After(now) {
			return candidate.Sub(now), nil
		}
	}
	return 0, fmt.Errorf("no valid usage rollup time in next three days")
}

func (s *usageRollupScheduler) Shutdown(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.schedulerMu.Lock()
	stop, done := s.schedulerStop, s.schedulerDone
	s.schedulerMu.Unlock()
	if stop == nil {
		return nil
	}
	stop()
	select {
	case <-done:
		s.schedulerMu.Lock()
		if s.schedulerDone == done {
			s.schedulerStop, s.schedulerDone = nil, nil
		}
		s.schedulerMu.Unlock()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func usageRollupTarget(now time.Time, timezone string) (time.Time, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return time.Time{}, fmt.Errorf("load dashboard timezone %q: %w", timezone, err)
	}
	return localCalendarNoon(now, loc).AddDate(0, 0, -1), nil
}

// usageRollupBackfillBatchPerTick bounds how many historical days one tick
// recomputes, so a long backfill keeps each run short and lets the daily close
// stay ahead of it.
const usageRollupBackfillBatchPerTick = 2

// usageRollupBacklogProbeLimit caps how many unpublished days the backlog
// gauge counts per tick. The gauge reports min(missing, this limit); a value of
// 90 may mean a larger backlog.
const usageRollupBacklogProbeLimit = 90

// usageRollupStartupWarnLimit bounds the startup backlog probe: finding one
// unpublished day is already enough to warn.
const usageRollupStartupWarnLimit = 1

// usageRollupStartupCatchUpBudget bounds how long one boot spends publishing the
// history backlog. A bounded drain publishes historical dates at startup;
// whatever remains keeps draining on the daily schedule.
const usageRollupStartupCatchUpBudget = 5 * time.Minute

// usageRollupStartupCatchUpBatch bounds one drain step, so the budget is checked
// and progress logged between steps instead of after one unbounded loop.
const usageRollupStartupCatchUpBatch = 30

// catchUpUsageRollupBacklog publishes the unpublished history at startup, within
// a fixed budget, and then reports whatever is still missing. It never blocks
// serving: reads fall back to detail rows until every day in the requested
// window is ready.
func (s *Server) catchUpUsageRollupBacklog(ctx context.Context) {
	s.catchUpUsageRollupBacklogWithin(ctx, usageRollupStartupCatchUpBudget)
}

func (s *Server) catchUpUsageRollupBacklogWithin(ctx context.Context, budget time.Duration) {
	store, ok := s.store.(*GormStore)
	if !ok || !store.usageRollupEnabled {
		return
	}
	timezone := s.dashboardTimezone()
	target, err := usageRollupTarget(time.Now().UTC(), timezone)
	if err != nil {
		log.Printf("[tokenhub] usage rollup startup catch-up failed timezone=%s: %v", timezone, err)
		return
	}
	endDay := target.AddDate(0, 0, 1)
	budgetCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// Set the gauge before draining too: a scrape during the bounded catch-up
	// must not see the default zero while unpublished history exists.
	s.reportUsageRollupBacklog(budgetCtx, store, timezone, endDay)
	started := time.Now()
	published := 0
	stalled := ""
	for {
		done, err := store.runUsageRollupBacklog(budgetCtx, timezone, endDay, usageRollupStartupCatchUpBatch)
		if err != nil {
			if budgetCtx.Err() == nil {
				log.Printf("[tokenhub] usage rollup startup catch-up failed timezone=%s: %v", timezone, err)
			}
			break
		}
		published += done
		if done == 0 {
			break
		}
		// Guard against a step that reports work but publishes nothing: without
		// this the drain spins until the budget runs out, which is how a stale
		// cluster task marker used to burn five minutes of writes on every boot.
		remaining, probeErr := store.missingUsageRollupDays(budgetCtx, timezone, endDay, usageRollupStartupWarnLimit)
		if probeErr != nil {
			break
		}
		if len(remaining) == 0 {
			break
		}
		newest := remaining[0].Format("2006-01-02")
		if newest == stalled {
			log.Printf("[tokenhub] usage rollup startup catch-up stalled timezone=%s newest missing day=%s", timezone, newest)
			break
		}
		stalled = newest
	}
	if published > 0 {
		log.Printf("[tokenhub] usage rollup startup catch-up published %d day(s) in %s timezone=%s",
			published, time.Since(started).Round(time.Millisecond), timezone)
	}
	if ctx.Err() != nil {
		return
	}
	probeCtx, cancelProbe := context.WithTimeout(ctx, 5*time.Second)
	defer cancelProbe()
	missing, ok := s.reportUsageRollupBacklog(probeCtx, store, timezone, endDay)
	if !ok {
		return
	}
	if len(missing) > 0 {
		log.Printf("[tokenhub] usage rollup backfill incomplete timezone=%s newest missing day=%s; reads fall back to detail rows until it is published",
			timezone, missing[0].Format("2006-01-02"))
	}
}

// reportUsageRollupBacklog refreshes the bounded backlog gauge from the store.
// A probe failure leaves the previous gauge value untouched instead of
// reporting zero.
func (s *Server) reportUsageRollupBacklog(ctx context.Context, store *GormStore, timezone string, endDay time.Time) ([]time.Time, bool) {
	missing, err := store.missingUsageRollupDays(ctx, timezone, endDay, usageRollupBacklogProbeLimit)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[tokenhub] usage rollup backlog probe failed timezone=%s: %v", timezone, err)
		}
		return nil, false
	}
	s.metrics.SetUsageRollupBacklogDays(int64(len(missing)))
	return missing, true
}

func (s *Server) runUsageRollup(ctx context.Context, now time.Time) error {
	if s == nil || s.store == nil {
		return nil
	}
	store, ok := s.store.(*GormStore)
	if !ok {
		return fmt.Errorf("usage rollup requires gorm store")
	}
	// The switch governs both writers and readers: with it off nothing publishes
	// buckets, so day closes must not pay for recomputes that no read consumes.
	if !store.usageRollupEnabled {
		return nil
	}
	timezone := s.dashboardTimezone()
	target, err := usageRollupTarget(now, timezone)
	if err != nil {
		return err
	}
	// Refresh on both success and failure: a failed recompute can leave new
	// unpublished days even when the backlog query itself still succeeds.
	defer func() {
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		s.reportUsageRollupBacklog(probeCtx, store, timezone, target.AddDate(0, 0, 1))
	}()
	// A dashboard timezone change invalidates every existing bucket: reads only
	// accept the current timezone and fall back to detail rows until the backfill
	// republishes the new boundaries.
	if err := store.pruneUsageRollupsForOtherTimezones(ctx, timezone); err != nil {
		return err
	}
	if err := store.RunClusterTask(ctx, "usage-rollup:"+timezone, target.Unix(), func(taskCtx context.Context) error {
		return store.RecomputeUsageRollupDay(taskCtx, target, timezone)
	}); err != nil {
		return err
	}
	mismatches, err := store.ValidateUsageRollupDay(ctx, target, timezone)
	if err != nil {
		return err
	}
	if len(mismatches) > 0 {
		log.Printf("[tokenhub] usage rollup validation mismatch day=%s timezone=%s mismatches=%d first=%+v",
			target.Format("2006-01-02"), timezone, len(mismatches), mismatches[0])
		s.metrics.ObserveUsageRollupDrift()
		// Invalidate unexpected drift so reads fall back to detail rows until
		// the backlog below republishes the affected day.
		from, before, boundsErr := rollupDayBounds(target, timezone)
		if boundsErr != nil {
			return boundsErr
		}
		if err := markUsageRollupDaysDirty(store.db.WithContext(ctx), from, before); err != nil {
			return err
		}
	}
	backfilled, err := store.runUsageRollupBacklog(ctx, timezone, target.AddDate(0, 0, 1), usageRollupBackfillBatchPerTick)
	if err != nil {
		return err
	}
	if backfilled > 0 {
		log.Printf("[tokenhub] usage rollup backfilled %d day(s) before %s timezone=%s", backfilled, target.Format("2006-01-02"), timezone)
	}
	return nil
}
