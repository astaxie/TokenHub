package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestQuotaApprovalRejectsStalePolicy(t *testing.T) {
	store, _ := newRateLimitedGateway(t, APIKey{Limits: QuotaLimits{DailyRequests: 5, MaxConcurrency: 3}})
	key := store.ListAPIKeys()[0]
	policy := store.CreateResource("quota-policies", AdminResource{Name: "Global quota", Fields: map[string]any{"scope": "global", "scope_id": "global", "daily_requests": 10, "max_concurrency": 20}})
	store.CreateResource("approval-flows", AdminResource{Name: "Quota approval", Fields: map[string]any{"trigger": "quota_increase"}})
	server := New(store)
	app := server.Handler()
	queue := func(daily, concurrency int, syncKeys bool) string {
		t.Helper()
		patch := AdminResource{Status: StatusActive, SyncExistingKeys: syncKeys, Fields: map[string]any{"scope": "global", "scope_id": "global", "daily_requests": daily, "max_concurrency": concurrency}}
		resp := doJSON(t, app, http.MethodPatch, "/api/admin/resources/quota-policies/"+policy.ID, patch, "")
		var body struct{ Approval ApprovalRequest }
		if resp.Code != 202 || json.Unmarshal([]byte(resp.Body), &body) != nil || body.Approval.ID == "" {
			t.Fatalf("queue failed: %d %s", resp.Code, resp.Body)
		}
		return "/api/admin/approvals/" + body.Approval.ID + "/approve"
	}
	dailyEdit := queue(25, 20, true)
	concurrencyEdit := queue(10, 40, false)
	if resp := doJSON(t, app, http.MethodPost, concurrencyEdit, nil, ""); resp.Code != 200 {
		t.Fatal(resp.Body)
	}
	if resp := doJSON(t, app, http.MethodPost, dailyEdit, nil, ""); resp.Code != 409 || !strings.Contains(resp.Body, "quota_policy_changed") {
		t.Fatalf("expected stale approval conflict, got %d %s", resp.Code, resp.Body)
	}
	current, err := server.findResource("quota-policies", policy.ID)
	if err != nil || int64Field(current.Fields, "max_concurrency") != 40 || int64Field(current.Fields, "daily_requests") != 10 || store.ListAPIKeys()[0].Limits != key.Limits {
		t.Fatalf("stale approval changed policy or key: %+v %v", current.Fields, err)
	}
	if resp := doJSON(t, app, http.MethodPost, queue(25, 40, true), nil, ""); resp.Code != 200 {
		t.Fatal(resp.Body)
	}
	if limits := store.ListAPIKeys()[0].Limits; limits.MaxConcurrency != 3 || limits.DailyRequests != 0 {
		t.Fatalf("unexpected refreshed limits: %+v", limits)
	}
}

func TestQuotaBatchDecisionFailureCanRetry(t *testing.T) {
	store, _ := newRateLimitedGateway(t, APIKey{Limits: QuotaLimits{DailyRequests: 1}})
	key := store.ListAPIKeys()[0]
	store.CreateResource("approval-flows", AdminResource{Name: "Quota approval", Fields: map[string]any{"trigger": "quota_increase"}})
	app := New(store).Handler()
	batch := keyQuotaBatch{Keys: map[string]KeyQuotaSnapshot{key.ID: {Limits: key.Limits}}}
	if resp := doJSON(t, app, http.MethodPatch, quotaBatchPath, batch, ""); resp.Code != 202 {
		t.Fatal(resp.Body)
	}
	id := store.ListApprovalRequests()[0].ID
	path := "/api/admin/approvals/" + id + "/approve"
	if err := store.db.Exec("CREATE TRIGGER fail_decision BEFORE UPDATE ON approval_requests BEGIN SELECT RAISE(ABORT, 'forced failure'); END").Error; err != nil {
		t.Fatal(err)
	}
	if resp := doJSON(t, app, http.MethodPost, path, nil, ""); resp.Code != 500 {
		t.Fatalf("expected failed decision: %d %s", resp.Code, resp.Body)
	}
	if store.ListAPIKeys()[0].Limits != key.Limits || store.ListApprovalRequests()[0].Status != "pending" {
		t.Fatal("failed decision committed a partial change")
	}
	if err := store.db.Exec("DROP TRIGGER fail_decision").Error; err != nil {
		t.Fatal(err)
	}
	if resp := doJSON(t, app, http.MethodPost, path, map[string]any{"reason": "Reviewed"}, ""); resp.Code != 200 {
		t.Fatal(resp.Body)
	}
	item := store.ListApprovalRequests()[0]
	if store.ListAPIKeys()[0].Limits.DailyRequests != 0 || item.Status != "approved" || item.Reason != "Reviewed" {
		t.Fatal("retry did not commit both changes")
	}
	if resp := doJSON(t, app, http.MethodPost, path, nil, ""); resp.Code != 409 {
		t.Fatal("expected duplicate decision conflict")
	}
}

func TestQuotaPolicyDimensionValidation(t *testing.T) {
	store, _ := newRateLimitedGateway(t, APIKey{Limits: QuotaLimits{DailyRequests: 1}})
	key := store.ListAPIKeys()[0]
	policy := store.CreateResource("quota-policies", AdminResource{Name: "Global quota", Fields: map[string]any{"scope": "global", "daily_requests": 10}})
	path := "/api/admin/resources/quota-policies/" + policy.ID
	app := New(store).Handler()
	patch := AdminResource{Status: StatusActive, SyncExistingKeys: true, Fields: map[string]any{"scope": "global"}}
	for _, test := range []struct {
		field string
		value any
	}{
		{"daily_requests", 0.5},
		{"monthly_requests", -1},
		{"daily_tokens", "1.2"},
		{"monthly_tokens", "9223372036854775808"},
		{"max_concurrency", true},
		{"daily_cost_usd", -0.2},
		{"monthly_cost_usd", "NaN"},
		{"daily_cost_usd", "1.2.3"},
		{"daily_requests", nil},
	} {
		patch.Fields[test.field] = test.value
		if resp := doJSON(t, app, http.MethodPatch, path, patch, ""); resp.Code != 400 {
			t.Errorf("accepted %s=%v: %d", test.field, test.value, resp.Code)
		}
		delete(patch.Fields, test.field)
	}
	if resp := doJSON(t, app, http.MethodPost, "/api/admin/resources/quota-policies", AdminResource{Name: "Invalid policy", Fields: map[string]any{"daily_tokens": -1}}, ""); resp.Code != 400 {
		t.Fatal(resp.Body)
	}
	if store.ListAPIKeys()[0].Limits != key.Limits || int64Field(store.ListResources("quota-policies")[0].Fields, "daily_requests") != 10 {
		t.Fatal("invalid limits modified stored values")
	}
	patch.Fields["daily_requests"] = 0
	patch.Fields["daily_cost_usd"] = 0.25
	if resp := doJSON(t, app, http.MethodPatch, path, patch, ""); resp.Code != 200 {
		t.Fatal(resp.Body)
	}
	if store.ListAPIKeys()[0].Limits.DailyRequests != 0 || float64Field(store.ListResources("quota-policies")[0].Fields, "daily_cost_usd") != 0.25 {
		t.Fatal("zero or decimal cost was lost")
	}
	store.CreateResource("approval-flows", AdminResource{Name: "Quota approval", Fields: map[string]any{"trigger": "quota_increase"}})
	patch.Fields["daily_requests"] = 0.5
	if resp := doJSON(t, app, http.MethodPatch, path, patch, ""); resp.Code != 400 {
		t.Fatal(resp.Body)
	}
	if resp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+key.ProjectID+"/quota-increase", patch, ""); resp.Code != 400 {
		t.Fatal(resp.Body)
	}
	if len(store.ListApprovalRequests()) != 0 {
		t.Fatal("invalid policy created approval")
	}
}
