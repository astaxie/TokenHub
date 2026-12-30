package server

import (
	"fmt"
	"net/http"
	"testing"
)

const quotaBatchPath = "/api/admin/api-keys/batch/inherit-quota"

func TestKeyQuotaBatchAtomicAcrossChunks(t *testing.T) {
	store := NewMemoryStore()
	project := store.CreateProject(Project{Name: "Batch test", Status: StatusActive})
	batch := keyQuotaBatch{Keys: make(map[string]KeyQuotaSnapshot)}
	limits := QuotaLimits{DailyRequests: 1000, MonthlyRequests: 30000, DailyTokens: 1000000, MonthlyTokens: 20000000, DailyCostUSD: 100, MonthlyCostUSD: 2000, MaxConcurrency: 20}
	for i := 0; i < 1002; i++ {
		id := fmt.Sprintf("key_%04d", i)
		key, _, err := store.CreateAPIKey(project.ID, APIKey{ID: id, Name: id, Limits: limits, RateLimitRPM: int64Pointer(5), TokenLimitTPM: int64Pointer(90)}, "thk_test_batch_"+id)
		if err != nil {
			t.Fatal(err)
		}
		if i < 1001 {
			batch.Keys[id] = KeyQuotaSnapshot{Limits: key.Limits, RateLimitRPM: key.RateLimitRPM, TokenLimitTPM: key.TokenLimitTPM}
		}
	}
	app := New(store).Handler()
	last := batch.Keys["key_1000"]
	batch.Keys["key_1000"] = KeyQuotaSnapshot{Limits: limits}
	resp := doJSON(t, app, http.MethodPatch, quotaBatchPath, batch, "")
	if resp.Code != 409 {
		t.Fatalf("expected stale snapshot conflict, got %d: %s", resp.Code, resp.Body)
	}
	if key, _ := store.GetAPIKey("key_0000"); key.Limits != limits {
		t.Fatal("earlier chunks were not rolled back")
	}
	batch.Keys["key_1000"] = last
	resp = doJSON(t, app, http.MethodPatch, quotaBatchPath, batch, "")
	if resp.Code != 200 {
		t.Fatalf("bulk reset failed: %d %s", resp.Code, resp.Body)
	}
	for _, key := range store.ListAPIKeys() {
		if key.ID == "key_1001" {
			if key.Limits != limits {
				t.Fatal("unselected key changed")
			}
			continue
		}
		if key.Limits != (QuotaLimits{}) || key.RateLimitRPM != nil || key.TokenLimitTPM != nil || key.Status != StatusActive || key.Name != key.ID {
			t.Fatalf("unexpected state for %s", key.ID)
		}
	}
	if _, _, err := store.ValidateAPIKey("thk_test_batch_key_0000", "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
}

func TestKeyQuotaBatchApprovalAndAccess(t *testing.T) {
	store, _ := newRateLimitedGateway(t, APIKey{Limits: QuotaLimits{DailyRequests: 1}})
	key := store.ListAPIKeys()[0]
	batch := keyQuotaBatch{Keys: map[string]KeyQuotaSnapshot{key.ID: {Limits: key.Limits}}}
	store.CreateResource("approval-flows", AdminResource{Name: "Quota approval", Status: StatusActive, Fields: map[string]any{"trigger": "quota_increase", "approver_role": "admin"}})
	app := New(store).Handler()
	admin := createAdminOperationMethodRoutingSession(t, store, "batch-admin", "admin")
	token := createAdminOperationMethodRoutingSession(t, store, "batch-user", "user")
	if resp := doJSON(t, app, http.MethodPatch, quotaBatchPath, batch, token); resp.Code != 403 {
		t.Fatalf("expected forbidden, got %d", resp.Code)
	}
	if resp := doJSON(t, app, http.MethodPatch, quotaBatchPath, batch, admin); resp.Code != 202 {
		t.Fatalf("expected approval, got %d: %s", resp.Code, resp.Body)
	}
	approvals := store.ListApprovalRequests()
	if len(approvals) != 1 || store.ListAPIKeys()[0].Limits != key.Limits {
		t.Fatal("expected one pending approval and unchanged limits")
	}
	resp := doJSON(t, app, http.MethodPost, "/api/admin/approvals/"+approvals[0].ID+"/approve", map[string]any{}, admin)
	if resp.Code != 200 || store.ListAPIKeys()[0].Limits != (QuotaLimits{}) {
		t.Fatalf("approval failed: %d %s", resp.Code, resp.Body)
	}
}
