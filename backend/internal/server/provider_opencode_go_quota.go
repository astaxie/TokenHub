package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	openCodeGoQuotaURL     = "https://opencode.ai/inference/go/v1/usage"
	openCodeGoQuotaTimeout = 20 * time.Second
	openCodeGoQuotaTTL     = 60 * time.Second
)

type OpenCodeGoQuotaWindow struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	UsedPercent float64 `json:"used_percent"`
	ResetAt     int64   `json:"reset_at,omitempty"`
}

type OpenCodeGoQuota struct {
	UsedPercent      float64                 `json:"used_percent"`
	RemainingPercent float64                 `json:"remaining_percent"`
	LimitReached     bool                    `json:"limit_reached"`
	Windows          []OpenCodeGoQuotaWindow `json:"windows"`
	FetchedAt        int64                   `json:"fetched_at"`
}

type openCodeGoQuotaAPIWindow struct {
	Status   string   `json:"status"`
	Percent  *float64 `json:"percent"`
	ResetsAt string   `json:"resetsAt"`
}

type openCodeGoQuotaAPIUsage struct {
	Rolling *openCodeGoQuotaAPIWindow `json:"rolling"`
	Weekly  *openCodeGoQuotaAPIWindow `json:"weekly"`
	Monthly *openCodeGoQuotaAPIWindow `json:"monthly"`
}

type openCodeGoQuotaAPIResponse struct {
	Usage *openCodeGoQuotaAPIUsage `json:"usage"`
}

func isOpenCodeGoProvider(provider Provider) bool {
	if provider.Type != ProviderOpenAICompatible {
		return false
	}
	if strings.TrimSpace(provider.BaseURL) != "" {
		return isOfficialOpenCodeGoBaseURL(provider.BaseURL)
	}
	return strings.EqualFold(strings.TrimSpace(provider.Options["catalog_id"]), "opencode-go")
}

func isOfficialOpenCodeGoBaseURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || !strings.EqualFold(parsed.Hostname(), "opencode.ai") || parsed.User != nil || (parsed.Port() != "" && parsed.Port() != "443") {
		return false
	}
	path := strings.TrimSuffix(parsed.Path, "/")
	return path == "/zen/go" || strings.HasPrefix(path, "/zen/go/") ||
		path == "/inference/go" || strings.HasPrefix(path, "/inference/go/")
}

func providerQuotaSupported(provider Provider, descriptor AdapterDescriptor) bool {
	if !adapterSupports(descriptor, AdapterCapabilityQuota) {
		return false
	}
	if provider.Type == ProviderOpenAICompatible {
		return isOpenCodeGoProvider(provider)
	}
	return true
}

func isOpenCodeGoQuotaResource(provider Provider, resource ProviderResource) bool {
	// An explicit resource endpoint must not inherit a catalog assertion
	// from its parent when the resource points to another service.
	return resource.ProviderID == provider.ID && resource.Status == StatusActive &&
		resource.ResourceType == ProviderResourceAPIKey &&
		isOpenCodeGoProvider(provider) &&
		(resource.BaseURL == "" || isOfficialOpenCodeGoBaseURL(resource.BaseURL))
}

func openCodeGoQuotaUnsupported() error {
	return NewHTTPError(http.StatusBadRequest, "provider_resource_quota_unsupported", "Quota is only available for OpenCode Go targets")
}

func (s *Server) queryOpenCodeGoQuotaCached(ctx context.Context, targetID string, force bool) (OpenCodeGoQuota, error) {
	targetID = strings.TrimSpace(targetID)
	var quota OpenCodeGoQuota
	err := s.store.RunClusterOperation(ctx, "provider-quota:"+targetID, func(leaseCtx context.Context) error {
		target, err := s.store.withOpenCodeGoQuotaTarget(leaseCtx, targetID, nil, nil)
		if err != nil {
			return err
		}
		if !force {
			if cached, ok := cachedOpenCodeGoQuota(target.observation, openCodeGoQuotaTTL); ok {
				quota = cached
				return nil
			}
		}
		startedAt := time.Now()
		fetched, fetchErr := fetchOpenCodeGoQuotaWithClient(leaseCtx, s.upstreamClient, openCodeGoQuotaURL, target.credentials)
		current, err := s.store.withOpenCodeGoQuotaTarget(leaseCtx, targetID, &target.revision, quotaIfSuccessful(fetched, fetchErr))
		if err != nil {
			return err
		}
		observation := ProviderObservation{
			ProviderID: target.revision.providerID, ResourceID: target.resourceID, AdapterType: ProviderOpenAICompatible,
			Source: "quota", Operation: "quota", Success: fetchErr == nil, LatencyMS: time.Since(startedAt).Milliseconds(),
		}
		if fetchErr != nil {
			observation.ErrorCode = AsHTTPError(fetchErr).Code
		}
		s.store.RecordProviderObservation(observation)
		if fetchErr != nil {
			switch observation.ErrorCode {
			case "opencode_go_quota_request_failed", "opencode_go_quota_upstream_error":
				if stale, ok := cachedOpenCodeGoQuota(current.observation, 0); ok {
					quota = stale
					return nil
				}
			}
			return fetchErr
		}
		quota = fetched
		return nil
	})
	return quota, err
}

func quotaIfSuccessful(quota OpenCodeGoQuota, err error) *OpenCodeGoQuota {
	if err != nil {
		return nil
	}
	return &quota
}

func cachedOpenCodeGoQuota(observation ProviderResourceObservation, ttl time.Duration) (OpenCodeGoQuota, bool) {
	if observation.AdapterType != ProviderOpenAICompatible || observation.QuotaFetchedAt == nil ||
		(ttl > 0 && time.Since(*observation.QuotaFetchedAt) > ttl) {
		return OpenCodeGoQuota{}, false
	}
	var quota OpenCodeGoQuota
	if json.Unmarshal([]byte(observation.QuotaSnapshot), &quota) != nil || len(quota.Windows) == 0 {
		return OpenCodeGoQuota{}, false
	}
	return quota, true
}

func fetchOpenCodeGoQuotaWithClient(ctx context.Context, client *http.Client, endpoint string, creds ProviderResourceCredentials) (OpenCodeGoQuota, error) {
	apiKey := strings.TrimSpace(creds.AccessToken)
	if apiKey == "" {
		return OpenCodeGoQuota{}, NewHTTPError(http.StatusBadRequest, "opencode_go_api_key_missing", "OpenCode Go API key is missing")
	}
	callCtx, cancel := context.WithTimeout(ctx, openCodeGoQuotaTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return OpenCodeGoQuota{}, NewHTTPError(http.StatusBadGateway, "opencode_go_quota_request_failed", "Failed to create OpenCode Go quota request")
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	if client == nil {
		client = &http.Client{Timeout: openCodeGoQuotaTimeout}
	}
	singleRequest := *client
	singleRequest.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := singleRequest.Do(req)
	if err != nil {
		if egressErr := providerEgressFailure(err); egressErr != nil {
			return OpenCodeGoQuota{}, egressErr
		}
		return OpenCodeGoQuota{}, NewHTTPError(http.StatusBadGateway, "opencode_go_quota_request_failed", fmt.Sprintf("OpenCode Go quota request failed: %v", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return OpenCodeGoQuota{}, openCodeGoQuotaUpstreamError(resp.StatusCode)
	}
	var payload openCodeGoQuotaAPIResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil || payload.Usage == nil {
		return OpenCodeGoQuota{}, NewHTTPError(http.StatusBadGateway, "opencode_go_quota_invalid_response", "OpenCode Go quota endpoint returned an invalid response")
	}
	quota, ok := buildOpenCodeGoQuota(*payload.Usage, time.Now().UTC())
	if !ok {
		return OpenCodeGoQuota{}, NewHTTPError(http.StatusBadGateway, "opencode_go_quota_invalid_response", "OpenCode Go quota endpoint returned an invalid response")
	}
	return quota, nil
}

func buildOpenCodeGoQuota(usage openCodeGoQuotaAPIUsage, now time.Time) (OpenCodeGoQuota, bool) {
	entries := []struct {
		key    string
		label  string
		window *openCodeGoQuotaAPIWindow
	}{
		{key: "rolling", label: "Rolling", window: usage.Rolling},
		{key: "weekly", label: "Weekly", window: usage.Weekly},
		{key: "monthly", label: "Monthly", window: usage.Monthly},
	}
	quota := OpenCodeGoQuota{FetchedAt: now.UTC().Unix(), Windows: []OpenCodeGoQuotaWindow{}}
	for _, entry := range entries {
		if entry.window == nil {
			continue
		}
		quota.LimitReached = quota.LimitReached || entry.window.Status == "rate-limited"
		if entry.window.Percent == nil || *entry.window.Percent < 0 {
			continue
		}
		window := OpenCodeGoQuotaWindow{Key: entry.key, Label: entry.label, UsedPercent: *entry.window.Percent}
		if resetAt, ok := parseOpenCodeGoQuotaResetAt(entry.window.ResetsAt); ok {
			window.ResetAt = resetAt
		}
		quota.Windows = append(quota.Windows, window)
		if window.UsedPercent > quota.UsedPercent {
			quota.UsedPercent = window.UsedPercent
		}
		quota.LimitReached = quota.LimitReached || window.UsedPercent >= 100
	}
	if len(quota.Windows) == 0 {
		return OpenCodeGoQuota{}, false
	}
	quota.RemainingPercent = max(0, 100-quota.UsedPercent)
	return quota, true
}

func parseOpenCodeGoQuotaResetAt(value string) (int64, bool) {
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	if err != nil {
		return 0, false
	}
	return parsed.Unix(), true
}

func openCodeGoQuotaUpstreamError(status int) error {
	switch status {
	case http.StatusUnauthorized:
		return NewHTTPError(http.StatusBadGateway, "opencode_go_quota_unauthorized", "OpenCode Go quota request was unauthorized")
	case http.StatusForbidden:
		return NewHTTPError(http.StatusBadGateway, "opencode_go_quota_forbidden", "OpenCode Go quota request was forbidden")
	case http.StatusTooManyRequests:
		return NewHTTPError(http.StatusTooManyRequests, "opencode_go_quota_rate_limited", "OpenCode Go quota endpoint rate limited the request")
	default:
		return NewHTTPError(http.StatusBadGateway, "opencode_go_quota_upstream_error", fmt.Sprintf("OpenCode Go quota endpoint returned %d", status))
	}
}
