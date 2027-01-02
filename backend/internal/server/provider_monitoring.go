package server

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
)

type ProviderMonitoringSignal struct {
	State       string     `json:"state"`
	Source      string     `json:"source"`
	Detail      string     `json:"detail,omitempty"`
	Samples     int        `json:"samples"`
	SuccessRate float64    `json:"success_rate,omitempty"`
	LatencyMS   int64      `json:"latency_ms,omitempty"`
	ErrorCode   string     `json:"error_code,omitempty"`
	ObservedAt  *time.Time `json:"observed_at,omitempty"`
}

type ProviderQuotaAccountSummary struct {
	ResourceID   string                       `json:"resource_id"`
	ResourceName string                       `json:"resource_name"`
	Quota        ProviderAccountQuotaSnapshot `json:"quota,omitempty"`
	ErrorCode    string                       `json:"error_code,omitempty"`
}

type ProviderQuotaSummary struct {
	Supported          bool                          `json:"supported"`
	RemainingPercent   *float64                      `json:"remaining_percent,omitempty"`
	LimitReached       bool                          `json:"limit_reached"`
	PlanType           string                        `json:"plan_type,omitempty"`
	EarliestResetAt    int64                         `json:"earliest_reset_at,omitempty"`
	FetchedAt          int64                         `json:"fetched_at,omitempty"`
	SuccessfulAccounts int                           `json:"successful_accounts"`
	FailedAccounts     int                           `json:"failed_accounts"`
	Accounts           []ProviderQuotaAccountSummary `json:"accounts,omitempty"`
}

type ProviderMonitoringSnapshot struct {
	Provider             Provider                 `json:"provider"`
	Adapter              AdapterDescriptor        `json:"adapter"`
	RouteCount           int                      `json:"route_count"`
	ActiveRouteCount     int                      `json:"active_route_count"`
	ResourceCount        int                      `json:"resource_count"`
	ActiveResourceCount  int                      `json:"active_resource_count"`
	HealthyResourceCount int                      `json:"healthy_resource_count"`
	State                string                   `json:"state"`
	StatusLabel          string                   `json:"status_label"`
	StatusDetail         string                   `json:"status_detail"`
	Configuration        ProviderMonitoringSignal `json:"configuration"`
	Resources            ProviderMonitoringSignal `json:"resources"`
	ActiveProbe          ProviderMonitoringSignal `json:"active_probe"`
	Gateway              ProviderMonitoringSignal `json:"gateway"`
	Quota                ProviderQuotaSummary     `json:"quota"`
	QualityScore         int                      `json:"quality_score"`
	Trend                []string                 `json:"trend"`
}

func (s *Server) providerMonitoringSnapshots(ctx context.Context) ([]ProviderMonitoringSnapshot, error) {
	providers := s.store.ListProviders()
	resources := s.store.ListProviderResources()
	routes := s.store.ListRoutes()
	now := time.Now().UTC()
	providerIDs := make([]string, 0, len(providers))
	for _, provider := range providers {
		providerIDs = append(providerIDs, provider.ID)
	}
	sort.Strings(providerIDs)
	observations, err := s.monitoringObservations.get(ctx, strings.Join(providerIDs, "\x00"), func(queryCtx context.Context) (map[string]ProviderObservationSummary, error) {
		return s.store.ProviderMonitoringObservations(queryCtx, now, providerIDs)
	})
	if err != nil {
		return nil, err
	}
	snapshots := make([]ProviderMonitoringSnapshot, 0, len(providers))
	for _, provider := range providers {
		descriptor, _ := s.adapterRegistry.Describe(provider.Type)
		snapshot := buildProviderMonitoringSnapshot(provider, descriptor, resources, routes, observations[provider.ID])
		snapshots = append(snapshots, snapshot)
	}
	s.populateProviderQuotaSummaries(snapshots, resources)
	sort.Slice(snapshots, func(i, j int) bool {
		if snapshots[i].Provider.Priority != snapshots[j].Provider.Priority {
			return snapshots[i].Provider.Priority < snapshots[j].Provider.Priority
		}
		return snapshots[i].Provider.Name < snapshots[j].Provider.Name
	})
	return snapshots, nil
}

func buildProviderMonitoringSnapshot(provider Provider, descriptor AdapterDescriptor, resources []ProviderResource, routes []ModelRoute, observations ProviderObservationSummary) ProviderMonitoringSnapshot {
	var providerResources []ProviderResource
	activeResources := 0
	healthyResources := 0
	for _, resource := range resources {
		if resource.ProviderID != provider.ID {
			continue
		}
		providerResources = append(providerResources, resource)
		if resource.Status == StatusActive {
			activeResources++
			if resource.Healthy {
				healthyResources++
			}
		}
	}
	routeCount := 0
	activeRouteCount := 0
	for _, route := range routes {
		if route.ProviderID != provider.ID {
			continue
		}
		routeCount++
		if route.Status == StatusActive {
			activeRouteCount++
		}
	}
	configuration := configurationMonitoringSignal(provider)
	resourceSignal := resourceMonitoringSignal(activeResources, healthyResources)
	activeProbe := observations.ActiveProbe
	gateway := observations.Gateway
	state, detail := aggregateProviderMonitoringState(configuration, resourceSignal, activeProbe, gateway)
	quality := providerMonitoringQuality(state, gateway, activeResources, healthyResources)
	return ProviderMonitoringSnapshot{
		Provider:             provider,
		Adapter:              descriptor,
		RouteCount:           routeCount,
		ActiveRouteCount:     activeRouteCount,
		ResourceCount:        len(providerResources),
		ActiveResourceCount:  activeResources,
		HealthyResourceCount: healthyResources,
		State:                state,
		StatusLabel:          providerMonitoringStatusLabel(state),
		StatusDetail:         detail,
		Configuration:        configuration,
		Resources:            resourceSignal,
		ActiveProbe:          activeProbe,
		Gateway:              gateway,
		Quota:                ProviderQuotaSummary{Supported: providerQuotaSupported(provider, descriptor)},
		QualityScore:         quality,
		Trend:                observations.Trend,
	}
}

func configurationMonitoringSignal(provider Provider) ProviderMonitoringSignal {
	if provider.Status != StatusActive {
		return ProviderMonitoringSignal{State: "down", Source: "configuration", Detail: "provider_" + provider.Status}
	}
	if !provider.Healthy {
		return ProviderMonitoringSignal{State: "down", Source: "configuration", Detail: "provider_unhealthy"}
	}
	return ProviderMonitoringSignal{State: "healthy", Source: "configuration", Detail: "provider_online"}
}

func resourceMonitoringSignal(active int, healthy int) ProviderMonitoringSignal {
	if active == 0 {
		return ProviderMonitoringSignal{State: "unknown", Source: "configuration", Detail: "no_active_resources"}
	}
	successRate := float64(healthy) / float64(active) * 100
	switch {
	case healthy == 0:
		return ProviderMonitoringSignal{State: "down", Source: "configuration", Detail: "no_healthy_resources", Samples: active, SuccessRate: successRate}
	case healthy < active:
		return ProviderMonitoringSignal{State: "degraded", Source: "configuration", Detail: "some_resources_unhealthy", Samples: active, SuccessRate: successRate}
	default:
		return ProviderMonitoringSignal{State: "healthy", Source: "configuration", Detail: "resources_healthy", Samples: active, SuccessRate: successRate}
	}
}

func aggregateProviderMonitoringState(configuration ProviderMonitoringSignal, resources ProviderMonitoringSignal, probe ProviderMonitoringSignal, gateway ProviderMonitoringSignal) (string, string) {
	if configuration.State == "down" {
		return "down", "configuration:" + configuration.Detail
	}
	if resources.State == "down" {
		return "down", "configuration:" + resources.Detail
	}
	if gateway.State == "down" {
		return "down", "gateway_request:" + firstNonEmpty(gateway.ErrorCode, gateway.Detail)
	}
	if resources.State == "degraded" || probe.State == "degraded" || gateway.State == "degraded" {
		signal := probe
		if gateway.State == "degraded" {
			signal = gateway
		} else if resources.State == "degraded" {
			signal = resources
		}
		return "degraded", signal.Source + ":" + firstNonEmpty(signal.ErrorCode, signal.Detail)
	}
	if probe.State == "healthy" {
		return "healthy", "active_probe:ok"
	}
	if gateway.State == "healthy" {
		return "healthy", "gateway_request:ok"
	}
	return "unknown", "awaiting_observation"
}

func providerMonitoringStatusLabel(state string) string {
	switch state {
	case "healthy":
		return "Healthy"
	case "degraded":
		return "Degraded"
	case "down":
		return "Functional Down"
	default:
		return "Awaiting Test"
	}
}

func providerMonitoringQuality(state string, gateway ProviderMonitoringSignal, activeResources int, healthyResources int) int {
	resourceScore := 100.0
	if activeResources > 0 {
		resourceScore = float64(healthyResources) / float64(activeResources) * 100
	}
	availability := 95.0
	if gateway.Samples > 0 {
		availability = gateway.SuccessRate
	}
	score := availability*0.7 + resourceScore*0.3
	if state == "down" {
		score = math.Min(score, 45)
	} else if state == "unknown" {
		score = math.Min(score, 80)
	}
	return int(math.Round(math.Max(0, math.Min(100, score))))
}

func startOfUTCDay(value time.Time) time.Time {
	value = value.UTC()
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.UTC)
}

func (s *Server) populateProviderQuotaSummaries(snapshots []ProviderMonitoringSnapshot, resources []ProviderResource) {
	for providerIndex := range snapshots {
		snapshot := &snapshots[providerIndex]
		if !snapshot.Quota.Supported {
			continue
		}
		activeResources := 0
		for _, resource := range resources {
			if resource.ProviderID != snapshot.Provider.ID || resource.Status != StatusActive {
				continue
			}
			activeResources++
			if snapshot.Provider.Type == ProviderOpenAICompatible && !isOpenCodeGoQuotaResource(snapshot.Provider, resource) {
				continue
			}
			account := ProviderQuotaAccountSummary{ResourceID: resource.ID, ResourceName: resource.Name}
			if quota, ok := s.cachedMonitoringQuotaForProvider(snapshot.Provider, resource.ID); ok {
				account.Quota = quota
			} else {
				account.ErrorCode = "quota_not_cached"
			}
			appendProviderQuotaAccount(&snapshot.Quota, account)
		}
		if activeResources == 0 && isOpenCodeGoProvider(snapshot.Provider) {
			account := ProviderQuotaAccountSummary{ResourceID: snapshot.Provider.ID, ResourceName: snapshot.Provider.Name}
			if quota, ok := s.cachedMonitoringQuotaForProvider(snapshot.Provider, snapshot.Provider.ID); ok {
				account.Quota = quota
			} else {
				account.ErrorCode = "quota_not_cached"
			}
			appendProviderQuotaAccount(&snapshot.Quota, account)
		}
	}
	for index := range snapshots {
		sort.Slice(snapshots[index].Quota.Accounts, func(i, j int) bool {
			return snapshots[index].Quota.Accounts[i].ResourceName < snapshots[index].Quota.Accounts[j].ResourceName
		})
	}
}

func appendProviderQuotaAccount(summary *ProviderQuotaSummary, account ProviderQuotaAccountSummary) {
	summary.Accounts = append(summary.Accounts, account)
	if len(account.Quota) == 0 {
		summary.FailedAccounts++
		return
	}
	summary.SuccessfulAccounts++
	mergeProviderQuotaSummary(summary, account.Quota)
}

func (s *Server) cachedMonitoringQuotaForProvider(provider Provider, id string) (ProviderAccountQuotaSnapshot, bool) {
	if provider.Type != ProviderOpenAICompatible {
		return s.cachedProviderMonitoringQuota(id, 0)
	}
	target, err := s.store.withOpenCodeGoQuotaTarget(context.Background(), id, nil, nil)
	if err != nil || target.revision.providerID != provider.ID {
		return nil, false
	}
	if _, ok := cachedOpenCodeGoQuota(target.observation, 0); !ok {
		return nil, false
	}
	return providerMonitoringQuotaSnapshotFromJSON(target.observation.QuotaSnapshot)
}

type ProviderAccountQuotaSnapshot map[string]any

func (s *Server) queryProviderMonitoringQuota(ctx context.Context, provider Provider, resource ProviderResource) (ProviderAccountQuotaSnapshot, error) {
	descriptor, supported := s.adapterRegistry.Describe(provider.Type)
	if !supported || !providerQuotaSupported(provider, descriptor) {
		return nil, NewHTTPError(http.StatusBadRequest, "provider_resource_quota_unsupported", "Quota is not available for this provider resource")
	}
	if provider.Type == ProviderOpenAICompatible {
		if resource.ID != provider.ID && !isOpenCodeGoQuotaResource(provider, resource) {
			return nil, openCodeGoQuotaUnsupported()
		}
		quota, err := s.queryOpenCodeGoQuotaCached(ctx, resource.ID, false)
		if err != nil {
			return nil, err
		}
		snapshot, _ := providerMonitoringQuotaSnapshot(quota, time.Now().UTC())
		return snapshot, nil
	}
	if quota, ok := s.cachedProviderMonitoringQuota(resource.ID, providerMonitoringQuotaTTL); ok {
		return quota, nil
	}
	result, handled, err := s.executeProviderCapabilityAction(ctx, AdminUser{ID: "system", Name: "System", Role: "system"}, provider.Type, AdapterCapabilityQuota, "quota.read", map[string]any{
		"resource_id": resource.ID,
		"refresh":     false,
	}, providerPluginActionOptions{
		ApplySideEffects: true,
		ResourceType:     resource.ResourceType,
	})
	if err != nil {
		if AsHTTPError(err).Status >= http.StatusInternalServerError {
			if stale, staleOK := s.cachedProviderMonitoringQuota(resource.ID, 0); staleOK {
				return stale, nil
			}
		}
		return nil, err
	}
	if !handled {
		return nil, NewHTTPError(http.StatusBadRequest, "provider_resource_quota_unsupported", "Quota is not available for this provider resource")
	}
	quota, ok := providerMonitoringQuotaSnapshot(result.Data, time.Now().UTC())
	if !ok {
		return nil, NewHTTPError(http.StatusBadGateway, "provider_quota_invalid_result", "Provider quota returned an invalid result")
	}
	return quota, nil
}

const providerMonitoringQuotaTTL = 60 * time.Second

func (s *Server) cachedProviderMonitoringQuota(resourceID string, ttl time.Duration) (ProviderAccountQuotaSnapshot, bool) {
	observation, ok := s.store.GetProviderResourceObservation(resourceID)
	if !ok || observation.QuotaFetchedAt == nil || strings.TrimSpace(observation.QuotaSnapshot) == "" {
		return nil, false
	}
	if ttl > 0 && time.Since(observation.QuotaFetchedAt.UTC()) > ttl {
		return nil, false
	}
	return providerMonitoringQuotaSnapshotFromJSON(observation.QuotaSnapshot)
}

func providerMonitoringQuotaSnapshot(data any, now time.Time) (ProviderAccountQuotaSnapshot, bool) {
	snapshot, _, _, ok := pluginActionResultQuotaSnapshot(data, now)
	if !ok {
		return nil, false
	}
	return ProviderAccountQuotaSnapshot(snapshot), true
}

func providerMonitoringQuotaSnapshotFromJSON(data string) (ProviderAccountQuotaSnapshot, bool) {
	var snapshot map[string]any
	decoder := json.NewDecoder(strings.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&snapshot); err != nil || len(snapshot) == 0 {
		return nil, false
	}
	return ProviderAccountQuotaSnapshot(snapshot), true
}

func mergeProviderQuotaSummary(summary *ProviderQuotaSummary, quota ProviderAccountQuotaSnapshot) {
	if remaining, known := providerQuotaRemainingPercent(quota); known && (summary.RemainingPercent == nil || remaining < *summary.RemainingPercent) {
		summary.RemainingPercent = &remaining
		summary.PlanType = quotaString(quota["plan_type"])
	} else if summary.RemainingPercent == nil && summary.PlanType == "" {
		summary.PlanType = quotaString(quota["plan_type"])
	}
	if fetchedAt := quotaInt64(quota["fetched_at"]); fetchedAt > summary.FetchedAt {
		summary.FetchedAt = fetchedAt
	}
	summary.LimitReached = summary.LimitReached || providerQuotaLimitReached(quota)
	for _, window := range providerQuotaWindows(quota) {
		resetAt := quotaInt64(window["reset_at"])
		if resetAt <= 0 {
			continue
		}
		if summary.EarliestResetAt == 0 || resetAt < summary.EarliestResetAt {
			summary.EarliestResetAt = resetAt
		}
	}
}

func providerQuotaRemainingPercent(quota ProviderAccountQuotaSnapshot) (float64, bool) {
	if remaining, ok := quotaFloat64(quota["remaining_percent"]); ok {
		return math.Max(0, math.Min(100, remaining)), true
	}
	if used, ok := quotaFloat64(quota["used_percent"]); ok {
		return math.Max(0, math.Min(100, 100-used)), true
	}
	used, known := maxProviderQuotaUsedPercent(providerQuotaWindows(quota))
	if used == 0 && providerQuotaLimitReached(quota) {
		return 0, true
	}
	return math.Max(0, math.Min(100, 100-used)), known
}

func providerQuotaLimitReached(quota ProviderAccountQuotaSnapshot) bool {
	if limited, ok := quotaBool(quota["limit_reached"]); ok && limited {
		return true
	}
	if allowed, ok := quotaBool(quota["allowed"]); ok && !allowed {
		return true
	}
	if rateLimit, ok := quotaObject(quota["rate_limit"]); ok {
		if limited, ok := quotaBool(rateLimit["limit_reached"]); ok && limited {
			return true
		}
		if allowed, ok := quotaBool(rateLimit["allowed"]); ok && !allowed {
			return true
		}
	}
	return false
}

func providerQuotaWindows(quota ProviderAccountQuotaSnapshot) []map[string]any {
	var windows []map[string]any
	for _, key := range []string{"primary_window", "secondary_window"} {
		if window, ok := quotaObject(quota[key]); ok {
			windows = append(windows, window)
		}
	}
	if rateLimit, ok := quotaObject(quota["rate_limit"]); ok {
		for _, key := range []string{"primary_window", "secondary_window"} {
			if window, ok := quotaObject(rateLimit[key]); ok {
				windows = append(windows, window)
			}
		}
	}
	if rawWindows, ok := quota["windows"].([]any); ok {
		for _, rawWindow := range rawWindows {
			if window, ok := quotaObject(rawWindow); ok {
				windows = append(windows, window)
			}
		}
	}
	return windows
}

func maxProviderQuotaUsedPercent(windows []map[string]any) (float64, bool) {
	used := 0.0
	known := false
	for _, window := range windows {
		if value, ok := quotaFloat64(window["used_percent"]); ok {
			used = math.Max(used, value)
			known = true
		}
	}
	return used, known
}

func quotaObject(value any) (map[string]any, bool) {
	object, ok := value.(map[string]any)
	return object, ok
}

func quotaString(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func quotaBool(value any) (bool, bool) {
	boolean, ok := value.(bool)
	return boolean, ok
}

func quotaInt64(value any) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	case float64:
		if typed > 0 && typed == math.Trunc(typed) {
			return int64(typed)
		}
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return parsed
		}
	}
	return 0
}

func quotaFloat64(value any) (float64, bool) {
	switch typed := value.(type) {
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case float64:
		return typed, !math.IsNaN(typed) && !math.IsInf(typed, 0)
	case json.Number:
		if parsed, err := typed.Float64(); err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
			return parsed, true
		}
	}
	return 0, false
}

func providerObservationSuccess(statusCode int, errorCode string) bool {
	if statusCode >= 200 && statusCode < 400 {
		return true
	}
	if statusCode >= 400 && statusCode < 500 && statusCode != 429 {
		code := strings.ToLower(strings.TrimSpace(errorCode))
		return !strings.Contains(code, "auth") && !strings.Contains(code, "credential")
	}
	return false
}
