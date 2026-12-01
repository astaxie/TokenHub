package server

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTeamLeaderCannotMoveQuotaOutOfHiddenTenant(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{ID: "quota-team", Name: "Shared local team", Status: StatusActive})
	leader, err := store.CreateAdminUser(AdminUser{ID: "quota-leader", Username: "quota-leader", Email: "quota-leader@example.test", Role: "team_leader", TeamID: "quota-team", Status: StatusActive}, "password123")
	if err != nil {
		t.Fatal(err)
	}
	target, err := store.CreateAdminUser(AdminUser{ID: "quota-target", Username: "quota-target", Email: "quota-target@example.test", Role: "user", TeamID: "quota-team", Status: StatusActive}, "password123")
	if err != nil {
		t.Fatal(err)
	}
	tenant := GatewayTenant{ID: "quota-tenant-b", ExternalTenantID: "tenant-b", Status: StatusActive}
	if err := store.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	principal := GatewayPrincipal{ID: "quota-principal", TenantID: tenant.ID, ExternalPrincipalID: "quota-external", Status: StatusActive}
	if err := store.db.Create(&principal).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&GatewayManagedUser{ExternalPrincipalID: principal.ExternalPrincipalID, AdminUserID: target.ID, LinkedExisting: true}).Error; err != nil {
		t.Fatal(err)
	}
	store.CreateResource("quota-policies", AdminResource{ID: "hidden-quota", Name: "Hidden tenant quota", Status: StatusActive, Fields: map[string]any{
		"scope": "user", "scope_id": target.ID, "tenant_id": "tenant-b", "daily_tokens": 100,
	}})
	_, session, err := store.CreateAdminSession(leader.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	app := New(store).Handler()
	list := doJSON(t, app, http.MethodGet, "/api/admin/resources/quota-policies", nil, session.Token)
	if list.Code != http.StatusOK || strings.Contains(list.Body, "hidden-quota") {
		t.Fatalf("expected hidden quota: %d %s", list.Code, list.Body)
	}
	for _, fields := range []map[string]any{
		{"tenant_id": "tenant-b", "daily_tokens": 1},
		{"tenant_id": "", "daily_tokens": 1},
		{"scope": "team", "scope_id": leader.TeamID, "tenant_id": "", "daily_tokens": 1},
	} {
		response := doJSON(t, app, http.MethodPatch, "/api/admin/resources/quota-policies/hidden-quota", map[string]any{"fields": fields}, session.Token)
		if response.Code != http.StatusForbidden {
			t.Errorf("hidden quota mutation must be denied: fields=%v status=%d body=%s", fields, response.Code, response.Body)
		}
	}
	deleted := doJSON(t, app, http.MethodDelete, "/api/admin/resources/quota-policies/hidden-quota", nil, session.Token)
	if deleted.Code != http.StatusForbidden {
		t.Fatalf("hidden quota deletion must be denied: %d %s", deleted.Code, deleted.Body)
	}
}
