package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAPIKeyCreateApprovalRejectsDisabledProject(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{
		ID:     "team_approval_status",
		Name:   "Approval Status Team",
		Status: StatusActive,
	})
	admin, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_approval_status_admin",
		Username: "approval-status-admin",
		Name:     "Approval Status Admin",
		Email:    "approval-status-admin@tokenhub.local",
		Role:     "admin",
		TeamID:   "team_approval_status",
		Status:   StatusActive,
	}, "admin123456")
	if err != nil {
		t.Fatal(err)
	}
	leader, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_approval_status_leader",
		Username: "approval-status-leader",
		Name:     "Approval Status Leader",
		Email:    "approval-status-leader@tokenhub.local",
		Role:     "team_leader",
		TeamID:   "team_approval_status",
		Status:   StatusActive,
	}, "leader123456")
	if err != nil {
		t.Fatal(err)
	}
	member, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_approval_status_member",
		Username: "approval-status-member",
		Name:     "Approval Status Member",
		Email:    "approval-status-member@tokenhub.local",
		Role:     "user",
		TeamID:   "team_approval_status",
		Status:   StatusActive,
	}, "member123456")
	if err != nil {
		t.Fatal(err)
	}

	project := store.CreateProject(Project{
		ID:     "prj_approval_status",
		Name:   "Approval Status Project",
		TeamID: "team_approval_status",
		Status: StatusActive,
	})
	if _, err := store.UpdateProjectTeam(project.ID, "team_approval_status", "maintainer"); err != nil {
		t.Fatal(err)
	}
	existingKey, _, err := store.CreateAPIKey(project.ID, APIKey{
		Name:        "Preexisting Active Key",
		OwnerUserID: member.ID,
		Status:      StatusActive,
		Metadata:    map[string]string{"created_by": member.ID},
	}, "thk_approval_status_existing")
	if err != nil {
		t.Fatal(err)
	}

	store.CreateResource("approval-flows", AdminResource{
		Name:   "API Key Creation Approval",
		Status: StatusActive,
		Fields: map[string]any{
			"trigger":       "api_key_create",
			"approver_role": "team_leader",
		},
	})

	server := NewWithConfig(store, Config{AdminToken: "approval-status-token", SecretKey: "approval-status-secret"})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	app := server.Handler()

	sessionToken := func(userID string) string {
		t.Helper()
		_, session, err := store.CreateAdminSession(userID, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return session.Token
	}
	adminToken := sessionToken(admin.ID)
	leaderToken := sessionToken(leader.ID)
	memberToken := sessionToken(member.ID)

	// 1. Submit api_key_create for an active project -> 202 queued.
	queuedResp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+project.ID+"/keys", map[string]any{
		"name": "Queued Key Before Disable",
	}, adminToken)
	if queuedResp.Code != http.StatusAccepted {
		t.Fatalf("queued api_key_create: got %d, want 202: %s", queuedResp.Code, queuedResp.Body)
	}
	var queuedPayload struct {
		ApprovalRequired bool            `json:"approval_required"`
		Approval         ApprovalRequest `json:"approval"`
	}
	if err := json.Unmarshal([]byte(queuedResp.Body), &queuedPayload); err != nil {
		t.Fatal(err)
	}
	if !queuedPayload.ApprovalRequired || queuedPayload.Approval.ID == "" || queuedPayload.Approval.Status != "pending" {
		t.Fatalf("unexpected queued approval payload: %s", queuedResp.Body)
	}

	// 2. Disable the project -> PATCH reports can_issue_api_keys=false.
	patchResp := doJSON(t, app, http.MethodPatch, "/api/admin/projects/"+project.ID, map[string]any{
		"name":    project.Name,
		"team_id": project.TeamID,
		"status":  StatusDisabled,
	}, adminToken)
	if patchResp.Code != http.StatusOK {
		t.Fatalf("disable project PATCH: got %d, want 200: %s", patchResp.Code, patchResp.Body)
	}
	var patchedProject struct {
		ID              string `json:"id"`
		Status          string `json:"status"`
		CanIssueAPIKeys *bool  `json:"can_issue_api_keys"`
	}
	if err := json.Unmarshal([]byte(patchResp.Body), &patchedProject); err != nil {
		t.Fatal(err)
	}
	if patchedProject.Status != StatusDisabled || patchedProject.CanIssueAPIKeys == nil || *patchedProject.CanIssueAPIKeys {
		t.Fatalf("disabled project PATCH should report status=disabled and can_issue_api_keys=false: %s", patchResp.Body)
	}

	// Fresh creation requests on the disabled project return 403.
	for name, token := range map[string]string{"admin": adminToken, "team_leader": leaderToken} {
		freshResp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+project.ID+"/keys", map[string]any{
			"name": "Fresh Key After Disable " + name,
		}, token)
		if freshResp.Code != http.StatusForbidden {
			t.Fatalf("fresh POST keys (%s) on disabled project: got %d, want 403: %s", name, freshResp.Code, freshResp.Body)
		}
	}

	// 3. Approving the queued request must fail with 403, persist 0 new keys, and leave approval pending.
	for _, approver := range []struct {
		name  string
		token string
	}{
		{name: "team_leader", token: leaderToken},
		{name: "admin", token: adminToken},
	} {
		approveResp := doJSON(t, app, http.MethodPost, "/api/admin/approvals/"+queuedPayload.Approval.ID+"/approve", map[string]any{}, approver.token)
		if approveResp.Code != http.StatusForbidden {
			t.Fatalf("approve queued key request (%s) on disabled project: got %d, want 403: %s", approver.name, approveResp.Code, approveResp.Body)
		}
		if !strings.Contains(approveResp.Body, `"code":"project_forbidden"`) {
			t.Fatalf("approve queued key request (%s) error body = %s, want code project_forbidden", approver.name, approveResp.Body)
		}
		if keys := store.ListProjectKeys(project.ID); len(keys) != 1 || keys[0].ID != existingKey.ID {
			t.Fatalf("disabled project approval (%s) persisted unexpected keys: %+v", approver.name, keys)
		}
		storedApproval, err := store.GetApprovalRequest(queuedPayload.Approval.ID)
		if err != nil {
			t.Fatal(err)
		}
		if storedApproval.Status != "pending" || storedApproval.DecidedBy != "" || storedApproval.DecidedAt != nil {
			t.Fatalf("failed approval (%s) mutated approval request state: %+v", approver.name, storedApproval)
		}
	}

	// 4. Reading existing keys remains independently authorized across roles.
	for name, token := range map[string]string{
		"admin":       adminToken,
		"team_leader": leaderToken,
		"member":      memberToken,
	} {
		keysResp := doJSON(t, app, http.MethodGet, "/api/admin/projects/"+project.ID+"/keys", nil, token)
		if keysResp.Code != http.StatusOK || !strings.Contains(keysResp.Body, existingKey.ID) {
			t.Fatalf("GET existing keys (%s) on disabled project: got %d, want 200 with %s: %s", name, keysResp.Code, existingKey.ID, keysResp.Body)
		}
	}

	// Rejecting the queued approval remains allowed while the project is disabled.
	rejectResp := doJSON(t, app, http.MethodPost, "/api/admin/approvals/"+queuedPayload.Approval.ID+"/reject", map[string]any{
		"reason": "project disabled",
	}, adminToken)
	if rejectResp.Code != http.StatusOK {
		t.Fatalf("reject queued approval on disabled project: got %d, want 200: %s", rejectResp.Code, rejectResp.Body)
	}
	rejectedApproval, err := store.GetApprovalRequest(queuedPayload.Approval.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rejectedApproval.Status != "rejected" {
		t.Fatalf("rejected approval status = %q, want rejected", rejectedApproval.Status)
	}
}

func TestAPIKeyCreateApprovalSucceedsForActiveProject(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{
		ID:     "team_approval_active",
		Name:   "Approval Active Team",
		Status: StatusActive,
	})
	admin, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_approval_active_admin",
		Username: "approval-active-admin",
		Name:     "Approval Active Admin",
		Email:    "approval-active-admin@tokenhub.local",
		Role:     "admin",
		TeamID:   "team_approval_active",
		Status:   StatusActive,
	}, "admin123456")
	if err != nil {
		t.Fatal(err)
	}
	project := store.CreateProject(Project{
		ID:     "prj_approval_active",
		Name:   "Approval Active Project",
		TeamID: "team_approval_active",
		Status: StatusActive,
	})
	store.CreateResource("approval-flows", AdminResource{
		Name:   "Active Project Key Approval",
		Status: StatusActive,
		Fields: map[string]any{
			"trigger":       "api_key_create",
			"approver_role": "admin",
		},
	})

	server := NewWithConfig(store, Config{AdminToken: "approval-active-token", SecretKey: "approval-active-secret"})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	app := server.Handler()

	_, adminSession, err := store.CreateAdminSession(admin.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	queuedResp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+project.ID+"/keys", map[string]any{
		"name": "Approved Active Key",
	}, adminSession.Token)
	if queuedResp.Code != http.StatusAccepted {
		t.Fatalf("queued api_key_create on active project: got %d, want 202: %s", queuedResp.Code, queuedResp.Body)
	}
	var queuedPayload struct {
		Approval ApprovalRequest `json:"approval"`
	}
	if err := json.Unmarshal([]byte(queuedResp.Body), &queuedPayload); err != nil {
		t.Fatal(err)
	}

	approveResp := doJSON(t, app, http.MethodPost, "/api/admin/approvals/"+queuedPayload.Approval.ID+"/approve", map[string]any{}, adminSession.Token)
	if approveResp.Code != http.StatusOK {
		t.Fatalf("approve api_key_create on active project: got %d, want 200: %s", approveResp.Code, approveResp.Body)
	}
	if !strings.Contains(approveResp.Body, `"api_key":"sk_`) || !strings.Contains(approveResp.Body, `"status":"approved"`) {
		t.Fatalf("expected approved key payload: %s", approveResp.Body)
	}
	keys := store.ListProjectKeys(project.ID)
	if len(keys) != 1 || keys[0].Status != StatusActive || keys[0].Name != "Approved Active Key" {
		t.Fatalf("unexpected persisted keys for active project: %+v", keys)
	}
	storedApproval, err := store.GetApprovalRequest(queuedPayload.Approval.ID)
	if err != nil {
		t.Fatal(err)
	}
	if storedApproval.Status != "approved" {
		t.Fatalf("stored approval status = %q, want approved", storedApproval.Status)
	}
}

func TestAPIKeyCreateApprovalDisabledTeamBlocksTeamLeaderApprover(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{
		ID:     "team_approval_disable",
		Name:   "Approval Disable Team",
		Status: StatusActive,
	})
	leader, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_approval_disable_leader",
		Username: "approval-disable-leader",
		Name:     "Approval Disable Leader",
		Email:    "approval-disable-leader@tokenhub.local",
		Role:     "team_leader",
		TeamID:   "team_approval_disable",
		Status:   StatusActive,
	}, "leader123456")
	if err != nil {
		t.Fatal(err)
	}
	member, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_approval_disable_member",
		Username: "approval-disable-member",
		Name:     "Approval Disable Member",
		Email:    "approval-disable-member@tokenhub.local",
		Role:     "user",
		TeamID:   "team_approval_disable",
		Status:   StatusActive,
	}, "member123456")
	if err != nil {
		t.Fatal(err)
	}
	project := store.CreateProject(Project{
		ID:     "prj_approval_disable_team",
		Name:   "Approval Disable Team Project",
		TeamID: "team_approval_disable",
		Status: StatusActive,
	})
	if _, err := store.UpdateProjectTeam(project.ID, "team_approval_disable", "maintainer"); err != nil {
		t.Fatal(err)
	}
	store.CreateResource("approval-flows", AdminResource{
		Name:   "Team Key Approval",
		Status: StatusActive,
		Fields: map[string]any{
			"trigger":       "api_key_create",
			"approver_role": "team_leader",
		},
	})

	server := NewWithConfig(store, Config{AdminToken: "approval-disable-team-token", SecretKey: "approval-disable-team-secret"})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	app := server.Handler()

	_, leaderSession, err := store.CreateAdminSession(leader.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, memberSession, err := store.CreateAdminSession(member.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	queuedResp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+project.ID+"/keys", map[string]any{
		"name": "Queued Member Key",
	}, memberSession.Token)
	if queuedResp.Code != http.StatusAccepted {
		t.Fatalf("member queued api_key_create: got %d, want 202: %s", queuedResp.Code, queuedResp.Body)
	}
	var queuedPayload struct {
		Approval ApprovalRequest `json:"approval"`
	}
	if err := json.Unmarshal([]byte(queuedResp.Body), &queuedPayload); err != nil {
		t.Fatal(err)
	}

	if _, err := store.UpdateResource("teams", "team_approval_disable", AdminResource{Status: StatusDisabled}); err != nil {
		t.Fatal(err)
	}

	if resp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+project.ID+"/keys", map[string]any{
		"name": "Fresh Member Key After Team Disable",
	}, memberSession.Token); resp.Code != http.StatusForbidden {
		t.Fatalf("fresh POST keys after team disable: got %d, want 403: %s", resp.Code, resp.Body)
	}

	approveResp := doJSON(t, app, http.MethodPost, "/api/admin/approvals/"+queuedPayload.Approval.ID+"/approve", map[string]any{}, leaderSession.Token)
	if approveResp.Code != http.StatusForbidden {
		t.Fatalf("team leader approve after team disable: got %d, want 403: %s", approveResp.Code, approveResp.Body)
	}
	if keys := store.ListProjectKeys(project.ID); len(keys) != 0 {
		t.Fatalf("disabled team approval persisted unexpected keys: %+v", keys)
	}
	storedApproval, err := store.GetApprovalRequest(queuedPayload.Approval.ID)
	if err != nil {
		t.Fatal(err)
	}
	if storedApproval.Status != "pending" {
		t.Fatalf("failed disabled-team approval status = %q, want pending", storedApproval.Status)
	}
}
