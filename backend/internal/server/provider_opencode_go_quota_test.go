package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newOpenCodeGoQuotaTestServer(t *testing.T, options map[string]string, baseURL string, apiKey string, transport http.RoundTripper) (*Server, *GormStore, Provider, ProviderResource) {
	t.Helper()
	store := NewMemoryStore()
	provider := store.AddProvider(Provider{
		ID:      "prv_opencode_go_test",
		Name:    "OpenCode Go",
		Type:    ProviderOpenAICompatible,
		BaseURL: baseURL,
		Options: options,
		Status:  StatusActive,
		Healthy: true,
	})
	resource, err := store.AddProviderResource(ProviderResource{
		ID:           "rsrc_opencode_go_test",
		ProviderID:   provider.ID,
		Name:         "OpenCode Go Key",
		ResourceType: ProviderResourceAPIKey,
		APIKey:       apiKey,
		Status:       StatusActive,
		Healthy:      true,
	})
	if err != nil {
		t.Fatalf("add provider resource: %v", err)
	}
	server := New(store)
	if transport != nil {
		server.upstreamClient = &http.Client{Transport: transport}
	}
	return server, store, provider, resource
}

func openCodeGoQuotaJSONResponse(request *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    request,
	}
}

func TestOpenCodeGoQuotaFetchPersistsSnapshotAndCaches(t *testing.T) {
	calls := 0
	fail := false
	var gotMethod, gotURL, gotAuth string
	transport := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		gotMethod = req.Method
		gotURL = req.URL.String()
		gotAuth = req.Header.Get("Authorization")
		if fail {
			return openCodeGoQuotaJSONResponse(req, http.StatusInternalServerError, `{"error":"fail"}`), nil
		}
		return openCodeGoQuotaJSONResponse(req, http.StatusOK,
			`{"usage":{"rolling":{"status":"ok","percent":52,"resetsAt":"2026-01-02T03:04:05Z"},"weekly":{"status":"ok","percent":70,"resetsAt":"not-a-timestamp"},"monthly":{"status":"ok","percent":60,"resetsAt":"2026-01-31T00:00:00Z"}}}`), nil
	})
	server, store, _, resource := newOpenCodeGoQuotaTestServer(t, map[string]string{"catalog_id": "opencode-go"}, "https://opencode.ai/zen/go/v1", "sk-opencode-go", transport)

	quota, err := server.queryOpenCodeGoQuotaCached(context.Background(), resource.ID, false)
	if err != nil {
		t.Fatalf("query quota: %v", err)
	}
	if calls != 1 {
		t.Fatalf("quota upstream calls = %d, want 1", calls)
	}
	if gotMethod != http.MethodGet || gotURL != openCodeGoQuotaURL || gotAuth != "Bearer sk-opencode-go" {
		t.Fatalf("unexpected quota request: method=%s url=%s auth=%q", gotMethod, gotURL, gotAuth)
	}
	if quota.UsedPercent != 70 || quota.RemainingPercent != 30 || quota.LimitReached {
		t.Fatalf("unexpected quota summary: %+v", quota)
	}
	if quota.FetchedAt <= 0 || len(quota.Windows) != 3 {
		t.Fatalf("unexpected quota snapshot: %+v", quota)
	}
	rollingResetAt, _ := time.Parse(time.RFC3339, "2026-01-02T03:04:05Z")
	monthlyResetAt, _ := time.Parse(time.RFC3339, "2026-01-31T00:00:00Z")
	if quota.Windows[0] != (OpenCodeGoQuotaWindow{Key: "rolling", Label: "Rolling", UsedPercent: 52, ResetAt: rollingResetAt.Unix()}) ||
		quota.Windows[1] != (OpenCodeGoQuotaWindow{Key: "weekly", Label: "Weekly", UsedPercent: 70}) ||
		quota.Windows[2] != (OpenCodeGoQuotaWindow{Key: "monthly", Label: "Monthly", UsedPercent: 60, ResetAt: monthlyResetAt.Unix()}) {
		t.Fatalf("unexpected quota windows: %+v", quota.Windows)
	}
	observation, ok := store.GetProviderResourceObservation(resource.ID)
	if !ok || observation.QuotaFetchedAt == nil || strings.Contains(observation.QuotaSnapshot, `"plan_type"`) ||
		!strings.Contains(observation.QuotaSnapshot, `"remaining_percent":30`) || !strings.Contains(observation.QuotaSnapshot, `"reset_at"`) {
		t.Fatalf("quota was not persisted as expected: %+v", observation)
	}
	if !strings.Contains(observation.QuotaSnapshot, `{"key":"weekly","label":"Weekly","used_percent":70}`) {
		t.Fatalf("invalid weekly window had an unexpected reset_at: %s", observation.QuotaSnapshot)
	}
	successObservation := false
	for _, item := range store.ListProviderObservations(time.Time{}) {
		if item.ResourceID == resource.ID && item.Source == "quota" && item.Operation == "quota" && item.Success {
			successObservation = true
		}
	}
	if !successObservation {
		t.Fatalf("quota observation was not recorded: %+v", store.ListProviderObservations(time.Time{}))
	}

	if _, err := server.queryOpenCodeGoQuotaCached(context.Background(), resource.ID, false); err != nil {
		t.Fatalf("query cached quota: %v", err)
	}
	if calls != 1 {
		t.Fatalf("cached quota query called upstream: %d", calls)
	}

	fail = true
	stale, err := server.queryOpenCodeGoQuotaCached(context.Background(), resource.ID, true)
	if err != nil {
		t.Fatalf("query quota with stale fallback: %v", err)
	}
	if calls != 2 || stale.UsedPercent != 70 {
		t.Fatalf("stale fallback mismatch: calls=%d quota=%+v", calls, stale)
	}
	hasFailureObservation := false
	for _, item := range store.ListProviderObservations(time.Time{}) {
		if item.ResourceID == resource.ID && item.Source == "quota" && !item.Success {
			hasFailureObservation = true
		}
	}
	if !hasFailureObservation {
		t.Fatal("failed quota observation was not recorded")
	}
}

func TestBuildOpenCodeGoQuotaWindows(t *testing.T) {
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	validReset := "2026-02-03T05:00:00Z"
	invalidReset := "not-a-timestamp"
	tests := []struct {
		name          string
		usage         openCodeGoQuotaAPIUsage
		wantUsed      float64
		wantRemaining float64
		wantLimit     bool
		wantWindows   int
		wantResetAt   int64
	}{
		{
			name: "active windows",
			usage: openCodeGoQuotaAPIUsage{
				Rolling: &openCodeGoQuotaAPIWindow{Status: "ok", Percent: new(float64(25)), ResetsAt: validReset},
				Weekly:  &openCodeGoQuotaAPIWindow{Status: "ok", Percent: new(float64(50)), ResetsAt: invalidReset},
				Monthly: &openCodeGoQuotaAPIWindow{Status: "ok", Percent: new(float64(40))},
			},
			wantUsed: 50, wantRemaining: 50, wantLimit: false, wantWindows: 3, wantResetAt: time.Date(2026, 2, 3, 5, 0, 0, 0, time.UTC).Unix(),
		},
		{
			name: "rate limited window",
			usage: openCodeGoQuotaAPIUsage{
				Rolling: &openCodeGoQuotaAPIWindow{Status: "rate-limited", Percent: new(float64(10))},
				Weekly:  &openCodeGoQuotaAPIWindow{Status: "ok", Percent: new(float64(30))},
				Monthly: &openCodeGoQuotaAPIWindow{Status: "ok", Percent: new(float64(40))},
			},
			wantUsed: 40, wantRemaining: 60, wantLimit: true, wantWindows: 3,
		},
		{
			name: "rate limited window without a percentage",
			usage: openCodeGoQuotaAPIUsage{
				Rolling: &openCodeGoQuotaAPIWindow{Status: "ok", Percent: new(float64(10))},
				Weekly:  &openCodeGoQuotaAPIWindow{Status: "rate-limited"},
			},
			wantUsed: 10, wantRemaining: 90, wantLimit: true, wantWindows: 1,
		},
		{
			name: "percent exhausted window",
			usage: openCodeGoQuotaAPIUsage{
				Rolling: &openCodeGoQuotaAPIWindow{Status: "ok", Percent: new(float64(100))},
				Weekly:  &openCodeGoQuotaAPIWindow{Status: "ok", Percent: new(float64(30))},
				Monthly: &openCodeGoQuotaAPIWindow{Status: "ok", Percent: new(float64(40))},
			},
			wantUsed: 100, wantRemaining: 0, wantLimit: true, wantWindows: 3,
		},
		{
			name:          "partial usage",
			usage:         openCodeGoQuotaAPIUsage{Rolling: &openCodeGoQuotaAPIWindow{Status: "ok", Percent: new(float64(5))}},
			wantUsed:      5,
			wantRemaining: 95,
			wantLimit:     false,
			wantWindows:   1,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			quota, ok := buildOpenCodeGoQuota(test.usage, now)
			if !ok {
				t.Fatal("buildOpenCodeGoQuota returned invalid snapshot")
			}
			if quota.UsedPercent != test.wantUsed || quota.RemainingPercent != test.wantRemaining ||
				quota.LimitReached != test.wantLimit || len(quota.Windows) != test.wantWindows || quota.FetchedAt != now.Unix() {
				t.Fatalf("unexpected quota: %+v", quota)
			}
			if test.wantResetAt > 0 && quota.Windows[0].ResetAt != test.wantResetAt {
				t.Fatalf("unexpected reset_at: %+v", quota.Windows[0])
			}
			if test.wantResetAt == 0 && len(quota.Windows) > 0 && quota.Windows[0].ResetAt != 0 {
				t.Fatalf("expected omitted reset_at: %+v", quota.Windows[0])
			}
		})
	}
	if _, ok := buildOpenCodeGoQuota(openCodeGoQuotaAPIUsage{}, now); ok {
		t.Fatal("empty usage should be rejected")
	}
}

func TestOpenCodeGoProviderGate(t *testing.T) {
	tests := []struct {
		name     string
		provider Provider
		want     bool
	}{
		{name: "catalog id", provider: Provider{Type: ProviderOpenAICompatible, Options: map[string]string{"catalog_id": "opencode-go"}}, want: true},
		{name: "catalog id with proxy base", provider: Provider{Type: ProviderOpenAICompatible, BaseURL: "https://proxy.example.com/v1", Options: map[string]string{"catalog_id": "opencode-go"}}, want: false},
		{name: "zen go official base", provider: Provider{Type: ProviderOpenAICompatible, BaseURL: "https://opencode.ai/zen/go/v1", Options: map[string]string{"catalog_id": "other"}}, want: true},
		{name: "zen go official base without version", provider: Provider{Type: ProviderOpenAICompatible, BaseURL: "https://opencode.ai/zen/go"}, want: true},
		{name: "inference go official base", provider: Provider{Type: ProviderOpenAICompatible, BaseURL: "https://opencode.ai/inference/go/v1/"}, want: true},
		{name: "other opencode base", provider: Provider{Type: ProviderOpenAICompatible, BaseURL: "https://opencode.ai/other/v1"}, want: false},
		{name: "other host", provider: Provider{Type: ProviderOpenAICompatible, BaseURL: "https://example.com/zen/go/v1"}, want: false},
		{name: "insecure official base", provider: Provider{Type: ProviderOpenAICompatible, BaseURL: "http://opencode.ai/zen/go/v1"}, want: false},
		{name: "other provider type", provider: Provider{Type: ProviderOpenAI, Options: map[string]string{"catalog_id": "opencode-go"}}, want: false},
		{name: "no gate signal", provider: Provider{Type: ProviderOpenAICompatible}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := isOpenCodeGoProvider(test.provider); got != test.want {
				t.Fatalf("isOpenCodeGoProvider(%+v) = %v, want %v", test.provider, got, test.want)
			}
		})
	}
}

func TestNonOpenCodeGoOpenAICompatibleQuotaUnsupported(t *testing.T) {
	calls := 0
	server, store, provider, resource := newOpenCodeGoQuotaTestServer(t, map[string]string{"catalog_id": "other"}, "https://api.example.com/v1", "sk-other",
		roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			return openCodeGoQuotaJSONResponse(req, http.StatusOK, `{}`), nil
		}))
	snapshots, err := server.providerMonitoringSnapshots(context.Background())
	if err != nil {
		t.Fatalf("monitoring snapshots: %v", err)
	}
	if len(snapshots) != 1 || snapshots[0].Quota.Supported || len(snapshots[0].Quota.Accounts) != 0 {
		t.Fatalf("non-OpenCode Go provider must not advertise quota: %+v", snapshots)
	}
	if _, err := server.queryProviderMonitoringQuota(context.Background(), provider, resource); AsHTTPError(err) == nil || AsHTTPError(err).Code != "provider_resource_quota_unsupported" {
		t.Fatalf("monitoring quota error = %v", err)
	}
	_, handled, err := server.executeProviderCapabilityAction(context.Background(), AdminUser{ID: "admin", Name: "Admin", Role: "admin"}, ProviderOpenAICompatible, AdapterCapabilityQuota, "quota.read", map[string]any{
		"resource_id": resource.ID,
		"refresh":     false,
	}, providerPluginActionOptions{ApplySideEffects: true, ResourceType: resource.ResourceType})
	if !handled {
		t.Fatal("openai-compatible quota action was not resolved")
	}
	if AsHTTPError(err) == nil || AsHTTPError(err).Code != "provider_resource_quota_unsupported" {
		t.Fatalf("quota action error = %v", err)
	}
	descriptor, ok := server.adapterRegistry.Describe(ProviderOpenAICompatible)
	if !ok || providerQuotaSupported(provider, descriptor) {
		t.Fatalf("provider capability unexpectedly supports quota: %+v", descriptor)
	}
	if calls != 0 {
		t.Fatalf("non-OpenCode Go provider triggered %d upstream calls", calls)
	}
	if _, ok := store.GetProviderResourceObservation(resource.ID); ok {
		t.Fatal("non-OpenCode Go provider recorded a quota observation")
	}
}

func TestOpenCodeGoQuotaSchedulerGate(t *testing.T) {
	quotaBody := `{"usage":{"rolling":{"status":"ok","percent":52,"resetsAt":"2026-01-02T03:04:05Z"},"weekly":{"status":"ok","percent":70,"resetsAt":"2026-01-09T03:04:05Z"},"monthly":{"status":"ok","percent":60,"resetsAt":"2026-01-31T00:00:00Z"}}}`
	tests := []struct {
		name      string
		options   map[string]string
		baseURL   string
		wantCalls int
	}{
		{name: "non-OpenCode Go provider", options: map[string]string{"catalog_id": "other"}, baseURL: "https://api.example.com/v1", wantCalls: 0},
		{name: "OpenCode Go provider", options: map[string]string{"catalog_id": "opencode-go"}, baseURL: "https://opencode.ai/zen/go/v1", wantCalls: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			quotaCalls := 0
			transport := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() == openCodeGoQuotaURL {
					quotaCalls++
					return openCodeGoQuotaJSONResponse(req, http.StatusOK, quotaBody), nil
				}
				return openCodeGoQuotaJSONResponse(req, http.StatusNotFound, `{"error":"probe"}`), nil
			})
			server, _, provider, _ := newOpenCodeGoQuotaTestServer(t, test.options, test.baseURL, "sk-scheduler", transport)
			server.integrations.client = &http.Client{Transport: transport}

			server.checkProviderMonitoring(context.Background(), provider)

			if quotaCalls != test.wantCalls {
				t.Fatalf("scheduler quota calls = %d, want %d", quotaCalls, test.wantCalls)
			}
		})
	}
}

func TestOpenCodeGoQuotaPluginAction(t *testing.T) {
	server, store, _, resource := newOpenCodeGoQuotaTestServer(t, map[string]string{"catalog_id": "opencode-go"}, "https://opencode.ai/zen/go/v1", "sk-action",
		roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			return openCodeGoQuotaJSONResponse(req, http.StatusOK,
				`{"usage":{"rolling":{"status":"ok","percent":52,"resetsAt":"2026-01-02T03:04:05Z"},"weekly":{"status":"ok","percent":30,"resetsAt":"2026-01-09T03:04:05Z"},"monthly":{"status":"ok","percent":20,"resetsAt":"2026-01-31T00:00:00Z"}}}`), nil
		}))
	actionFound := false
	for _, action := range server.pluginActions.List() {
		if action.ActionID != "openai_compatible.quota.read" {
			continue
		}
		actionFound = true
		if action.PluginID != "tokenhub.provider.openai-compatible" || action.Capability != "quota.read" || action.Subject != ProviderOpenAICompatible {
			t.Fatalf("unexpected quota action descriptor: %+v", action)
		}
		if _, ok := action.Metadata["panel_title"]; ok {
			t.Fatalf("quota action must not declare a panel: %+v", action.Metadata)
		}
	}
	if !actionFound {
		t.Fatal("openai_compatible.quota.read action was not registered")
	}

	result, handled, err := server.executeProviderCapabilityAction(context.Background(), AdminUser{ID: "admin", Name: "Admin", Role: "admin"}, ProviderOpenAICompatible, AdapterCapabilityQuota, "quota.read", map[string]any{
		"resource_id": resource.ID,
		"refresh":     true,
	}, providerPluginActionOptions{ApplySideEffects: true, ResourceType: resource.ResourceType})
	if err != nil || !handled {
		t.Fatalf("quota action failed: handled=%v err=%v", handled, err)
	}
	snapshot, ok := result.Data.(map[string]any)
	if !ok {
		t.Fatalf("quota action returned %T", result.Data)
	}
	used, ok := quotaFloat64(snapshot["used_percent"])
	if !ok || used != 52 {
		t.Fatalf("unexpected used_percent: %+v", snapshot)
	}
	if _, ok := snapshot["plan_type"]; ok {
		t.Fatalf("quota snapshot fabricated plan_type: %+v", snapshot)
	}
	if _, ok := store.GetProviderResourceObservation(resource.ID); !ok {
		t.Fatal("quota action did not persist an observation")
	}
}

func TestOpenCodeGoQuotaMissingCredential(t *testing.T) {
	calls := 0
	server, _, _, resource := newOpenCodeGoQuotaTestServer(t, map[string]string{"catalog_id": "opencode-go"}, "https://opencode.ai/zen/go/v1", "",
		roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			return openCodeGoQuotaJSONResponse(req, http.StatusOK, `{}`), nil
		}))
	_, err := server.queryOpenCodeGoQuotaCached(context.Background(), resource.ID, false)
	httpErr := AsHTTPError(err)
	if httpErr.Status != http.StatusBadRequest || httpErr.Code != "opencode_go_api_key_missing" {
		t.Fatalf("missing credential error = %+v", httpErr)
	}
	if calls != 0 {
		t.Fatalf("missing credential triggered %d upstream calls", calls)
	}
}

func TestOpenCodeGoQuotaResourceInheritsProviderAPIKey(t *testing.T) {
	store := NewMemoryStore()
	provider := store.AddProvider(Provider{
		ID:      "prv_opencode_go_inherit",
		Name:    "OpenCode Go",
		Type:    ProviderOpenAICompatible,
		BaseURL: "https://opencode.ai/zen/go/v1",
		APIKey:  "sk-provider-key",
		Options: map[string]string{"catalog_id": "opencode-go"},
		Status:  StatusActive,
		Healthy: true,
	})
	resource, err := store.AddProviderResource(ProviderResource{
		ID:           "rsrc_opencode_go_inherit",
		ProviderID:   provider.ID,
		Name:         "Inherited Key",
		ResourceType: ProviderResourceAPIKey,
		Status:       StatusActive,
		Healthy:      true,
	})
	if err != nil {
		t.Fatalf("add provider resource: %v", err)
	}
	calls := 0
	server := New(store)
	server.upstreamClient = &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if got := req.Header.Get("Authorization"); got != "Bearer sk-provider-key" {
			t.Errorf("Authorization = %q, want provider API key", got)
		}
		return openCodeGoQuotaJSONResponse(req, http.StatusOK,
			`{"usage":{"rolling":{"status":"ok","percent":40,"resetsAt":"2026-01-02T03:04:05Z"}}}`), nil
	})}
	quota, err := server.queryOpenCodeGoQuotaCached(context.Background(), resource.ID, false)
	if err != nil {
		t.Fatalf("query inherited quota: %v", err)
	}
	if calls != 1 || quota.RemainingPercent != 60 {
		t.Fatalf("calls=%d remaining=%v, want 1 call and 60", calls, quota.RemainingPercent)
	}
}

func TestFetchOpenCodeGoQuotaErrors(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantStatus int
		wantCode   string
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, body: `{}`, wantStatus: http.StatusBadGateway, wantCode: "opencode_go_quota_unauthorized"},
		{name: "forbidden", status: http.StatusForbidden, body: `{}`, wantStatus: http.StatusBadGateway, wantCode: "opencode_go_quota_forbidden"},
		{name: "rate limited", status: http.StatusTooManyRequests, body: `{}`, wantStatus: http.StatusTooManyRequests, wantCode: "opencode_go_quota_rate_limited"},
		{name: "upstream error", status: http.StatusInternalServerError, body: `{}`, wantStatus: http.StatusBadGateway, wantCode: "opencode_go_quota_upstream_error"},
		{name: "invalid json", status: http.StatusOK, body: `not-json`, wantStatus: http.StatusBadGateway, wantCode: "opencode_go_quota_invalid_response"},
		{name: "missing usage", status: http.StatusOK, body: `{}`, wantStatus: http.StatusBadGateway, wantCode: "opencode_go_quota_invalid_response"},
		{name: "missing windows", status: http.StatusOK, body: `{"usage":{}}`, wantStatus: http.StatusBadGateway, wantCode: "opencode_go_quota_invalid_response"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				return openCodeGoQuotaJSONResponse(req, test.status, test.body), nil
			})}
			_, err := fetchOpenCodeGoQuotaWithClient(context.Background(), client, openCodeGoQuotaURL, ProviderResourceCredentials{AccessToken: "sk-test"})
			httpErr := AsHTTPError(err)
			if httpErr.Status != test.wantStatus || httpErr.Code != test.wantCode {
				t.Fatalf("error = status %d code %q, want status %d code %q (%v)", httpErr.Status, httpErr.Code, test.wantStatus, test.wantCode, err)
			}
		})
	}
}

func TestOpenCodeGoQuotaMonitoringHTTP(t *testing.T) {
	server, _, _, resource := newOpenCodeGoQuotaTestServer(t, map[string]string{"catalog_id": "opencode-go"}, "https://opencode.ai/zen/go/v1", "sk-http",
		roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			return openCodeGoQuotaJSONResponse(req, http.StatusOK,
				`{"usage":{"rolling":{"status":"ok","percent":52,"resetsAt":"2026-01-02T03:04:05Z"},"weekly":{"status":"ok","percent":70,"resetsAt":"2026-01-09T03:04:05Z"},"monthly":{"status":"ok","percent":60,"resetsAt":"2026-01-31T00:00:00Z"}}}`), nil
		}))
	provider, ok := server.providerByID("prv_opencode_go_test")
	if !ok {
		t.Fatal("provider missing")
	}
	if _, err := server.queryProviderMonitoringQuota(context.Background(), provider, resource); err != nil {
		t.Fatalf("refresh monitoring quota: %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/admin/providers/monitoring", nil)
	request.Header.Set("Authorization", "Bearer dev_admin_token")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("monitoring request failed: %d %s", response.Code, response.Body.String())
	}
	var payload struct {
		Data []ProviderMonitoringSnapshot `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data) != 1 {
		t.Fatalf("unexpected monitoring payload: %+v", payload.Data)
	}
	snapshot := payload.Data[0]
	if !snapshot.Quota.Supported || snapshot.Quota.RemainingPercent == nil || *snapshot.Quota.RemainingPercent != 30 ||
		snapshot.Quota.PlanType != "" || snapshot.Quota.SuccessfulAccounts != 1 || len(snapshot.Quota.Accounts) != 1 {
		t.Fatalf("unexpected monitoring quota: %+v", snapshot.Quota)
	}
	if snapshot.Quota.Accounts[0].Quota["used_percent"] != float64(70) ||
		snapshot.Quota.Accounts[0].Quota["limit_reached"] != false ||
		len(snapshot.Quota.Accounts[0].Quota["windows"].([]any)) != 3 {
		t.Fatalf("unexpected monitoring account quota: %+v", snapshot.Quota.Accounts[0].Quota)
	}
}

func TestOpenCodeGoProviderLevelQuotaWithoutResources(t *testing.T) {
	calls := 0
	transport := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != openCodeGoQuotaURL {
			return openCodeGoQuotaJSONResponse(req, http.StatusNotFound, `{"error":"probe"}`), nil
		}
		calls++
		if req.Header.Get("Authorization") != "Bearer sk-provider-level" {
			t.Fatalf("unexpected authorization header: %q", req.Header.Get("Authorization"))
		}
		return openCodeGoQuotaJSONResponse(req, http.StatusOK,
			`{"usage":{"rolling":{"status":"ok","percent":52,"resetsAt":"2026-01-02T03:04:05Z"},"weekly":{"status":"ok","percent":70,"resetsAt":"2026-01-09T03:04:05Z"},"monthly":{"status":"ok","percent":60,"resetsAt":"2026-01-31T00:00:00Z"}}}`), nil
	})
	store := NewMemoryStore()
	provider := store.AddProvider(Provider{
		ID:      "prv_opencode_go_provider",
		Name:    "OpenCode Go",
		Type:    ProviderOpenAICompatible,
		BaseURL: "https://opencode.ai/inference/go/v1",
		Options: map[string]string{"catalog_id": "opencode-go"},
		APIKey:  "sk-provider-level",
		Status:  StatusActive,
		Healthy: true,
	})
	server := New(store)
	server.upstreamClient = &http.Client{Transport: transport}
	server.integrations.client = &http.Client{Transport: transport}

	server.checkProviderMonitoring(context.Background(), provider)
	if calls != 1 {
		t.Fatalf("provider-level quota calls = %d, want 1", calls)
	}
	observation, ok := store.GetProviderResourceObservation(provider.ID)
	if !ok || observation.QuotaFetchedAt == nil || !strings.Contains(observation.QuotaSnapshot, `"remaining_percent":30`) {
		t.Fatalf("provider-level quota was not persisted: %+v", observation)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/admin/providers/monitoring", nil)
	request.Header.Set("Authorization", "Bearer dev_admin_token")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("monitoring request failed: %d %s", response.Code, response.Body.String())
	}
	var payload struct {
		Data []ProviderMonitoringSnapshot `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data) != 1 {
		t.Fatalf("unexpected monitoring payload: %+v", payload.Data)
	}
	snapshot := payload.Data[0]
	if !snapshot.Quota.Supported || snapshot.Quota.RemainingPercent == nil || *snapshot.Quota.RemainingPercent != 30 ||
		snapshot.Quota.SuccessfulAccounts != 1 || len(snapshot.Quota.Accounts) != 1 ||
		snapshot.Quota.Accounts[0].ResourceID != provider.ID || snapshot.Quota.Accounts[0].ResourceName != provider.Name {
		t.Fatalf("unexpected provider-level monitoring quota: %+v", snapshot.Quota)
	}

	result, handled, err := server.executeProviderCapabilityAction(context.Background(), AdminUser{ID: "admin", Name: "Admin", Role: "admin"}, ProviderOpenAICompatible, AdapterCapabilityQuota, "quota.read", map[string]any{
		"resource_id": provider.ID,
		"refresh":     true,
	}, providerPluginActionOptions{ApplySideEffects: true})
	if err != nil || !handled {
		t.Fatalf("provider-level quota action failed: handled=%v err=%v", handled, err)
	}
	if _, ok := result.Data.(map[string]any); !ok || calls != 2 {
		t.Fatalf("unexpected provider-level quota action result: calls=%d data=%T", calls, result.Data)
	}
}
