package server

import (
	"context"
	"net/http"
	"testing"
)

func TestOpenCodeGoQuotaMixedEndpoints(t *testing.T) {
	ctx := context.Background()
	calls := 0
	transport := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != openCodeGoQuotaURL {
			return openCodeGoQuotaJSONResponse(nil, http.StatusNotFound, `{}`), nil
		}
		calls++
		if got := r.Header.Get("Authorization"); got != "Bearer official-key" {
			t.Errorf("quota request used the wrong resource credential")
		}
		return openCodeGoQuotaJSONResponse(nil, http.StatusOK, `{"usage":{"rolling":{"percent":25}}}`), nil
	})
	server, store, provider, official := newOpenCodeGoQuotaTestServer(t, map[string]string{"catalog_id": "opencode-go"}, "https://opencode.ai/zen/go/v1", "official-key", transport)
	server.integrations.client = &http.Client{Transport: transport}
	other, err := store.AddProviderResource(ProviderResource{ProviderID: provider.ID, Name: "Other service", Status: StatusActive, BaseURL: "https://example.com/v1", APIKey: "other-key"})
	if err != nil {
		t.Fatal(err)
	}
	server.checkProviderMonitoring(ctx, provider)
	_, handled, err := server.executeProviderCapabilityAction(ctx, AdminUser{}, provider.Type, AdapterCapabilityQuota, "quota.read", map[string]any{"resource_id": other.ID, "refresh": true}, providerPluginActionOptions{ApplySideEffects: true, PreserveActionErrors: true})
	if !handled || AsHTTPError(err).Code != "provider_resource_quota_unsupported" || calls != 1 {
		t.Fatalf("manual override read or mixed pool check: handled=%v, err=%v, quota calls=%d", handled, err, calls)
	}
	snapshots, err := server.providerMonitoringSnapshots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	accounts := snapshots[0].Quota.Accounts
	if len(accounts) != 1 || accounts[0].ResourceID != official.ID || len(accounts[0].Quota) == 0 {
		t.Fatalf("unexpected mixed pool summary: %+v", accounts)
	}
}

func TestOpenCodeGoQuotaKeyRotationAndDeletion(t *testing.T) {
	for _, kind := range []string{"provider", "inherited", "resource"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			const base = "https://opencode.ai/zen/go/v1"
			const body = `{"usage":{"rolling":{"percent":25}}}`
			store := NewMemoryStore()
			provider := store.AddProvider(Provider{Name: "OpenCode Go", Type: ProviderOpenAICompatible, BaseURL: base, APIKey: "old-key"})
			targetID := provider.ID
			if kind != "provider" {
				key := ""
				if kind == "resource" {
					key = "old-key"
				}
				resource, err := store.AddProviderResource(ProviderResource{Name: "Key", ProviderID: provider.ID, Status: StatusActive, APIKey: key})
				if err != nil {
					t.Fatal(err)
				}
				targetID = resource.ID
			}
			rotate := func(key string) error {
				if kind == "resource" {
					_, err := store.UpdateProviderResource(targetID, ProviderResource{APIKey: key})
					return err
				}
				_, err := store.UpdateProvider(provider.ID, Provider{BaseURL: base, APIKey: key})
				return err
			}
			server := New(store)
			calls := 0
			server.upstreamClient = &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				switch calls {
				case 2:
					if r.Header.Get("Authorization") != "Bearer new-key" {
						t.Error("rotation did not take effect")
					}
					return openCodeGoQuotaJSONResponse(nil, http.StatusUnauthorized, `{}`), nil
				case 3:
					// Simulate replacement between the request and persistence.
					if err := rotate("replacement-key"); err != nil {
						t.Error(err)
					}
				}
				return openCodeGoQuotaJSONResponse(nil, http.StatusOK, body), nil
			})}
			if _, err := server.queryOpenCodeGoQuotaCached(ctx, targetID, false); err != nil {
				t.Fatal(err)
			}
			if err := rotate("new-key"); err != nil {
				t.Fatal(err)
			}
			if _, ok := server.cachedMonitoringQuotaForProvider(provider, targetID); ok {
				t.Fatal("rotated key retained the old snapshot")
			}
			if _, err := server.queryOpenCodeGoQuotaCached(ctx, targetID, false); err == nil || AsHTTPError(err).Code != "opencode_go_quota_unauthorized" {
				t.Fatalf("expected authorization failure, got %v", err)
			}
			if _, err := server.queryOpenCodeGoQuotaCached(ctx, targetID, true); err == nil || AsHTTPError(err).Code != "provider_resource_changed" {
				t.Fatalf("expected in-flight revision conflict, got %v", err)
			}
			if _, ok := server.cachedMonitoringQuotaForProvider(provider, targetID); ok {
				t.Fatal("in-flight request restored the old snapshot")
			}
			if _, err := server.queryOpenCodeGoQuotaCached(ctx, targetID, false); err != nil {
				t.Fatal(err)
			}
			if err := store.DeleteProvider(provider.ID); err != nil {
				t.Fatal(err)
			}
			if _, ok := store.GetProviderResourceObservation(targetID); ok {
				t.Fatal("provider deletion left a quota observation")
			}
		})
	}
}

func TestOpenCodeGoQuotaRejectsInvalidWindowsAndRedirects(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		remaining  float64
		invalid    bool
	}{
		{"missing", `{"usage":{"rolling":{}}}`, 0, true},
		{"null", `{"usage":{"rolling":{"percent":null}}}`, 0, true},
		{"zero", `{"usage":{"rolling":{"percent":0},"weekly":{}}}`, 100, false},
		{"overage", `{"usage":{"rolling":{"percent":112}}}`, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
				return openCodeGoQuotaJSONResponse(nil, http.StatusOK, tt.body), nil
			})}
			quota, err := fetchOpenCodeGoQuotaWithClient(context.Background(), client, openCodeGoQuotaURL, ProviderResourceCredentials{AccessToken: "fake-key"})
			if tt.invalid {
				if err == nil || AsHTTPError(err).Code != "opencode_go_quota_invalid_response" {
					t.Fatalf("expected invalid response, got %v", err)
				}
			} else if err != nil || len(quota.Windows) != 1 || quota.RemainingPercent != tt.remaining {
				t.Fatalf("unexpected quota: %+v, %v", quota, err)
			}
		})
	}
	calls := 0
	client := &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		calls++
		response := openCodeGoQuotaJSONResponse(nil, http.StatusFound, `{}`)
		response.Header.Set("Location", "https://other.opencode.ai/redirect")
		return response, nil
	})}
	if _, err := fetchOpenCodeGoQuotaWithClient(context.Background(), client, openCodeGoQuotaURL, ProviderResourceCredentials{AccessToken: "fake-key"}); err == nil || calls != 1 {
		t.Fatalf("quota client accepted a redirect: calls=%d, err=%v", calls, err)
	}
}
