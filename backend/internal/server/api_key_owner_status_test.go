package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

const ownerStatusTestModel = "owner-status-model"

func createOwnerStatusUser(t *testing.T, store *GormStore, username string, role string) AdminUser {
	t.Helper()
	user, err := store.CreateAdminUser(AdminUser{
		Username: username,
		Name:     username,
		Email:    username + "@example.test",
		Role:     role,
		Status:   StatusActive,
	}, "OwnerStatusPass123!")
	if err != nil {
		t.Fatal(err)
	}
	return user
}

func newOwnedKeyStore(t *testing.T) (*GormStore, Project, APIKey, string, AdminUser) {
	t.Helper()
	store := NewMemoryStore()
	owner := createOwnerStatusUser(t, store, "owner-status-user", "user")
	project := store.CreateProject(Project{Name: "Owner Status", Status: StatusActive})
	key, secret, err := store.CreateAPIKey(project.ID, APIKey{Name: "owned-key", OwnerUserID: owner.ID, Status: StatusActive}, "thk_owner_status")
	if err != nil {
		t.Fatal(err)
	}
	store.AddModel(Model{Name: ownerStatusTestModel, Modality: "chat", Status: StatusActive})
	return store, project, key, secret, owner
}

func TestAPIKeyFollowsOwnerThroughUserChanges(t *testing.T) {
	store, ownerlessSecret, _ := newResourceRoutedStore(t, ProviderMock)
	createOwnerStatusUser(t, store, "owner-status-admin", "admin")
	owner := createOwnerStatusUser(t, store, "owner-status-user", "user")
	nextOwner := createOwnerStatusUser(t, store, "owner-status-next", "user")
	key, secret, err := store.CreateAPIKey(store.ListProjects()[0].ID, APIKey{
		Name:        "owned-key",
		Allowed:     []string{"gpt-4.1-mini"},
		OwnerUserID: owner.ID,
		Status:      StatusActive,
	}, "thk_owner_status")
	if err != nil {
		t.Fatal(err)
	}
	app := New(store).Handler()
	expect := func(step string, secret string, want int) {
		t.Helper()
		for _, resp := range []responseBody{
			doJSON(t, app, http.MethodPost, "/v1/chat/completions", map[string]any{
				"model":    "gpt-4.1-mini",
				"messages": []map[string]any{{"role": "user", "content": "hi"}},
			}, secret),
			doJSON(t, app, http.MethodGet, "/v1/models", nil, secret),
		} {
			if resp.Code != want || want == http.StatusForbidden && !strings.Contains(resp.Body, `"api_key_disabled"`) {
				t.Fatalf("%s: got %d %s, want %d", step, resp.Code, resp.Body, want)
			}
		}
	}
	admin := func(method string, path string, payload any) {
		t.Helper()
		if resp := doJSON(t, app, method, path, payload, ""); resp.Code >= http.StatusMultipleChoices {
			t.Fatalf("%s %s: %d %s", method, path, resp.Code, resp.Body)
		}
	}

	expect("active owner", secret, http.StatusOK)
	admin(http.MethodPatch, "/api/admin/users/"+owner.ID, map[string]any{"status": StatusDisabled})
	expect("disabled owner", secret, http.StatusForbidden)
	expect("ownerless key while the owner is disabled", ownerlessSecret, http.StatusOK)
	admin(http.MethodPatch, "/api/admin/users/"+owner.ID, map[string]any{"status": StatusActive})
	expect("enabled owner", secret, http.StatusOK)
	admin(http.MethodDelete, "/api/admin/users/"+owner.ID, nil)
	expect("deleted owner", secret, http.StatusForbidden)
	expect("ownerless key after the owner is deleted", ownerlessSecret, http.StatusOK)
	if stored, ok := store.GetAPIKey(key.ID); !ok || stored.Status != StatusActive || stored.OwnerUserID != owner.ID {
		t.Fatalf("deleting the owner changed the key record: %+v", stored)
	}
	admin(http.MethodPatch, "/api/admin/api-keys/"+key.ID, map[string]any{"owner_user_id": nextOwner.ID})
	expect("reassigned to an active owner", secret, http.StatusOK)
}

func TestAPIKeyAuthenticationAndAdmissionFollowOwnerStatus(t *testing.T) {
	setStatus := func(status any) func(*GormStore, string) error {
		return func(store *GormStore, ownerID string) error {
			return store.db.Model(&AdminUser{}).Where("id = ?", ownerID).Update("status", status).Error
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*GormStore, string) error
		want   error
	}{
		{name: "active", change: func(*GormStore, string) error { return nil }},
		{name: "empty legacy status", change: setStatus("")},
		{name: "null legacy status", change: setStatus(nil)},
		{name: "disabled", change: setStatus(StatusDisabled), want: ErrAPIKeyDisabled},
		{name: "other status", change: setStatus("suspended"), want: ErrAPIKeyDisabled},
		{name: "deleted", change: func(store *GormStore, ownerID string) error { return store.DeleteAdminUser(ownerID) }, want: ErrAPIKeyDisabled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, project, key, secret, owner := newOwnedKeyStore(t)
			if _, _, err := store.ValidateAPIKey(secret, "127.0.0.1"); err != nil {
				t.Fatalf("key should authenticate before the owner changes: %v", err)
			}
			if err := tc.change(store, owner.ID); err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.ValidateAPIKey(secret, "127.0.0.1"); !errors.Is(err, tc.want) {
				t.Fatalf("authentication error = %v, want %v", err, tc.want)
			}
			call, err := store.StartCall(context.Background(), project, key, ownerStatusTestModel, 0)
			if !errors.Is(err, tc.want) {
				t.Fatalf("admission error = %v, want %v", err, tc.want)
			}
			if err == nil {
				store.FinishCall(call, RouteSelection{}, Usage{}, http.StatusOK, "", "127.0.0.1", "owner-status-test")
				return
			}
			var metering, leases int64
			if err := store.db.Model(&meteringEntry{}).Count(&metering).Error; err != nil {
				t.Fatal(err)
			}
			if err := store.db.Model(&InFlightLease{}).Count(&leases).Error; err != nil {
				t.Fatal(err)
			}
			if metering != 0 || leases != 0 {
				t.Fatalf("rejected admission left metering=%d leases=%d", metering, leases)
			}
		})
	}
}

func TestRotatedAPIKeyGracePeriodFollowsOwner(t *testing.T) {
	store, _, key, secret, owner := newOwnedKeyStore(t)
	graceUntil := time.Now().UTC().Add(time.Hour)
	_, rotatedSecret, err := store.RotateAPIKey(key.ID, &graceUntil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ValidateAPIKey(secret, "127.0.0.1"); err != nil {
		t.Fatalf("old key should work during its grace period: %v", err)
	}
	if _, err := store.UpdateAdminUser(owner.ID, AdminUser{Status: StatusDisabled}, ""); err != nil {
		t.Fatal(err)
	}
	for name, secret := range map[string]string{"old": secret, "rotated": rotatedSecret} {
		if _, _, err := store.ValidateAPIKey(secret, "127.0.0.1"); !errors.Is(err, ErrAPIKeyDisabled) {
			t.Fatalf("%s key error = %v, want api_key_disabled", name, err)
		}
	}
}

func TestDeletedOwnerKeyStaysRejectedAfterKeyChanges(t *testing.T) {
	store, _, key, secret, owner := newOwnedKeyStore(t)
	if _, err := store.UpdateAPIKey(key.ID, APIKey{Status: StatusDisabled}); err != nil {
		t.Fatal(err)
	}
	approval := ApprovalRequest{
		ID:           "approval_owner_status",
		Trigger:      "model_access",
		ResourceType: "api_key",
		ResourceID:   key.ID,
		RequesterID:  owner.ID,
		Status:       "pending",
		Payload:      snapshotJSON(map[string]any{"api_key_id": key.ID, "project_id": key.ProjectID, "status": StatusActive}),
	}
	if err := store.DeleteAdminUser(owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := New(store).applyApprovalRequest(approval, AdminUser{ID: "approval-admin", Role: "admin", Status: StatusActive}); err != nil {
		t.Fatal(err)
	}
	if stored, _ := store.GetAPIKey(key.ID); stored.Status != StatusActive {
		t.Fatalf("approval should have enabled the key, got status %q", stored.Status)
	}
	if _, _, err := store.ValidateAPIKey(secret, "127.0.0.1"); !errors.Is(err, ErrAPIKeyDisabled) {
		t.Fatalf("enabled key of a deleted owner error = %v, want api_key_disabled", err)
	}
	_, rotatedSecret, err := store.RotateAPIKey(key.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ValidateAPIKey(rotatedSecret, "127.0.0.1"); !errors.Is(err, ErrAPIKeyDisabled) {
		t.Fatalf("rotated key of a deleted owner error = %v, want api_key_disabled", err)
	}
}

func TestAPIKeyOwnerLookupFailureRejectsKey(t *testing.T) {
	store, project, key, secret, _ := newOwnedKeyStore(t)
	if err := store.db.Migrator().DropTable(&AdminUser{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ValidateAPIKey(secret, "127.0.0.1"); err == nil {
		t.Fatal("authentication succeeded although the owner could not be read")
	}
	if _, err := store.StartCall(context.Background(), project, key, ownerStatusTestModel, 0); err == nil {
		t.Fatal("admission succeeded although the owner could not be read")
	}
}
