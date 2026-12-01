package server

import (
	"testing"
)

func TestGatewayKeysRespectServingProjectOwnerAvailability(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	applyGatewayIntegrationEventForTest(t, app, gatewayIntegrationEvent("evt_other_member", "tenant_member.added", "tenant_member", "membership_other", "tenant_01", 1, map[string]interface{}{
		"externalId": "membership_other", "principalExternalId": "user_02", "name": "Other member", "email": "member-other@example.test",
	}))
	input := GatewayModelAccessKeyCreateInput{RequestID: "other_member_key", TenantExternalID: "tenant_01", ProjectExternalID: "project_01", PrincipalType: "user", PrincipalExternalID: "user_02", RequestedBy: "user_02", Name: "Other member key"}
	created, err := store.CreateGatewayModelAccessKey(input)
	if err != nil {
		t.Fatal(err)
	}
	applyGatewayIntegrationEventForTest(t, app, gatewayIntegrationEvent("evt_owner_removed", "tenant_member.removed", "tenant_member", "membership_01", "tenant_01", 2, map[string]interface{}{
		"externalId": "membership_01", "principalExternalId": "user_01", "status": "removed",
	}))
	readiness, err := store.CheckGatewayIntegrationDependencies(GatewayIntegrationDependencyInput{GatewayModelAccessKeyCreateInput: input})
	if err == nil || readiness.Ready {
		t.Errorf("disabled serving project must not be ready: readiness=%+v err=%v", readiness, err)
	}
	replayed, err := store.CreateGatewayModelAccessKey(input)
	if err != nil || replayed.Created || replayed.Key.Status != StatusDisabled {
		t.Errorf("creation replay must expose effective disabled status: result=%+v err=%v", replayed, err)
	}
	input.RequestID = "other_member_key_after_removal"
	if _, err := store.CreateGatewayModelAccessKey(input); err == nil {
		t.Error("disabled serving project must not issue a new active key")
	}
	active, err := store.ListGatewayModelAccessKeys(GatewayModelAccessKeyFilter{TenantExternalID: "tenant_01", Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	if active.Total != 0 {
		t.Errorf("disabled serving project keys must be absent from active list: %+v", active)
	}
	assertGatewayKeyListedDisabled(t, store, created.Key.ID)
	if _, _, err := store.ValidateAPIKey(created.Secret, ""); err == nil {
		t.Error("disabled serving project key must be rejected")
	}
	applyGatewayIntegrationEventForTest(t, app, gatewayIntegrationEvent("evt_owner_replaced", "project.updated", "project", "project_01", "tenant_01", 2, map[string]interface{}{
		"externalId": "project_01", "name": "Project", "status": "active", "ownerExternalId": "user_02",
	}))
	readiness, err = store.CheckGatewayIntegrationDependencies(GatewayIntegrationDependencyInput{GatewayModelAccessKeyCreateInput: input})
	if err != nil || !readiness.Ready {
		t.Fatalf("replacement owner must restore readiness: %+v err=%v", readiness, err)
	}
	if _, _, err := store.ValidateAPIKey(created.Secret, ""); err != nil {
		t.Fatalf("replacement owner must restore credential: %v", err)
	}
}

func assertGatewayKeyListedDisabled(t *testing.T, store *MemoryStore, keyID string) {
	t.Helper()
	for _, status := range []string{"", StatusDisabled} {
		page, err := store.ListGatewayModelAccessKeys(GatewayModelAccessKeyFilter{TenantExternalID: "tenant_01", Status: status})
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != keyID || page.Items[0].Status != StatusDisabled || page.Items[0].ConfiguredStatus != StatusActive {
			t.Errorf("list status=%q must expose the configured-active key as disabled: %+v", status, page)
		}
	}
}

func TestGatewayKeysRespectDisabledLinkedExistingOwner(t *testing.T) {
	store := NewMemoryStore()
	owner, err := store.CreateAdminUser(AdminUser{Username: "existing-owner", Email: "user-01@example.com", Role: "user", Status: StatusActive}, "LocalPassword123!")
	if err != nil {
		t.Fatal(err)
	}
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", SecretKey: "test_secret"}).Handler()
	seedGatewayModelAccessKeyScope(t, app)
	applyGatewayIntegrationEventForTest(t, app, gatewayIntegrationEvent("evt_existing_other", "tenant_member.added", "tenant_member", "membership_other", "tenant_01", 1, map[string]interface{}{
		"externalId": "membership_other", "principalExternalId": "user_02", "name": "Other member", "email": "member-other@example.test",
	}))
	input := GatewayModelAccessKeyCreateInput{RequestID: "linked_owner_key", TenantExternalID: "tenant_01", ProjectExternalID: "project_01", PrincipalType: "user", PrincipalExternalID: "user_02", RequestedBy: "user_02", Name: "Other member key"}
	created, err := store.CreateGatewayModelAccessKey(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateAdminUser(owner.ID, AdminUser{Status: StatusDisabled}, ""); err != nil {
		t.Fatal(err)
	}
	readiness, err := store.CheckGatewayIntegrationDependencies(GatewayIntegrationDependencyInput{GatewayModelAccessKeyCreateInput: input})
	if err == nil || readiness.Ready {
		t.Errorf("disabled linked owner must not be ready: %+v err=%v", readiness, err)
	}
	replayed, err := store.CreateGatewayModelAccessKey(input)
	if err != nil || replayed.Created || replayed.Key.Status != StatusDisabled {
		t.Errorf("replay must expose disabled owner: %+v err=%v", replayed, err)
	}
	assertGatewayKeyListedDisabled(t, store, created.Key.ID)
	active, err := store.ListGatewayModelAccessKeys(GatewayModelAccessKeyFilter{TenantExternalID: "tenant_01", Status: StatusActive})
	if err != nil || active.Total != 0 {
		t.Errorf("disabled linked owner must be absent from active keys: %+v err=%v", active, err)
	}
	if _, _, err := store.ValidateAPIKey(created.Secret, ""); err == nil {
		t.Error("disabled linked owner credential must be rejected")
	}
	if _, err := store.UpdateAdminUser(owner.ID, AdminUser{Status: StatusActive}, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ValidateAPIKey(created.Secret, ""); err != nil {
		t.Fatalf("reactivating linked owner must restore credential: %v", err)
	}
}
