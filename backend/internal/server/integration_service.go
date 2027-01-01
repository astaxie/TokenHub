package server

import (
	"context"
	"net/http"
	"strings"
	"time"
)

type IntegrationService struct {
	store    Store
	registry *AdapterRegistry
	client   *http.Client
}

type ProviderProbeBatchResult struct {
	ProviderID string                `json:"provider_id"`
	Healthy    bool                  `json:"healthy"`
	Succeeded  int                   `json:"succeeded"`
	Failed     int                   `json:"failed"`
	Results    []ProviderProbeResult `json:"results,omitempty"`
	Errors     []string              `json:"errors,omitempty"`
}

func NewIntegrationService(store Store, registry *AdapterRegistry, clients ...*http.Client) *IntegrationService {
	client := http.DefaultClient
	if len(clients) > 0 && clients[0] != nil {
		client = clients[0]
	}
	return &IntegrationService{store: store, registry: registry, client: client}
}

func (s *IntegrationService) TestProviderResource(ctx context.Context, resourceID string, request *ProviderProbeRequest) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resource, ok := integrationProviderResource(s.store, resourceID)
	if !ok {
		return nil, NewHTTPError(http.StatusNotFound, "provider_resource_not_found", "Provider resource not found")
	}
	provider, ok := integrationProvider(s.store, resource.ProviderID)
	if !ok {
		return nil, NewHTTPError(http.StatusNotFound, "provider_not_found", "Provider not found")
	}
	adapter, err := s.registry.Resolve(provider.Type)
	if err != nil {
		return nil, err
	}
	descriptor, described := s.registry.Describe(provider.Type)
	prober, supported := adapter.(ProviderResourceProber)
	supported = supported && described && adapterSupports(descriptor, AdapterCapabilityProbe)
	if !supported {
		if described && descriptor.ProviderPolicy.StoreProbeFallback {
			return s.store.TestProviderResource(resourceID)
		}
		effective := effectiveProviderResourceConfig(provider, &resource)
		descriptor, _ := s.registry.Describe(effective.Type)
		if err := validateProviderHeaderSupportWithRegistry(s.registry, effective.Type, effective.Headers); err != nil {
			return nil, err
		}
		startedAt := time.Now()
		_, probeErr := CustomProviderCatalogFromUpstreamWithDescriptor(ctx, s.client, ProviderCreateRequest{
			Type: effective.Type, BaseURL: effective.BaseURL, APIKey: effective.APIKey,
			Headers: effective.Headers, SensitiveHeaders: effective.SensitiveHeaders, Options: effective.Options,
		}, descriptor)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.finishProbe(ctx, provider, resource, startedAt, probeErr, Usage{})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if probeErr != nil {
			return nil, probeErr
		}
		return s.store.RecoverProviderResource(resourceID)
	}
	probeRequest := prober.DefaultProbeRequest()
	if request != nil {
		probeRequest = *request
	}
	startedAt := time.Now()
	result, err := prober.Probe(ctx, provider, resource, probeRequest)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	s.finishProbe(ctx, provider, resource, startedAt, err, result.Usage)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, err
	}
	// An adapter probe that reached the upstream and came back clean is strong
	// enough to clear the breaker. The catalog-discovery fallback performs the
	// same upstream check and recovers its resource before returning above.
	if _, recoverErr := s.store.RecoverProviderResource(resource.ID); recoverErr != nil {
		return nil, recoverErr
	}
	return result, nil
}

func (s *IntegrationService) TestProvider(ctx context.Context, providerID string) (any, error) {
	return s.testProvider(ctx, providerID, true)
}

func (s *IntegrationService) recordManualProbe(ctx context.Context, providerID string, success bool) (Provider, error) {
	return s.store.RecordProviderProbe(ctx, ProviderObservation{
		ID: NewID("pob"), ProviderID: providerID, Source: "manual_probe", Success: success, ObservedAt: time.Now().UTC(),
	})
}

// The scheduler persists the probe outcome and routing health together.
func (s *IntegrationService) testProvider(ctx context.Context, providerID string, manual bool) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	provider, ok := integrationProvider(s.store, providerID)
	if !ok {
		return nil, NewHTTPError(http.StatusNotFound, "provider_not_found", "Provider not found")
	}
	adapter, err := s.registry.Resolve(provider.Type)
	if err != nil {
		return nil, err
	}
	descriptor, described := s.registry.Describe(provider.Type)
	succeeded := func() (Provider, error) {
		if !manual {
			return Provider{}, nil
		}
		return s.recordManualProbe(ctx, providerID, true)
	}
	failed := func(err error) (any, error) {
		if manual {
			if _, writeErr := s.recordManualProbe(ctx, providerID, false); writeErr != nil {
				return nil, writeErr
			}
		}
		return nil, err
	}
	if healthProber, supported := resolveProviderHealthProber(s.registry, provider.Type, adapter); supported {
		result, probeErr := healthProber.ProbeProvider(ctx, effectiveProviderResourceConfig(provider, nil))
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if probeErr != nil {
			return failed(probeErr)
		}
		_, err = succeeded()
		return result, err
	}
	if _, supported := adapter.(ProviderResourceProber); !supported || !described || !adapterSupports(descriptor, AdapterCapabilityProbe) {
		if described && descriptor.ProviderPolicy.StoreProbeFallback {
			if manual && provider.Status != StatusActive {
				return s.store.TestProvider(providerID)
			}
			return succeeded()
		}
		effectiveProvider := effectiveProviderResourceConfig(provider, nil)
		var firstResourceErr error
		for _, resource := range s.store.ListProviderResources() {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if resource.ProviderID == providerID && resource.Status == StatusActive {
				result, probeErr := s.TestProviderResource(ctx, resource.ID, nil)
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if probeErr != nil {
					if firstResourceErr == nil {
						firstResourceErr = probeErr
					}
					continue
				}
				_, err = succeeded()
				return result, err
			}
		}
		if firstResourceErr != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return failed(firstResourceErr)
		}
		if err := validateProviderHeaderSupportWithRegistry(s.registry, effectiveProvider.Type, effectiveProvider.Headers); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return failed(err)
		}
		descriptor, _ := s.registry.Describe(effectiveProvider.Type)
		_, probeErr := CustomProviderCatalogFromUpstreamWithDescriptor(ctx, s.client, ProviderCreateRequest{
			Type: effectiveProvider.Type, BaseURL: effectiveProvider.BaseURL, APIKey: effectiveProvider.APIKey,
			Headers: effectiveProvider.Headers, SensitiveHeaders: effectiveProvider.SensitiveHeaders, Options: effectiveProvider.Options,
		}, descriptor)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if probeErr != nil {
			return failed(probeErr)
		}
		return succeeded()
	}
	result := ProviderProbeBatchResult{ProviderID: providerID}
	var firstErr error
	for _, resource := range s.store.ListProviderResources() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if resource.ProviderID != providerID || resource.Status != StatusActive {
			continue
		}
		probe, probeErr := s.TestProviderResource(ctx, resource.ID, nil)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if probeErr != nil {
			result.Failed++
			result.Errors = append(result.Errors, AsHTTPError(probeErr).Code)
			if firstErr == nil {
				firstErr = probeErr
			}
			continue
		}
		if typed, ok := probe.(ProviderProbeResult); ok {
			result.Results = append(result.Results, typed)
		}
		result.Succeeded++
	}
	result.Healthy = result.Succeeded > 0
	if result.Succeeded == 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, NewHTTPError(http.StatusConflict, "provider_resource_required", "Provider has no active account resource to test")
	}
	_, err = succeeded()
	return result, err
}

func resolveProviderHealthProber(registry *AdapterRegistry, providerType string, adapters ...any) (ProviderHealthProber, bool) {
	var adapter any
	if len(adapters) > 0 {
		adapter = adapters[0]
	} else {
		resolved, err := registry.Resolve(providerType)
		if err != nil {
			return nil, false
		}
		adapter = resolved
	}
	healthProber, supported := adapter.(ProviderHealthProber)
	if !supported {
		return nil, false
	}
	descriptor, described := registry.Describe(providerType)
	return healthProber, described && adapterSupports(descriptor, AdapterCapabilityProbe)
}

func (s *IntegrationService) finishProbe(ctx context.Context, provider Provider, resource ProviderResource, startedAt time.Time, err error, usage Usage) {
	if ctx != nil && ctx.Err() != nil {
		return
	}
	disposition := providerErrorDisposition(err)
	if err == nil {
		s.store.FinishProviderResourceAttempt(ctx, resource.ID, "", AttemptSucceeded, usage)
	} else if disposition == ProviderErrorQuotaExhausted || disposition == ProviderErrorAuthBroken || disposition == ProviderErrorResourceBroken {
		s.store.FinishProviderResourceAttempt(ctx, resource.ID, "", AttemptFailed, usage)
	}
	if ctx != nil && ctx.Err() != nil {
		return
	}
	_, code := statusAndCode(err)
	s.store.RecordProviderObservation(ProviderObservation{
		ProviderID:  provider.ID,
		ResourceID:  resource.ID,
		AdapterType: provider.Type,
		Source:      "active_probe",
		Operation:   "responses",
		Success:     err == nil,
		LatencyMS:   time.Since(startedAt).Milliseconds(),
		ErrorCode:   strings.TrimSpace(code),
	})
}

func integrationProvider(store Store, providerID string) (Provider, bool) {
	return store.GetProvider(providerID)
}

func integrationProviderResource(store Store, resourceID string) (ProviderResource, bool) {
	return store.GetProviderResource(resourceID)
}
