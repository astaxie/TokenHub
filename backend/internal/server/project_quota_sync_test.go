package server

import (
	"fmt"
	"net/http"
	"testing"
)

func TestProjectQuotaSyncExistingKeys(t *testing.T) {
	store, secret := newRateLimitedGateway(t, APIKey{Limits: QuotaLimits{DailyRequests: 1, MaxConcurrency: 3}, RateLimitRPM: int64Pointer(80)})
	first := store.ListAPIKeys()[0]
	other := store.CreateProject(Project{Name: "Other"})
	for i := 0; i < 1002; i++ {
		projectID := first.ProjectID
		if i == 1001 {
			projectID = other.ID
		}
		_, _, err := store.CreateAPIKey(projectID, APIKey{Name: fmt.Sprintf("Existing %d", i), Limits: first.Limits, RateLimitRPM: first.RateLimitRPM}, fmt.Sprintf("thk_sync_test_%d", i))
		if err != nil {
			t.Fatal(err)
		}
	}
	app := New(store).Handler()
	fields := map[string]any{"scope": "project", "scope_id": first.ProjectID, "daily_requests": 1, "max_concurrency": 5, "rate_limit_rpm": 80}
	policy := store.CreateResource("quota-policies", AdminResource{Name: "Existing quota", Fields: fields})
	path := "/api/admin/resources/quota-policies/" + policy.ID
	check := func(want int) {
		t.Helper()
		resp := doJSON(t, app, http.MethodPost, "/v1/chat/completions", map[string]any{"model": "gpt-4.1-mini", "messages": []map[string]any{{"role": "user", "content": "quota"}}}, secret)
		if resp.Code != want {
			t.Fatalf("want %d got %d: %s", want, resp.Code, resp.Body)
		}
	}
	check(200)
	check(429)
	fields["daily_requests"] = 2
	patch := AdminResource{Status: StatusActive, Fields: fields, SyncExistingKeys: true}
	if resp := doJSON(t, app, http.MethodPatch, path, patch, ""); resp.Code != 200 {
		t.Fatalf("save failed: %d %s", resp.Code, resp.Body)
	}
	check(200)
	check(429)
	for _, key := range store.ListAPIKeys() {
		want := int64(0)
		if key.ProjectID == other.ID {
			want = 1
		}
		if key.Limits.DailyRequests != want || key.Limits.MaxConcurrency != 3 || key.RateLimitRPM == nil || *key.RateLimitRPM != 80 {
			t.Fatalf("incorrect limits for %s", key.Name)
		}
	}
	fields["rate_limit_rpm"] = 100
	patch.SyncExistingKeys = false
	if resp := doJSON(t, app, http.MethodPatch, path, patch, ""); resp.Code != 200 {
		t.Fatal(resp.Body)
	}
	key, _ := store.GetAPIKey(first.ID)
	if key.RateLimitRPM == nil {
		t.Fatal("opt-out cleared an override")
	}
	fields["rate_limit_rpm"] = 0
	patch.SyncExistingKeys = true
	if resp := doJSON(t, app, http.MethodPatch, path, patch, ""); resp.Code != 200 {
		t.Fatal(resp.Body)
	}
	key, _ = store.GetAPIKey(first.ID)
	if key.RateLimitRPM != nil {
		t.Fatal("explicit removal left the minute limit in place")
	}
}

func TestProjectQuotaSyncApprovalAndRollback(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(fmt.Sprintf("explicit_request_%t", explicit), func(t *testing.T) {
			store, _ := newRateLimitedGateway(t, APIKey{Limits: QuotaLimits{DailyRequests: 1}})
			key := store.ListAPIKeys()[0]
			app := New(store).Handler()
			path := "/api/admin/resources/quota-policies"
			if explicit {
				path = "/api/admin/projects/" + key.ProjectID + "/quota-increase"
			} else {
				store.CreateResource("approval-flows", AdminResource{Name: "Approve quota", Fields: map[string]any{"trigger": "quota_increase"}})
			}
			payload := AdminResource{Name: "Project quota", Status: StatusActive, SyncExistingKeys: true, Fields: map[string]any{"scope": "project", "scope_id": key.ProjectID, "daily_requests": 20}}
			if resp := doJSON(t, app, http.MethodPost, path, payload, ""); resp.Code != 202 {
				t.Fatal(resp.Body)
			}
			approvals := store.ListApprovalRequests()
			if len(approvals) != 1 || store.ListAPIKeys()[0].Limits.DailyRequests != 1 {
				t.Fatal("expected a single pending approval")
			}
			approve := "/api/admin/approvals/" + approvals[0].ID + "/approve"
			if err := store.db.Exec("CREATE TRIGGER fail_sync BEFORE UPDATE ON api_keys BEGIN SELECT RAISE(ABORT, 'forced failure'); END").Error; err != nil {
				t.Fatal(err)
			}
			if resp := doJSON(t, app, http.MethodPost, approve, map[string]any{}, ""); resp.Code == 200 {
				t.Fatal("expected rollback")
			}
			project, _ := store.GetProject(key.ProjectID)
			if project.DefaultQuotaRef != "" || len(store.ListResources("quota-policies")) != 0 || store.ListAPIKeys()[0].Limits.DailyRequests != 1 {
				t.Fatal("partial update after rollback")
			}
			if err := store.db.Exec("DROP TRIGGER fail_sync").Error; err != nil {
				t.Fatal(err)
			}
			if resp := doJSON(t, app, http.MethodPost, approve, map[string]any{}, ""); resp.Code != 200 {
				t.Fatal(resp.Body)
			}
			project, _ = store.GetProject(key.ProjectID)
			if project.DefaultQuotaRef == "" || store.ListAPIKeys()[0].Limits.DailyRequests != 0 {
				t.Fatal("expected project and key to update together")
			}
		})
	}
}

func TestProjectQuotaSyncRejectsInvalidTargets(t *testing.T) {
	store, _ := newRateLimitedGateway(t, APIKey{Limits: QuotaLimits{DailyRequests: 1}})
	key := store.ListAPIKeys()[0]
	app := New(store).Handler()
	admin := createAdminOperationMethodRoutingSession(t, store, "sync-admin", "admin")
	leader := createAdminOperationMethodRoutingSession(t, store, "sync-leader", "team_leader")
	path := "/api/admin/resources/quota-policies"
	payload := AdminResource{Name: "Sync test", Status: StatusActive, SyncExistingKeys: true, Fields: map[string]any{"scope": "project", "scope_id": key.ProjectID, "daily_requests": 20}}
	if resp := doJSON(t, app, http.MethodPost, path, payload, leader); resp.Code != 403 {
		t.Fatalf("expected forbidden, got %d", resp.Code)
	}
	payload.Fields["scope"] = "global"
	if resp := doJSON(t, app, http.MethodPost, path, payload, admin); resp.Code != 400 {
		t.Fatalf("expected invalid scope, got %d", resp.Code)
	}
	if len(store.ListResources("quota-policies")) != 0 || store.ListAPIKeys()[0].Limits != key.Limits {
		t.Fatal("rejected request changed quotas")
	}
}
