package server

import (
	"context"
	"log"
	"sync"
	"time"
)

const (
	providerMonitoringSchedulerInterval = 5 * time.Minute
	providerMonitoringRetryInterval     = 2 * time.Minute
	providerMonitoringFailureThreshold  = 3
	providerMonitoringTaskName          = "provider-monitoring"
	providerMonitoringProbeTimeout      = 2 * time.Minute
	providerMonitoringCheckConcurrency  = 4
)

type providerMonitoringScheduler struct {
	store Store
	run   func(context.Context, bool, time.Time) (time.Time, error)

	schedulerMu   sync.Mutex
	schedulerStop context.CancelFunc
	schedulerDone chan struct{}
}

func newProviderMonitoringScheduler(store Store, run func(context.Context, bool, time.Time) (time.Time, error)) *providerMonitoringScheduler {
	return &providerMonitoringScheduler{store: store, run: run}
}

func (s *providerMonitoringScheduler) runDue(ctx context.Context, now time.Time, retryOnly bool, nextSweep time.Time) (time.Time, error) {
	if s == nil || s.store == nil || s.run == nil {
		return time.Time{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// A retry and a regular round may be due on different replicas. Serialize
	// both before reading the last probe so only one can count a failure.
	var next time.Time
	ran := false
	run := func(ctx context.Context) error {
		ran = true
		return s.store.RunClusterOperation(ctx, providerMonitoringTaskName, func(ctx context.Context) error {
			var err error
			next, err = s.run(ctx, retryOnly, nextSweep)
			return err
		})
	}
	if retryOnly {
		err := run(ctx)
		return next, err
	}
	revision := now.UTC().Truncate(providerMonitoringSchedulerInterval).Unix()
	err := s.store.RunClusterTask(ctx, providerMonitoringTaskName, revision, run)
	if err == nil && !ran {
		// Another replica completed the regular round. Keep a local wake-up
		// in case that replica stops before the next retry.
		failures, err := s.store.ProviderProbeFailures(ctx)
		if err != nil {
			return time.Time{}, err
		}
		for _, failure := range failures {
			due := failure.Add(providerMonitoringRetryInterval)
			if next.IsZero() || due.Before(next) {
				next = due
			}
		}
	}
	return next, err
}

// A retry must not start a new chain once the regular sweep is due.
func providerRetryTimer(next, nextSweep time.Time) <-chan time.Time {
	if next.IsZero() || !next.Before(nextSweep) || !time.Now().Before(nextSweep) {
		return nil
	}
	return time.After(time.Until(next))
}

func (s *providerMonitoringScheduler) StartScheduler(interval time.Duration) {
	if s == nil {
		return
	}
	if interval <= 0 {
		interval = providerMonitoringSchedulerInterval
	}
	s.schedulerMu.Lock()
	defer s.schedulerMu.Unlock()
	if s.schedulerStop != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.schedulerStop = cancel
	s.schedulerDone = make(chan struct{})
	go func() {
		defer close(s.schedulerDone)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		sweep, retryOnly := time.Now(), false
		for {
			nextSweep := sweep.Add(interval)
			next, err := s.runDue(ctx, sweep, retryOnly, nextSweep)
			if err != nil && ctx.Err() == nil {
				log.Printf("[tokenhub] provider monitoring scheduler failed: %v", err)
				next = time.Now().Add(providerMonitoringRetryInterval)
			}
			select {
			case <-ctx.Done():
				return
			case sweep = <-ticker.C:
				retryOnly = false
			case <-providerRetryTimer(next, nextSweep):
				retryOnly = true
			}
		}
	}()
}

func (s *providerMonitoringScheduler) Shutdown(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.schedulerMu.Lock()
	stop := s.schedulerStop
	done := s.schedulerDone
	s.schedulerMu.Unlock()
	if stop == nil {
		return nil
	}
	stop()
	select {
	case <-done:
		s.schedulerMu.Lock()
		if s.schedulerDone == done {
			s.schedulerStop = nil
			s.schedulerDone = nil
		}
		s.schedulerMu.Unlock()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Server) runProviderMonitoring(ctx context.Context, retryOnly bool, nextSweep time.Time) (time.Time, error) {
	if s == nil {
		return time.Time{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.pluginRuntimeMu.RLock()
	defer s.pluginRuntimeMu.RUnlock()
	if s.integrations == nil {
		return time.Time{}, nil
	}
	failures, err := s.store.ProviderProbeFailures(ctx)
	if err != nil {
		return time.Time{}, err
	}
	// Keep retry deadlines live while unrelated probes are still running.
	// All dispatches share the same cluster lease and concurrency limit.
	type result struct {
		id    string
		retry time.Time
	}
	done := make(chan result)
	pending := make(map[string]bool)
	semaphore := make(chan struct{}, providerMonitoringCheckConcurrency)
	var next time.Time
	schedule := func(due time.Time) {
		if !due.IsZero() && (next.IsZero() || due.Before(next)) {
			next = due
		}
	}
	dispatch := func(failures map[string]time.Time, retriesOnly bool) {
		now := time.Now()
		for _, provider := range s.store.ListProviders() {
			if provider.Status != StatusActive || pending[provider.ID] {
				continue
			}
			failure, failed := failures[provider.ID]
			if retriesOnly && !failed {
				continue
			}
			var due time.Time
			if failed {
				due = failure.Add(providerMonitoringRetryInterval)
				if retriesOnly && now.Before(due) {
					schedule(due)
					continue
				}
			}
			pending[provider.ID] = true
			go func() {
				defer func() { done <- result{provider.ID, due} }()
				select {
				case semaphore <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-semaphore }()
				deadline := time.Now().Add(providerMonitoringProbeTimeout)
				if !time.Now().Before(due) {
					due = s.checkProviderMonitoring(ctx, provider)
				}
				if !retriesOnly && ctx.Err() == nil {
					quotaCtx, cancel := context.WithDeadline(ctx, deadline)
					defer cancel()
					s.refreshProviderMonitoringQuota(quotaCtx, provider)
				}
			}()
		}
	}

	dispatch(failures, retryOnly)
	for len(pending) > 0 {
		var retry <-chan time.Time
		if err == nil && ctx.Err() == nil {
			retry = providerRetryTimer(next, nextSweep)
		}
		select {
		case completed := <-done:
			delete(pending, completed.id)
			schedule(completed.retry)
		case <-retry:
			// A manual success may have reset a streak since the last dispatch.
			next = time.Time{}
			failures, err = s.store.ProviderProbeFailures(ctx)
			if err == nil {
				dispatch(failures, true)
			}
		}
	}
	return next, err
}

func (s *Server) checkProviderMonitoring(ctx context.Context, provider Provider) time.Time {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return time.Time{}
	}
	probeCtx, cancel := context.WithTimeout(ctx, providerMonitoringProbeTimeout)
	defer cancel()
	startedAt := time.Now()
	_, probeErr := s.integrations.testProvider(probeCtx, provider.ID, false)
	if ctx.Err() != nil {
		return time.Time{}
	}
	finishedAt := time.Now().UTC()
	_, errorCode := statusAndCode(probeErr)
	s.store.RecordProviderObservation(ProviderObservation{
		ProviderID:  provider.ID,
		AdapterType: provider.Type,
		Source:      "active_probe",
		Operation:   "responses",
		Success:     probeErr == nil,
		LatencyMS:   finishedAt.Sub(startedAt).Milliseconds(),
		ObservedAt:  finishedAt,
		ErrorCode:   errorCode,
	})
	if probeErr != nil {
		if err := s.store.MarkProviderUnhealthyAfterProbeFailures(ctx, provider.ID); err != nil && ctx.Err() == nil {
			log.Printf("[tokenhub] provider health update failed for %s: %v", provider.ID, err)
		}
		if probeCtx.Err() == nil {
			log.Printf("[tokenhub] provider monitoring probe failed for %s: %s", provider.ID, errorCode)
		}
		return finishedAt.Add(providerMonitoringRetryInterval)
	}
	return time.Time{}
}

func (s *Server) refreshProviderMonitoringQuota(probeCtx context.Context, provider Provider) {
	descriptor, described := s.adapterRegistry.Describe(provider.Type)
	if !described || !adapterSupports(descriptor, AdapterCapabilityQuota) {
		return
	}
	for _, resource := range s.store.ListProviderResources() {
		if probeCtx.Err() != nil {
			return
		}
		if resource.ProviderID != provider.ID || resource.Status != StatusActive {
			continue
		}
		if _, err := s.queryProviderMonitoringQuota(probeCtx, provider, resource); err != nil && probeCtx.Err() == nil {
			_, code := statusAndCode(err)
			log.Printf("[tokenhub] provider monitoring quota refresh failed for %s: %s", resource.ID, code)
		}
	}
}
