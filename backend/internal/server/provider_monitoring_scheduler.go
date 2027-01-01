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
	run   func(context.Context, time.Time, <-chan time.Time) (time.Time, error)

	schedulerMu   sync.Mutex
	schedulerStop context.CancelFunc
	schedulerDone chan struct{}
}

func newProviderMonitoringScheduler(store Store, run func(context.Context, time.Time, <-chan time.Time) (time.Time, error)) *providerMonitoringScheduler {
	return &providerMonitoringScheduler{store: store, run: run}
}

func (s *providerMonitoringScheduler) runDue(ctx context.Context, sweep time.Time, ticks <-chan time.Time) (time.Time, error) {
	if s == nil || s.store == nil || s.run == nil {
		return time.Time{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// A retry and a regular round may be due on different replicas. Serialize
	// both before reading the last probe so only one can count a failure.
	var next time.Time
	err := s.store.RunClusterOperation(ctx, providerMonitoringTaskName, func(ctx context.Context) error {
		var err error
		next, err = s.run(ctx, sweep, ticks)
		return err
	})
	return next, err
}

func runProviderMonitoringSweep(ctx context.Context, store Store, sweep time.Time, run func(context.Context) error) error {
	revision := sweep.UTC().Truncate(providerMonitoringSchedulerInterval).Unix()
	return store.RunClusterTask(ctx, providerMonitoringTaskName, revision, run)
}

func providerRetryTimer(next time.Time) <-chan time.Time {
	if next.IsZero() {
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
		sweep := time.Now()
		for {
			next, err := s.runDue(ctx, sweep, ticker.C)
			if err != nil && ctx.Err() == nil {
				log.Printf("[tokenhub] provider monitoring scheduler failed: %v", err)
				next = time.Now().Add(providerMonitoringRetryInterval)
			}
			select {
			case <-ctx.Done():
				return
			case sweep = <-ticker.C:
			case <-providerRetryTimer(next):
				sweep = time.Time{}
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

func (s *Server) runProviderMonitoring(ctx context.Context, sweep time.Time, ticks <-chan time.Time) (time.Time, error) {
	if s == nil {
		return time.Time{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// A slow quota refresh must not suppress a probe or vice versa.
	// Both share the same cluster lease and concurrency limit.
	type task struct {
		id         string
		capability AdapterCapability
	}
	type result struct {
		task  task
		retry time.Time
	}
	done := make(chan result)
	pending := make(map[task]bool)
	semaphore := make(chan struct{}, providerMonitoringCheckConcurrency)
	var next time.Time
	schedule := func(due time.Time) {
		if !due.IsZero() && (next.IsZero() || due.Before(next)) {
			next = due
		}
	}
	start := func(provider Provider, capability AdapterCapability) {
		key := task{provider.ID, capability}
		if pending[key] {
			return
		}
		pending[key] = true
		go func() {
			completed := result{task: key}
			defer func() { done <- completed }()
			var unsaved *ProviderObservation
			run := func() {
				select {
				case semaphore <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-semaphore }()
				if unsaved != nil {
					unsaved = s.persistProviderProbe(ctx, unsaved)
					return
				}
				s.pluginRuntimeMu.RLock()
				defer s.pluginRuntimeMu.RUnlock()
				if s.integrations == nil || ctx.Err() != nil {
					return
				}
				if capability == AdapterCapabilityQuota {
					quotaCtx, cancel := context.WithTimeout(ctx, providerMonitoringProbeTimeout)
					defer cancel()
					s.refreshProviderMonitoringQuota(quotaCtx, provider)
				} else {
					completed.retry, unsaved = s.checkProviderMonitoring(ctx, provider)
				}
			}
			run()
			// Keep the probe pending across sweeps, but release the worker
			// slot and plugin lock while waiting to retry just the write.
			for delay := time.Second; unsaved != nil; delay = min(2*delay, time.Minute) {
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
					run()
				}
			}
		}()
	}
	dispatch := func(retriesOnly bool) error {
		// Re-read on every wake-up: a manual success may have reset a streak.
		failures, err := s.store.ProviderProbeFailures(ctx)
		if err != nil {
			// Do not drain a pending write while the database is unavailable.
			if len(pending) > 0 && ctx.Err() == nil {
				log.Printf("[tokenhub] provider probe history read failed: %v", err)
				next = time.Now().Add(providerMonitoringRetryInterval)
				return nil
			}
			return err
		}
		next = time.Time{}
		now := time.Now()
		for _, provider := range s.store.ListProviders() {
			if provider.Status != StatusActive {
				continue
			}
			if !retriesOnly {
				start(provider, AdapterCapabilityQuota)
			}
			if failure, failed := failures[provider.ID]; failed {
				if due := failure.Add(providerMonitoringRetryInterval); now.Before(due) {
					schedule(due)
					continue
				}
			} else if retriesOnly {
				continue
			}
			start(provider, AdapterCapabilityProbe)
		}
		return nil
	}

	// End the current revision at the next tick, but keep outstanding probes
	// under the operation lease so the new sweep can use any free slots.
	run := func(roundCtx context.Context, retriesOnly bool) error {
		if err := dispatch(retriesOnly); err != nil {
			return err
		}
		sweep = time.Time{}
		for len(pending) > 0 {
			select {
			case <-roundCtx.Done():
				return roundCtx.Err()
			case completed := <-done:
				delete(pending, completed.task)
				schedule(completed.retry)
			case sweep = <-ticks:
				return nil
			case <-providerRetryTimer(next):
				if err := dispatch(true); err != nil {
					return err
				}
			}
		}
		return nil
	}
	var err error
	for {
		ran := false
		if !sweep.IsZero() {
			err = runProviderMonitoringSweep(ctx, s.store, sweep, func(roundCtx context.Context) error {
				ran = true
				return run(roundCtx, false)
			})
		}
		if err == nil && !ran {
			// Retry wake-up, or another replica already completed this sweep.
			err = run(ctx, true)
		}
		if err != nil || sweep.IsZero() {
			break
		}
	}
	for range len(pending) {
		<-done
	}
	return next, err
}

func (s *Server) checkProviderMonitoring(ctx context.Context, provider Provider) (time.Time, *ProviderObservation) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return time.Time{}, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, providerMonitoringProbeTimeout)
	defer cancel()
	startedAt := time.Now()
	_, probeErr := s.integrations.testProvider(probeCtx, provider.ID, false)
	if ctx.Err() != nil {
		return time.Time{}, nil
	}
	finishedAt := time.Now().UTC()
	_, errorCode := statusAndCode(probeErr)
	observation := ProviderObservation{
		ID:          NewID("pob"),
		ProviderID:  provider.ID,
		AdapterType: provider.Type,
		Source:      "active_probe",
		Operation:   "responses",
		Success:     probeErr == nil,
		LatencyMS:   finishedAt.Sub(startedAt).Milliseconds(),
		ObservedAt:  finishedAt,
		ErrorCode:   errorCode,
	}
	var retry time.Time
	if probeErr != nil {
		if probeCtx.Err() == nil {
			log.Printf("[tokenhub] provider monitoring probe failed for %s: %s", provider.ID, errorCode)
		}
		retry = finishedAt.Add(providerMonitoringRetryInterval)
	}
	return retry, s.persistProviderProbe(ctx, &observation)
}

func (s *Server) persistProviderProbe(ctx context.Context, observation *ProviderObservation) *ProviderObservation {
	_, err := s.store.RecordProviderProbe(ctx, *observation)
	if err == nil || ctx.Err() != nil || AsHTTPError(err).Code == "provider_not_found" {
		return nil
	}
	log.Printf("[tokenhub] provider probe persistence failed for %s: %v", observation.ProviderID, err)
	return observation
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
