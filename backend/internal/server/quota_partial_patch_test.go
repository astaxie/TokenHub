package server

import (
	"fmt"
	"net/http"
	"testing"
)

func TestQuotaPartialPatchPreservesScopeAndUneditedLimits(t *testing.T) {
	for _, approval := range []bool{false, true} {
		for _, syncKeys := range []bool{false, true} {
			t.Run(fmt.Sprintf("approval=%t/sync=%t", approval, syncKeys), func(t *testing.T) {
				store, _ := newRateLimitedGateway(t, APIKey{Limits: QuotaLimits{DailyRequests: 1, DailyCostUSD: 0.05, MaxConcurrency: 3}})
				key := store.ListAPIKeys()[0]
				other := store.CreateProject(Project{Name: "Other project"})
				policy := store.CreateResource("quota-policies", AdminResource{
					Name: "Project cap",
					Fields: map[string]any{
						"scope": "project", "scope_id": key.ProjectID,
						"daily_requests": 10, "daily_cost_usd": "0.12", "max_concurrency": 40,
					},
				})
				if approval {
					store.CreateResource("approval-flows", AdminResource{Name: "Review", Fields: map[string]any{"trigger": "quota_increase"}})
				}
				app := New(store).Handler()
				patch := AdminResource{SyncExistingKeys: syncKeys, Fields: map[string]any{"daily_requests": 25}}
				resp := doJSON(t, app, http.MethodPatch, "/api/admin/resources/quota-policies/"+policy.ID, patch, "")
				if approval {
					if resp.Code != 202 {
						t.Fatal(resp.Body)
					}
					request := store.ListApprovalRequests()[0]
					if approvalProjectID(request) != key.ProjectID {
						t.Fatal("approval lost project scope")
					}
					resp = doJSON(t, app, http.MethodPost, "/api/admin/approvals/"+request.ID+"/approve", nil, "")
				}
				if resp.Code != 200 {
					t.Fatal(resp.Body)
				}
				unrelated, _, _, err := quotaPolicyLimits(store.db, other, APIKey{})
				if err != nil || unrelated != (QuotaLimits{}) {
					t.Fatalf("policy applied to another project: %+v %v", unrelated, err)
				}
				effective, _, _, err := quotaPolicyLimits(store.db, Project{ID: key.ProjectID}, key)
				if err != nil || effective.DailyRequests != 25 || effective.MaxConcurrency != 40 || effective.DailyCostUSD != 0.12 {
					t.Fatalf("wrong policy limits: %+v %v", effective, err)
				}
				want := key.Limits
				if syncKeys {
					want.DailyRequests = 0
				}
				if got := store.ListAPIKeys()[0].Limits; got != want {
					t.Fatalf("key limits = %+v, want %+v", got, want)
				}
			})
		}
	}
}

func TestQuotaLegacyPartialApprovalCannotLoseProjectScope(t *testing.T) {
	store, _ := newRateLimitedGateway(t, APIKey{})
	key := store.ListAPIKeys()[0]
	policy := store.CreateResource("quota-policies", AdminResource{Name: "Project cap", Fields: map[string]any{"scope": "project", "scope_id": key.ProjectID, "daily_requests": 10}})
	pending := store.CreateApprovalRequest(ApprovalRequest{
		ResourceType: "quota-policies", ResourceID: policy.ID, Trigger: "quota_increase",
		Payload: snapshotJSON(map[string]any{
			"fields": map[string]any{"daily_requests": 25}, "policy_updated_at": policy.UpdatedAt,
		}),
	})
	resp := doJSON(t, New(store).Handler(), http.MethodPost, "/api/admin/approvals/"+pending.ID+"/approve", nil, "")
	if resp.Code != 409 || store.ListApprovalRequests()[0].Status != "pending" || projectScopedResourceProjectID(store.ListResources("quota-policies")[0]) != key.ProjectID {
		t.Fatalf("legacy approval applied: %d %s", resp.Code, resp.Body)
	}
}
