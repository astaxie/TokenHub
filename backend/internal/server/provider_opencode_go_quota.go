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
	Status   string  `json:"status"`
	Percent  float64 `json:"percent"`
	ResetsAt string  `json:"resetsAt"`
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
	if strings.EqualFold(strings.TrimSpace(provider.Options["catalog_id"]), "opencode-go") {
		return true
	}
	return isOfficialOpenCodeGoBaseURL(provider.BaseURL)
}

func isOfficialOpenCodeGoBaseURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || !strings.EqualFold(parsed.Hostname(), "opencode.ai") || parsed.User != nil {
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

func (s *Server) openCodeGoQuotaTarget(targetID string) (Provider, *ProviderResource, error) {
	if resource, ok := s.providerResourceByID(targetID); ok {
		provider, ok := s.store.GetProvider(resource.ProviderID)
		if !ok {
			return Provider{}, nil, NewHTTPError(http.StatusNotFound, "provider_not_found", "Provider not found")
		}
		if !isOpenCodeGoProvider(provider) {
			return Provider{}, nil, NewHTTPError(http.StatusBadRequest, "provider_resource_quota_unsupported", "Quota is only available for OpenCode Go providers")
		}
		return provider, &resource, nil
	}
	provider, ok := s.store.GetProvider(targetID)
	if !ok {
		return Provider{}, nil, NewHTTPError(http.StatusNotFound, "provider_not_found", "Provider not found")
	}
	if !isOpenCodeGoProvider(provider) {
		return Provider{}, nil, NewHTTPError(http.StatusBadRequest, "provider_resource_quota_unsupported", "Quota is only available for OpenCode Go providers")
	}
	return provider, nil, nil
}

func (s *Server) queryOpenCodeGoQuotaCached(ctx context.Context, targetID string, force bool) (OpenCodeGoQuota, error) {
	provider, resource, err := s.openCodeGoQuotaTarget(targetID)
	if err != nil {
		return OpenCodeGoQuota{}, err
	}
	if !force {
		if quota, ok := s.cachedOpenCodeGoQuota(targetID, openCodeGoQuotaTTL); ok {
			return quota, nil
		}
	}

	var quota OpenCodeGoQuota
	err = s.store.RunClusterOperation(ctx, "provider-quota:"+targetID, func(leaseCtx context.Context) error {
		if !force {
			if cached, cachedOK := s.cachedOpenCodeGoQuota(targetID, openCodeGoQuotaTTL); cachedOK {
				quota = cached
				return nil
			}
		}
		startedAt := time.Now()
		fetched, fetchErr := s.fetchOpenCodeGoQuota(leaseCtx, provider, resource)
		if fetchErr != nil {
			resourceID := ""
			if resource != nil {
				resourceID = resource.ID
			}
			s.store.RecordProviderObservation(ProviderObservation{
				ProviderID:  provider.ID,
				ResourceID:  resourceID,
				AdapterType: provider.Type,
				Source:      "quota",
				Operation:   "quota",
				Success:     false,
				LatencyMS:   time.Since(startedAt).Milliseconds(),
				ErrorCode:   AsHTTPError(fetchErr).Code,
			})
			return fetchErr
		}
		encoded, encodeErr := json.Marshal(fetched)
		if encodeErr != nil {
			return encodeErr
		}
		fetchedAt := time.Unix(fetched.FetchedAt, 0).UTC()
		if resource != nil {
			if saveErr := s.store.SaveProviderResourceQuotaIfCurrent(leaseCtx, resource.ID, provider.Type, string(encoded), fetchedAt, *resource); saveErr != nil {
				return saveErr
			}
		} else if saveErr := s.store.SaveProviderResourceQuota(targetID, provider.Type, string(encoded), fetchedAt); saveErr != nil {
			return saveErr
		}
		resourceID := ""
		if resource != nil {
			resourceID = resource.ID
		}
		s.store.RecordProviderObservation(ProviderObservation{
			ProviderID:  provider.ID,
			ResourceID:  resourceID,
			AdapterType: provider.Type,
			Source:      "quota",
			Operation:   "quota",
			Success:     true,
			LatencyMS:   time.Since(startedAt).Milliseconds(),
		})
		quota = fetched
		return nil
	})
	if err != nil {
		if AsHTTPError(err).Status >= http.StatusInternalServerError {
			if stale, staleOK := s.cachedOpenCodeGoQuota(targetID, 0); staleOK {
				return stale, nil
			}
		}
		return OpenCodeGoQuota{}, err
	}
	return quota, nil
}

func (s *Server) cachedOpenCodeGoQuota(resourceID string, ttl time.Duration) (OpenCodeGoQuota, bool) {
	observation, ok := s.store.GetProviderResourceObservation(resourceID)
	if !ok || observation.QuotaFetchedAt == nil || strings.TrimSpace(observation.QuotaSnapshot) == "" {
		return OpenCodeGoQuota{}, false
	}
	if ttl > 0 && time.Since(observation.QuotaFetchedAt.UTC()) > ttl {
		return OpenCodeGoQuota{}, false
	}
	var quota OpenCodeGoQuota
	if json.Unmarshal([]byte(observation.QuotaSnapshot), &quota) != nil {
		return OpenCodeGoQuota{}, false
	}
	return quota, true
}

func (s *Server) fetchOpenCodeGoQuota(ctx context.Context, provider Provider, resource *ProviderResource) (OpenCodeGoQuota, error) {
	creds := ProviderResourceCredentials{AccessToken: provider.APIKey}
	if resource != nil {
		var err error
		creds, err = s.store.RefreshProviderResourceCredentials(ctx, resource.ID, false)
		if err != nil {
			return OpenCodeGoQuota{}, err
		}
		if strings.TrimSpace(creds.AccessToken) == "" {
			creds.AccessToken = strings.TrimSpace(provider.APIKey)
		}
	}
	return fetchOpenCodeGoQuotaWithClient(ctx, s.upstreamClient, openCodeGoQuotaURL, creds)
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
	resp, err := client.Do(req)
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
		window := OpenCodeGoQuotaWindow{Key: entry.key, Label: entry.label, UsedPercent: entry.window.Percent}
		if resetAt, ok := parseOpenCodeGoQuotaResetAt(entry.window.ResetsAt); ok {
			window.ResetAt = resetAt
		}
		quota.Windows = append(quota.Windows, window)
		if entry.window.Percent > quota.UsedPercent {
			quota.UsedPercent = entry.window.Percent
		}
		if entry.window.Status == "rate-limited" || entry.window.Percent >= 100 {
			quota.LimitReached = true
		}
	}
	if len(quota.Windows) == 0 {
		return OpenCodeGoQuota{}, false
	}
	quota.RemainingPercent = 100 - quota.UsedPercent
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
