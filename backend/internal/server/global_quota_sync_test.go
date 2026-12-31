package server

import (
	"net/http"
	"testing"
)

func TestGlobalQuotaSyncAcrossProjects(t *testing.T) {
	store, secret := newRateLimitedGateway(t, APIKey{Limits: QuotaLimits{DailyRequests: 1, MaxConcurrency: 3}, RateLimitRPM: int64Pointer(50)})
	first := store.ListAPIKeys()[0]
	other := store.CreateProject(Project{Name: "Second project"})
	for _, status := range []string{StatusActive, StatusDisabled, StatusRevoked} {
		if _, _, err := store.CreateAPIKey(other.ID, APIKey{Name: status, Status: status, Limits: first.Limits, RateLimitRPM: first.RateLimitRPM}, "thk_global_"+status); err != nil {
			t.Fatal(err)
		}
	}
	store.CreateResource("quota-policies", AdminResource{Name: "Project limit", Fields: map[string]any{"scope": "project", "scope_id": first.ProjectID, "daily_requests": 2}})
	fields := map[string]any{"daily_requests": 1, "rate_limit_rpm": 50}
	policy := store.CreateResource("quota-policies", AdminResource{Name: "Global limit", Fields: fields})
	app := New(store).Handler()
	check := func(want int) {
		t.Helper()
		resp := doJSON(t, app, http.MethodPost, "/v1/chat/completions", map[string]any{"model": "gpt-4.1-mini", "messages": []map[string]any{{"role": "user", "content": "global quota"}}}, secret)
		if resp.Code != want {
			t.Fatalf("want %d got %d: %s", want, resp.Code, resp.Body)
		}
	}
	check(200)
	check(429)
	fields["scope"] = "global"
	fields["scope_id"] = "global"
	fields["daily_requests"] = 3
	path := "/api/admin/resources/quota-policies/" + policy.ID
	patch := AdminResource{Status: StatusActive, Fields: fields, SyncExistingKeys: true}
	if resp := doJSON(t, app, http.MethodPatch, path, patch, ""); resp.Code != 200 {
		t.Fatal(resp.Body)
	}
	check(200)
	check(429)
	for _, key := range store.ListAPIKeys() {
		want := int64(0)
		if key.Status == StatusRevoked {
			want = 1
		}
		if key.Limits.DailyRequests != want || key.Limits.MaxConcurrency != 3 || key.RateLimitRPM == nil || *key.RateLimitRPM != 50 {
			t.Fatalf("wrong limits on %s", key.ID)
		}
	}
	for _, project := range store.ListProjects() {
		if project.DefaultQuotaRef != "" {
			t.Fatal("global change linked a project")
		}
	}
	patch.SyncExistingKeys = false
	fields["rate_limit_rpm"] = 90
	if resp := doJSON(t, app, http.MethodPatch, path, patch, ""); resp.Code != 200 {
		t.Fatal(resp.Body)
	}
	if key, _ := store.GetAPIKey(first.ID); key.RateLimitRPM == nil {
		t.Fatal("opt-out lost Key RPM")
	}
}

func TestGlobalQuotaSyncAuthorizationAndApproval(t *testing.T) {
	store, _ := newRateLimitedGateway(t, APIKey{RateLimitRPM: int64Pointer(10)})
	key := store.ListAPIKeys()[0]
	admin := createAdminOperationMethodRoutingSession(t, store, "global-admin", "admin")
	leader := createAdminOperationMethodRoutingSession(t, store, "global-leader", "team_leader")
	app := New(store).Handler()
	path := "/api/admin/resources/quota-policies"
	payload := AdminResource{Name: "Global RPM", Status: StatusActive, SyncExistingKeys: true, Fields: map[string]any{"scope": "global", "scope_id": "global", "rate_limit_rpm": 25}}
	if resp := doJSON(t, app, http.MethodPost, path, payload, leader); resp.Code != 403 {
		t.Fatal(resp.Body)
	}
	projectQuota := store.CreateResource("quota-policies", AdminResource{Name: "Project limit", Fields: map[string]any{"scope": "project", "scope_id": key.ProjectID}})
	if resp := doJSON(t, app, http.MethodPatch, path+"/"+projectQuota.ID, payload, admin); resp.Code != 409 {
		t.Fatal(resp.Body)
	}
	store.CreateResource("approval-flows", AdminResource{Name: "Quota changes", Fields: map[string]any{"trigger": "quota_increase"}})
	if resp := doJSON(t, app, http.MethodPost, path, payload, admin); resp.Code != 202 {
		t.Fatal(resp.Body)
	}
	approvals := store.ListApprovalRequests()
	if len(approvals) != 1 || store.ListAPIKeys()[0].RateLimitRPM == nil {
		t.Fatal("expected one pending global approval")
	}
	approve := "/api/admin/approvals/" + approvals[0].ID + "/approve"
	if resp := doJSON(t, app, http.MethodPost, "/api/admin/approvals/"+approvals[0].ID+"/reject", map[string]any{}, leader); resp.Code != 403 {
		t.Fatal(resp.Body)
	}
	if resp := doJSON(t, app, http.MethodPost, approve, map[string]any{}, leader); resp.Code != 403 {
		t.Fatal(resp.Body)
	}
	if resp := doJSON(t, app, http.MethodPost, approve, map[string]any{}, admin); resp.Code != 200 {
		t.Fatal(resp.Body)
	}
	if store.ListAPIKeys()[0].RateLimitRPM != nil {
		t.Fatal("approved global quota did not clear key RPM")
	}
}
