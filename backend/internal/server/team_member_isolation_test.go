package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTeamMemberCannotAccessOrManagePeerKeysLogsOrUsage(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{
		ID:     "team_isolation",
		Name:   "Isolation Team",
		Status: StatusActive,
	})
	admin, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_iso_admin",
		Username: "iso-admin",
		Name:     "Isolation Admin",
		Email:    "iso-admin@tokenhub.local",
		Role:     "admin",
		TeamID:   "team_isolation",
		Status:   StatusActive,
	}, "admin123456")
	if err != nil {
		t.Fatal(err)
	}
	leader, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_iso_leader",
		Username: "iso-leader",
		Name:     "Isolation Leader",
		Email:    "iso-leader@tokenhub.local",
		Role:     "team_leader",
		TeamID:   "team_isolation",
		Status:   StatusActive,
	}, "leader123456")
	if err != nil {
		t.Fatal(err)
	}
	memberA, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_iso_member_a",
		Username: "iso-member-a",
		Name:     "Isolation Member A",
		Email:    "iso-member-a@tokenhub.local",
		Role:     "user",
		TeamID:   "team_isolation",
		Status:   StatusActive,
	}, "member123456")
	if err != nil {
		t.Fatal(err)
	}
	memberB, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_iso_member_b",
		Username: "iso-member-b",
		Name:     "Isolation Member B",
		Email:    "iso-member-b@tokenhub.local",
		Role:     "user",
		TeamID:   "team_isolation",
		Status:   StatusActive,
	}, "member123456")
	if err != nil {
		t.Fatal(err)
	}

	project := store.CreateProject(Project{
		ID:     "prj_iso_maintainer_team",
		Name:   "Maintainer Linked Team Project",
		TeamID: "team_isolation",
		Status: StatusActive,
	})
	if _, err := store.UpdateProjectTeam(project.ID, "team_isolation", "maintainer"); err != nil {
		t.Fatal(err)
	}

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
	memberAToken := sessionToken(memberA.ID)
	memberBToken := sessionToken(memberB.ID)

	server := NewWithConfig(store, Config{AdminToken: "iso-platform-token", SecretKey: "iso-secret-key"})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	app := server.Handler()

	issueKey := func(token string, name string) string {
		t.Helper()
		resp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+project.ID+"/keys", map[string]any{
			"name": name,
		}, token)
		if resp.Code != http.StatusCreated {
			t.Fatalf("issue key %q failed: %d %s", name, resp.Code, resp.Body)
		}
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(resp.Body), &payload); err != nil {
			t.Fatal(err)
		}
		return payload.ID
	}

	keyAID := issueKey(memberAToken, "Member A Key")
	keyBID := issueKey(memberBToken, "Member B Key")
	leaderKeyID := issueKey(leaderToken, "Leader Key")

	now := time.Now().UTC()
	if err := store.db.Create(&RequestLog{
		ID:               "log_iso_a",
		RequestID:        "req_iso_a",
		ProjectID:        project.ID,
		APIKeyID:         keyAID,
		AttributedUserID: memberA.ID,
		ModelName:        "gpt-4.1-mini",
		StatusCode:       http.StatusOK,
		LatencyMS:        80,
		CreatedAt:        now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&RequestLog{
		ID:               "log_iso_b",
		RequestID:        "req_iso_b",
		ProjectID:        project.ID,
		APIKeyID:         keyBID,
		AttributedUserID: memberB.ID,
		ModelName:        "gpt-4.1-mini",
		StatusCode:       http.StatusOK,
		LatencyMS:        110,
		CreatedAt:        now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&RequestPayloadLog{
		ID:           "payload_iso_a",
		RequestID:    "req_iso_a",
		RequestBody:  `{"messages":[{"role":"user","content":"member-a-prompt"}]}`,
		ResponseBody: `{"id":"chatcmpl_iso_a"}`,
		CreatedAt:    now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&RequestPayloadLog{
		ID:           "payload_iso_b",
		RequestID:    "req_iso_b",
		RequestBody:  `{"messages":[{"role":"user","content":"member-b-secret-prompt"}]}`,
		ResponseBody: `{"id":"chatcmpl_iso_b"}`,
		CreatedAt:    now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&UsageRecord{
		ID:               "usage_iso_a",
		RequestID:        "req_iso_a",
		ProjectID:        project.ID,
		APIKeyID:         keyAID,
		AttributedUserID: memberA.ID,
		ModelName:        "gpt-4.1-mini",
		InputTokens:      60,
		OutputTokens:     40,
		TotalTokens:      100,
		CostUSD:          0.01,
		CreatedAt:        now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&UsageRecord{
		ID:               "usage_iso_b",
		RequestID:        "req_iso_b",
		ProjectID:        project.ID,
		APIKeyID:         keyBID,
		AttributedUserID: memberB.ID,
		ModelName:        "gpt-4.1-mini",
		InputTokens:      300,
		OutputTokens:     200,
		TotalTokens:      500,
		CostUSD:          0.05,
		CreatedAt:        now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateImageJob(ImageJob{
		ID:        "imgjob_iso_a",
		ProjectID: project.ID,
		APIKeyID:  keyAID,
		Status:    imageJobStatusCompleted,
		Model:     openAIImageModelName,
		Action:    "generate",
		CreatedAt: now,
	}, "member-a-image-prompt"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateImageJob(ImageJob{
		ID:        "imgjob_iso_b",
		ProjectID: project.ID,
		APIKeyID:  keyBID,
		Status:    imageJobStatusCompleted,
		Model:     openAIImageModelName,
		Action:    "generate",
		CreatedAt: now,
	}, "member-b-secret-image-prompt"); err != nil {
		t.Fatal(err)
	}

	// Member A must only list their own API keys across both key listing endpoints.
	for _, path := range []string{"/api/admin/api-keys", "/api/admin/projects/" + project.ID + "/keys"} {
		resp := doJSON(t, app, http.MethodGet, path, nil, memberAToken)
		if resp.Code != http.StatusOK {
			t.Fatalf("member A GET %s failed: %d %s", path, resp.Code, resp.Body)
		}
		var payload struct {
			Data []APIKey `json:"data"`
		}
		if err := json.Unmarshal([]byte(resp.Body), &payload); err != nil {
			t.Fatal(err)
		}
		if !apiKeyPayloadContainsID(payload.Data, keyAID) {
			t.Fatalf("member A GET %s omitted own key %s: %s", path, keyAID, resp.Body)
		}
		for _, forbiddenID := range []string{keyBID, leaderKeyID} {
			if apiKeyPayloadContainsID(payload.Data, forbiddenID) {
				t.Fatalf("member A GET %s leaked peer/leader key %s: %s", path, forbiddenID, resp.Body)
			}
		}
	}

	// Member A must not inspect, update, disable, rotate, or delete Member B's API key.
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/api-keys/"+keyBID+"/usage", nil, memberAToken); resp.Code != http.StatusForbidden {
		t.Fatalf("member A reading member B key usage: got %d, want 403: %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodPatch, "/api/admin/api-keys/"+keyBID, map[string]any{
		"name":   "Hijacked Member B Key",
		"status": StatusDisabled,
	}, memberAToken); resp.Code != http.StatusForbidden {
		t.Fatalf("member A patching member B key: got %d, want 403: %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodPost, "/api/admin/api-keys/"+keyBID+"/rotate", map[string]any{}, memberAToken); resp.Code != http.StatusForbidden {
		t.Fatalf("member A rotating member B key: got %d, want 403: %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodDelete, "/api/admin/api-keys/"+keyBID, nil, memberAToken); resp.Code != http.StatusForbidden {
		t.Fatalf("member A deleting member B key: got %d, want 403: %s", resp.Code, resp.Body)
	}
	keyBAfter, ok := store.GetAPIKey(keyBID)
	if !ok || keyBAfter.Name != "Member B Key" || keyBAfter.Status != StatusActive {
		t.Fatalf("member B key was altered by unauthorized member A: ok=%v key=%+v", ok, keyBAfter)
	}

	// Member A must not read Member B's request logs, details, image jobs, or exports.
	for _, path := range []string{
		"/api/admin/audit/requests",
		"/api/admin/audit/requests?user_id=" + memberB.ID,
		"/api/admin/audit/requests?q=req_iso_b",
	} {
		resp := doJSON(t, app, http.MethodGet, path, nil, memberAToken)
		if resp.Code != http.StatusOK {
			t.Fatalf("member A GET %s failed: %d %s", path, resp.Code, resp.Body)
		}
		if strings.Contains(resp.Body, "req_iso_b") {
			t.Fatalf("member A GET %s leaked member B request log: %s", path, resp.Body)
		}
	}
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/audit/requests?api_key_id="+keyBID, nil, memberAToken); resp.Code != http.StatusForbidden {
		t.Fatalf("member A filtering request logs by member B key: got %d, want 403: %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/audit/requests/req_iso_b", nil, memberAToken); resp.Code != http.StatusForbidden {
		t.Fatalf("member A reading member B request detail: got %d, want 403: %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/audit/image-jobs?limit=20", nil, memberAToken); resp.Code != http.StatusOK || !strings.Contains(resp.Body, "imgjob_iso_a") || strings.Contains(resp.Body, "imgjob_iso_b") || strings.Contains(resp.Body, "member-b-secret-image-prompt") {
		t.Fatalf("member A image jobs scope violation: %d %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/export/requests", nil, memberAToken); resp.Code != http.StatusOK || !strings.Contains(resp.Body, "req_iso_a") || strings.Contains(resp.Body, "req_iso_b") {
		t.Fatalf("member A request export leaked peer data: %d %s", resp.Code, resp.Body)
	}

	// Member A must only see own usage across summary, daily, report, breakdown, timeseries, overview, and usage export.
	summaryResp := doJSON(t, app, http.MethodGet, "/api/admin/usage/summary", nil, memberAToken)
	if summaryResp.Code != http.StatusOK {
		t.Fatalf("member A usage summary failed: %d %s", summaryResp.Code, summaryResp.Body)
	}
	var summary map[string]any
	if err := json.Unmarshal([]byte(summaryResp.Body), &summary); err != nil {
		t.Fatal(err)
	}
	if got := int64(usageSummaryNumber(t, summary["total_tokens"])); got != 100 {
		t.Fatalf("member A usage summary total_tokens = %d, want 100: %s", got, summaryResp.Body)
	}
	if got := int64(usageSummaryNumber(t, summary["request_count"])); got != 1 {
		t.Fatalf("member A usage summary request_count = %d, want 1: %s", got, summaryResp.Body)
	}

	dailyResp := doJSON(t, app, http.MethodGet, "/api/admin/usage/daily", nil, memberAToken)
	if dailyResp.Code != http.StatusOK {
		t.Fatalf("member A usage daily failed: %d %s", dailyResp.Code, dailyResp.Body)
	}
	var daily struct {
		Summary map[string]any `json:"summary"`
	}
	if err := json.Unmarshal([]byte(dailyResp.Body), &daily); err != nil {
		t.Fatal(err)
	}
	if got := int64(usageSummaryNumber(t, daily.Summary["total_tokens"])); got != 100 {
		t.Fatalf("member A daily total_tokens = %d, want 100: %s", got, dailyResp.Body)
	}

	reportResp := doJSON(t, app, http.MethodGet, "/api/admin/usage/report?range=all", nil, memberAToken)
	if reportResp.Code != http.StatusOK {
		t.Fatalf("member A usage report failed: %d %s", reportResp.Code, reportResp.Body)
	}
	var report struct {
		Summary map[string]any `json:"summary"`
	}
	if err := json.Unmarshal([]byte(reportResp.Body), &report); err != nil {
		t.Fatal(err)
	}
	if got := int64(usageSummaryNumber(t, report.Summary["total_tokens"])); got != 100 {
		t.Fatalf("member A report total_tokens = %d, want 100: %s", got, reportResp.Body)
	}

	breakdownResp := doJSON(t, app, http.MethodGet, "/api/admin/usage/breakdown", nil, memberAToken)
	if breakdownResp.Code != http.StatusOK {
		t.Fatalf("member A usage breakdown failed: %d %s", breakdownResp.Code, breakdownResp.Body)
	}
	if strings.Contains(breakdownResp.Body, `"total_tokens":600`) || strings.Contains(breakdownResp.Body, `"total_tokens":500`) {
		t.Fatalf("member A usage breakdown leaked peer usage: %s", breakdownResp.Body)
	}

	timeseriesResp := doJSON(t, app, http.MethodGet, "/api/admin/usage/timeseries", nil, memberAToken)
	if timeseriesResp.Code != http.StatusOK {
		t.Fatalf("member A usage timeseries failed: %d %s", timeseriesResp.Code, timeseriesResp.Body)
	}
	var timeseries struct {
		Data []struct {
			TotalTokens int64 `json:"total_tokens"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(timeseriesResp.Body), &timeseries); err != nil {
		t.Fatal(err)
	}
	var seriesTotal int64
	for _, point := range timeseries.Data {
		seriesTotal += point.TotalTokens
	}
	if seriesTotal != 100 {
		t.Fatalf("member A timeseries total_tokens = %d, want 100", seriesTotal)
	}

	overviewResp := doJSON(t, app, http.MethodGet, "/api/admin/overview", nil, memberAToken)
	if overviewResp.Code != http.StatusOK {
		t.Fatalf("member A overview failed: %d %s", overviewResp.Code, overviewResp.Body)
	}
	var overview struct {
		Summary map[string]any `json:"summary"`
	}
	if err := json.Unmarshal([]byte(overviewResp.Body), &overview); err != nil {
		t.Fatal(err)
	}
	if got := int64(usageSummaryNumber(t, overview.Summary["api_key_count"])); got != 1 {
		t.Fatalf("member A overview api_key_count = %d, want 1: %s", got, overviewResp.Body)
	}
	if got := int64(usageSummaryNumber(t, overview.Summary["total_tokens"])); got != 100 {
		t.Fatalf("member A overview total_tokens = %d, want 100: %s", got, overviewResp.Body)
	}

	usageExportResp := doJSON(t, app, http.MethodGet, "/api/admin/export/usage", nil, memberAToken)
	if usageExportResp.Code != http.StatusOK {
		t.Fatalf("member A usage export failed: %d %s", usageExportResp.Code, usageExportResp.Body)
	}
	if strings.Contains(usageExportResp.Body, ",600,") || strings.Contains(usageExportResp.Body, ",500,") {
		t.Fatalf("member A usage export leaked peer usage: %s", usageExportResp.Body)
	}

	// Member A can still read and manage their own key and own logs.
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/api-keys/"+keyAID+"/usage", nil, memberAToken); resp.Code != http.StatusOK {
		t.Fatalf("member A reading own key usage: got %d, want 200: %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/audit/requests/req_iso_a", nil, memberAToken); resp.Code != http.StatusOK || !strings.Contains(resp.Body, "member-a-prompt") {
		t.Fatalf("member A reading own request detail: got %d %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodPatch, "/api/admin/api-keys/"+keyAID, map[string]any{"name": "Member A Key Renamed"}, memberAToken); resp.Code != http.StatusOK {
		t.Fatalf("member A updating own key: got %d, want 200: %s", resp.Code, resp.Body)
	}
	rotateResp := doJSON(t, app, http.MethodPost, "/api/admin/api-keys/"+keyAID+"/rotate", map[string]any{}, memberAToken)
	if rotateResp.Code != http.StatusCreated {
		t.Fatalf("member A rotating own key: got %d, want 201: %s", rotateResp.Code, rotateResp.Body)
	}
	if resp := doJSON(t, app, http.MethodDelete, "/api/admin/api-keys/"+keyAID, nil, memberAToken); resp.Code != http.StatusNoContent {
		t.Fatalf("member A deleting own key: got %d, want 204: %s", resp.Code, resp.Body)
	}

	// Team leader and platform admin retain full intended management and visibility access.
	for name, token := range map[string]string{
		"team_leader": leaderToken,
		"admin":       adminToken,
	} {
		t.Run(name, func(t *testing.T) {
			keysResp := doJSON(t, app, http.MethodGet, "/api/admin/api-keys", nil, token)
			if keysResp.Code != http.StatusOK || !strings.Contains(keysResp.Body, keyBID) || !strings.Contains(keysResp.Body, leaderKeyID) {
				t.Fatalf("%s should list team keys: %d %s", name, keysResp.Code, keysResp.Body)
			}
			logsResp := doJSON(t, app, http.MethodGet, "/api/admin/audit/requests", nil, token)
			if logsResp.Code != http.StatusOK || !strings.Contains(logsResp.Body, "req_iso_a") || !strings.Contains(logsResp.Body, "req_iso_b") {
				t.Fatalf("%s should list all team request logs: %d %s", name, logsResp.Code, logsResp.Body)
			}
			detailResp := doJSON(t, app, http.MethodGet, "/api/admin/audit/requests/req_iso_b", nil, token)
			if detailResp.Code != http.StatusOK {
				t.Fatalf("%s should read member B request detail: %d %s", name, detailResp.Code, detailResp.Body)
			}
			teamSummaryResp := doJSON(t, app, http.MethodGet, "/api/admin/usage/summary", nil, token)
			if teamSummaryResp.Code != http.StatusOK {
				t.Fatalf("%s usage summary failed: %d %s", name, teamSummaryResp.Code, teamSummaryResp.Body)
			}
			var teamSummary map[string]any
			if err := json.Unmarshal([]byte(teamSummaryResp.Body), &teamSummary); err != nil {
				t.Fatal(err)
			}
			if got := int64(usageSummaryNumber(t, teamSummary["total_tokens"])); got != 600 {
				t.Fatalf("%s usage summary total_tokens = %d, want 600", name, got)
			}
			patchResp := doJSON(t, app, http.MethodPatch, "/api/admin/api-keys/"+keyBID, map[string]any{
				"name": "Managed By " + name,
			}, token)
			if patchResp.Code != http.StatusOK {
				t.Fatalf("%s should manage member B key: %d %s", name, patchResp.Code, patchResp.Body)
			}
		})
	}
}

func TestTransferredAPIKeyCannotBeManagedByPreviousCreator(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{
		ID:     "team_transfer",
		Name:   "Transfer Team",
		Status: StatusActive,
	})
	admin, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_transfer_admin",
		Username: "transfer-admin",
		Name:     "Transfer Admin",
		Email:    "transfer-admin@tokenhub.local",
		Role:     "admin",
		TeamID:   "team_transfer",
		Status:   StatusActive,
	}, "admin123456")
	if err != nil {
		t.Fatal(err)
	}
	creator, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_transfer_creator",
		Username: "transfer-creator",
		Name:     "Transfer Creator",
		Email:    "transfer-creator@tokenhub.local",
		Role:     "user",
		TeamID:   "team_transfer",
		Status:   StatusActive,
	}, "creator123456")
	if err != nil {
		t.Fatal(err)
	}
	newOwner, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_transfer_owner",
		Username: "transfer-owner",
		Name:     "Transfer Owner",
		Email:    "transfer-owner@tokenhub.local",
		Role:     "user",
		TeamID:   "team_transfer",
		Status:   StatusActive,
	}, "owner123456")
	if err != nil {
		t.Fatal(err)
	}
	project := store.CreateProject(Project{
		ID:     "prj_transfer",
		Name:   "Transfer Project",
		TeamID: "team_transfer",
		Status: StatusActive,
	})
	if _, err := store.UpdateProjectTeam(project.ID, "team_transfer", "developer"); err != nil {
		t.Fatal(err)
	}

	_, adminSession, err := store.CreateAdminSession(admin.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, creatorSession, err := store.CreateAdminSession(creator.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	app := New(store).Handler()

	created := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+project.ID+"/keys", map[string]any{
		"name": "Creator Original Key",
	}, creatorSession.Token)
	if created.Code != http.StatusCreated {
		t.Fatalf("creator key creation failed: %d %s", created.Code, created.Body)
	}
	var keyPayload struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(created.Body), &keyPayload); err != nil {
		t.Fatal(err)
	}

	transferred := doJSON(t, app, http.MethodPatch, "/api/admin/api-keys/"+keyPayload.ID, map[string]any{
		"owner_user_id": newOwner.ID,
	}, adminSession.Token)
	if transferred.Code != http.StatusOK {
		t.Fatalf("admin key transfer failed: %d %s", transferred.Code, transferred.Body)
	}

	if resp := doJSON(t, app, http.MethodGet, "/api/admin/api-keys", nil, creatorSession.Token); resp.Code != http.StatusOK || strings.Contains(resp.Body, keyPayload.ID) {
		t.Fatalf("previous creator should not list transferred key: %d %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/api-keys/"+keyPayload.ID+"/usage", nil, creatorSession.Token); resp.Code != http.StatusForbidden {
		t.Fatalf("previous creator should not view transferred key usage: got %d, want 403: %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodPatch, "/api/admin/api-keys/"+keyPayload.ID, map[string]any{"status": StatusDisabled}, creatorSession.Token); resp.Code != http.StatusForbidden {
		t.Fatalf("previous creator should not patch transferred key: got %d, want 403: %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodPost, "/api/admin/api-keys/"+keyPayload.ID+"/rotate", map[string]any{}, creatorSession.Token); resp.Code != http.StatusForbidden {
		t.Fatalf("previous creator should not rotate transferred key: got %d, want 403: %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodDelete, "/api/admin/api-keys/"+keyPayload.ID, nil, creatorSession.Token); resp.Code != http.StatusForbidden {
		t.Fatalf("previous creator should not delete transferred key: got %d, want 403: %s", resp.Code, resp.Body)
	}
	stored, ok := store.GetAPIKey(keyPayload.ID)
	if !ok || stored.Status != StatusActive || stored.OwnerUserID != newOwner.ID {
		t.Fatalf("transferred key was altered by previous creator: ok=%v key=%+v", ok, stored)
	}
}

func TestImageJobGetIsolatedPerAPIKeyAndAttributedUser(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{
		ID:     "team_img_iso",
		Name:   "Image Isolation Team",
		Status: StatusActive,
	})
	memberA, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_img_iso_a",
		Username: "img-iso-a",
		Name:     "Image Member A",
		Email:    "img-iso-a@tokenhub.local",
		Role:     "user",
		TeamID:   "team_img_iso",
		Status:   StatusActive,
	}, "member123456")
	if err != nil {
		t.Fatal(err)
	}
	memberB, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_img_iso_b",
		Username: "img-iso-b",
		Name:     "Image Member B",
		Email:    "img-iso-b@tokenhub.local",
		Role:     "user",
		TeamID:   "team_img_iso",
		Status:   StatusActive,
	}, "member123456")
	if err != nil {
		t.Fatal(err)
	}
	project := store.CreateProject(Project{
		ID:     "prj_img_iso",
		Name:   "Shared Image Project",
		TeamID: "team_img_iso",
		Status: StatusActive,
	})
	if _, err := store.UpdateProjectTeam(project.ID, "team_img_iso", "developer"); err != nil {
		t.Fatal(err)
	}

	keyA, secretA, err := store.CreateAPIKey(project.ID, APIKey{
		Name:        "Member A Image Key",
		OwnerUserID: memberA.ID,
		Metadata:    map[string]string{"created_by": memberA.ID},
		Status:      StatusActive,
	}, "thk_img_iso_member_a")
	if err != nil {
		t.Fatal(err)
	}
	keyB, secretB, err := store.CreateAPIKey(project.ID, APIKey{
		Name:        "Member B Image Key",
		OwnerUserID: memberB.ID,
		Metadata:    map[string]string{"created_by": memberB.ID},
		Status:      StatusActive,
	}, "thk_img_iso_member_b")
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	jobB, err := store.CreateImageJob(ImageJob{
		ID:                      "imgjob_idor_b",
		ProjectID:               project.ID,
		APIKeyID:                keyB.ID,
		AttributedUserID:        memberB.ID,
		RequestID:               "req_imgjob_idor_b",
		Status:                  imageJobStatusCompleted,
		Model:                   openAIImageModelName,
		Action:                  "generate",
		RevisedPromptCiphertext: store.encryptSecret("member-b-private-revised-prompt"),
		InputTokens:             12,
		OutputTokens:            36,
		TotalTokens:             48,
		CreatedAt:               now,
	}, "member-b-private-image-prompt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateImageAsset(ImageAsset{
		ID:           "imgasset_idor_b",
		JobID:        jobB.ID,
		ProjectID:    project.ID,
		Role:         "output",
		RelativePath: "idor-b/out.png",
		ContentType:  "image/png",
		ByteSize:     128,
		SHA256:       "deadbeef",
	}); err != nil {
		t.Fatal(err)
	}
	legacyJobA, err := store.CreateImageJob(ImageJob{
		ID:        "imgjob_legacy_a",
		ProjectID: project.ID,
		APIKeyID:  keyA.ID,
		RequestID: "req_imgjob_legacy_a",
		Status:    imageJobStatusCompleted,
		Model:     openAIImageModelName,
		Action:    "generate",
		CreatedAt: now,
	}, "member-a-legacy-image-prompt")
	if err != nil {
		t.Fatal(err)
	}

	server := NewWithConfig(store, Config{
		AdminToken:      "img-iso-admin-token",
		SecretKey:       "img-iso-secret-key",
		ImageStorageDir: t.TempDir(),
	})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	app := server.Handler()

	// Member A must not read Member B's image job in the same shared project.
	crossResp := doJSON(t, app, http.MethodGet, "/v1/image-jobs/"+jobB.ID, nil, secretA)
	if crossResp.Code != http.StatusNotFound {
		t.Fatalf("member A reading member B image job: got %d, want 404: %s", crossResp.Code, crossResp.Body)
	}
	for _, secretText := range []string{"member-b-private-image-prompt", "member-b-private-revised-prompt", "imgasset_idor_b", "signature="} {
		if strings.Contains(crossResp.Body, secretText) {
			t.Fatalf("member A error response leaked %q: %s", secretText, crossResp.Body)
		}
	}

	// Member B can read their own image job with prompt, revised prompt, usage, and signed asset URL.
	ownResp := doJSON(t, app, http.MethodGet, "/v1/image-jobs/"+jobB.ID, nil, secretB)
	if ownResp.Code != http.StatusOK {
		t.Fatalf("member B reading own image job: got %d, want 200: %s", ownResp.Code, ownResp.Body)
	}
	if !strings.Contains(ownResp.Body, "member-b-private-image-prompt") || !strings.Contains(ownResp.Body, "imgasset_idor_b") {
		t.Fatalf("member B response missing expected job data: %s", ownResp.Body)
	}

	// Legacy image job without AttributedUserID remains readable by its owning API key, but isolated from peer keys.
	if resp := doJSON(t, app, http.MethodGet, "/v1/image-jobs/"+legacyJobA.ID, nil, secretA); resp.Code != http.StatusOK {
		t.Fatalf("member A reading own legacy image job: got %d, want 200: %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodGet, "/v1/image-jobs/"+legacyJobA.ID, nil, secretB); resp.Code != http.StatusNotFound {
		t.Fatalf("member B reading member A legacy image job: got %d, want 404: %s", resp.Code, resp.Body)
	}

	// After transferring Key B to Member A, Key B's new attribution must not read Member B's prior image job.
	if _, err := store.UpdateAPIKey(keyB.ID, APIKey{OwnerUserID: memberA.ID}); err != nil {
		t.Fatal(err)
	}
	if resp := doJSON(t, app, http.MethodGet, "/v1/image-jobs/"+jobB.ID, nil, secretB); resp.Code != http.StatusNotFound {
		t.Fatalf("transferred key reading previous owner's image job: got %d, want 404: %s", resp.Code, resp.Body)
	}
}

func TestCanAccessAPIKeyTrimsWhitespaceSymmetrically(t *testing.T) {
	user := AdminUser{ID: "usr_trim", Role: "user"}
	projects := map[string]Project{
		"prj_trim": {ID: "prj_trim", Status: StatusActive},
	}

	ownedWithSpaces := APIKey{
		ID:          "key_owner_spaces",
		ProjectID:   "prj_trim",
		OwnerUserID: " " + user.ID + " ",
		Metadata:    map[string]string{"created_by": "usr_other"},
	}
	if !canAccessAPIKeyWithProjects(user, ownedWithSpaces, projects, nil, nil) {
		t.Fatal("expected owner with surrounding whitespace to access API key")
	}

	createdWithSpaces := APIKey{
		ID:          "key_creator_spaces",
		ProjectID:   "prj_trim",
		OwnerUserID: "   ",
		Metadata:    map[string]string{"created_by": " " + user.ID + " "},
	}
	if !canAccessAPIKeyWithProjects(user, createdWithSpaces, projects, nil, nil) {
		t.Fatal("expected creator with surrounding whitespace on unowned key to access API key")
	}
	if !canManageAPIKeyWithProjects(user, createdWithSpaces, projects, nil, nil) {
		t.Fatal("expected creator with surrounding whitespace on unowned key to manage API key")
	}
}

func TestDirectProjectMaintainerAndOwnerRetainAccessInsideMaintainerLinkedTeam(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{
		ID:     "team_direct_grants",
		Name:   "Direct Grants Team",
		Status: StatusActive,
	})
	directOwner, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_direct_owner",
		Username: "direct-owner",
		Name:     "Direct Owner",
		Email:    "direct-owner@tokenhub.local",
		Role:     "user",
		TeamID:   "team_direct_grants",
		Status:   StatusActive,
	}, "owner123456")
	if err != nil {
		t.Fatal(err)
	}
	directMaintainer, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_direct_maintainer",
		Username: "direct-maintainer",
		Name:     "Direct Maintainer",
		Email:    "direct-maintainer@tokenhub.local",
		Role:     "user",
		TeamID:   "team_direct_grants",
		Status:   StatusActive,
	}, "maintainer123456")
	if err != nil {
		t.Fatal(err)
	}
	peerMember, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_direct_peer",
		Username: "direct-peer",
		Name:     "Direct Peer",
		Email:    "direct-peer@tokenhub.local",
		Role:     "user",
		TeamID:   "team_direct_grants",
		Status:   StatusActive,
	}, "peer123456")
	if err != nil {
		t.Fatal(err)
	}

	project := store.CreateProject(Project{
		ID:          "prj_direct_grants",
		Name:        "Direct Grants Project",
		TeamID:      "team_direct_grants",
		OwnerUserID: directOwner.ID,
		Status:      StatusActive,
	})
	if _, err := store.UpdateProjectTeam(project.ID, "team_direct_grants", "maintainer"); err != nil {
		t.Fatal(err)
	}
	store.CreateResource("project-members", AdminResource{
		ID:     "pm_direct_maintainer",
		Name:   "Direct Maintainer Membership",
		Status: StatusActive,
		Fields: map[string]any{
			"project_id": project.ID,
			"user_id":    directMaintainer.ID,
			"role":       "maintainer",
		},
	})

	sessionToken := func(userID string) string {
		t.Helper()
		_, session, err := store.CreateAdminSession(userID, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return session.Token
	}
	ownerToken := sessionToken(directOwner.ID)
	maintainerToken := sessionToken(directMaintainer.ID)
	peerToken := sessionToken(peerMember.ID)

	server := NewWithConfig(store, Config{AdminToken: "direct-grants-token", SecretKey: "direct-grants-secret"})
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	app := server.Handler()

	peerKeyResp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+project.ID+"/keys", map[string]any{
		"name": "Peer Member Key",
	}, peerToken)
	if peerKeyResp.Code != http.StatusCreated {
		t.Fatalf("peer key creation failed: %d %s", peerKeyResp.Code, peerKeyResp.Body)
	}
	var peerKey struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(peerKeyResp.Body), &peerKey); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	if err := store.db.Create(&RequestLog{
		ID:               "log_direct_peer",
		RequestID:        "req_direct_peer",
		ProjectID:        project.ID,
		APIKeyID:         peerKey.ID,
		AttributedUserID: peerMember.ID,
		ModelName:        "gpt-4.1-mini",
		StatusCode:       http.StatusOK,
		LatencyMS:        75,
		CreatedAt:        now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&RequestPayloadLog{
		ID:           "payload_direct_peer",
		RequestID:    "req_direct_peer",
		RequestBody:  `{"messages":[{"role":"user","content":"direct-peer-prompt"}]}`,
		ResponseBody: `{"id":"chatcmpl_direct_peer"}`,
		CreatedAt:    now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&UsageRecord{
		ID:               "usage_direct_peer",
		RequestID:        "req_direct_peer",
		ProjectID:        project.ID,
		APIKeyID:         peerKey.ID,
		AttributedUserID: peerMember.ID,
		ModelName:        "gpt-4.1-mini",
		InputTokens:      150,
		OutputTokens:     100,
		TotalTokens:      250,
		CostUSD:          0.025,
		CreatedAt:        now,
	}).Error; err != nil {
		t.Fatal(err)
	}

	for name, token := range map[string]string{
		"direct_project_owner":      ownerToken,
		"direct_project_maintainer": maintainerToken,
	} {
		t.Run(name, func(t *testing.T) {
			for _, path := range []string{"/api/admin/api-keys", "/api/admin/projects/" + project.ID + "/keys"} {
				keysResp := doJSON(t, app, http.MethodGet, path, nil, token)
				if keysResp.Code != http.StatusOK || !strings.Contains(keysResp.Body, peerKey.ID) {
					t.Fatalf("%s GET %s should include peer key %s: %d %s", name, path, peerKey.ID, keysResp.Code, keysResp.Body)
				}
			}
			if resp := doJSON(t, app, http.MethodGet, "/api/admin/api-keys/"+peerKey.ID+"/usage", nil, token); resp.Code != http.StatusOK {
				t.Fatalf("%s should read peer key usage: %d %s", name, resp.Code, resp.Body)
			}
			if resp := doJSON(t, app, http.MethodGet, "/api/admin/audit/requests", nil, token); resp.Code != http.StatusOK || !strings.Contains(resp.Body, "req_direct_peer") {
				t.Fatalf("%s should list peer request logs: %d %s", name, resp.Code, resp.Body)
			}
			if resp := doJSON(t, app, http.MethodGet, "/api/admin/audit/requests/req_direct_peer", nil, token); resp.Code != http.StatusOK || !strings.Contains(resp.Body, "direct-peer-prompt") {
				t.Fatalf("%s should read peer request detail: %d %s", name, resp.Code, resp.Body)
			}
			summaryResp := doJSON(t, app, http.MethodGet, "/api/admin/usage/summary", nil, token)
			if summaryResp.Code != http.StatusOK {
				t.Fatalf("%s usage summary failed: %d %s", name, summaryResp.Code, summaryResp.Body)
			}
			var summary map[string]any
			if err := json.Unmarshal([]byte(summaryResp.Body), &summary); err != nil {
				t.Fatal(err)
			}
			if got := int64(usageSummaryNumber(t, summary["total_tokens"])); got != 250 {
				t.Fatalf("%s usage summary total_tokens = %d, want 250: %s", name, got, summaryResp.Body)
			}
			if resp := doJSON(t, app, http.MethodPatch, "/api/admin/api-keys/"+peerKey.ID, map[string]any{
				"name": "Managed By " + name,
			}, token); resp.Code != http.StatusOK {
				t.Fatalf("%s should manage peer key: %d %s", name, resp.Code, resp.Body)
			}
		})
	}
}

func TestProjectCapabilitiesAlignWithKeyIssuanceForIncompleteTeamDirectory(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{ID: "team_primary_viewer", Name: "Primary Viewer Team", Status: StatusActive})
	store.CreateResource("teams", AdminResource{ID: "team_secondary_dev", Name: "Secondary Developer Team", Status: StatusActive})
	store.CreateResource("teams", AdminResource{ID: "team_secondary_maint", Name: "Secondary Maintainer Team", Status: StatusActive})
	store.CreateResource("teams", AdminResource{ID: "team_quick_primary", Name: "Quick Primary Team", Status: StatusActive})

	leader, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_cap_leader",
		Username: "cap-leader",
		Name:     "Capability Leader",
		Email:    "cap-leader@tokenhub.local",
		Role:     "team_leader",
		TeamID:   "team_primary_viewer",
		TeamIDs:  []string{"team_primary_viewer", "team_secondary_dev", "team_secondary_maint"},
		Status:   StatusActive,
	}, "leader123456")
	if err != nil {
		t.Fatal(err)
	}
	quickLeader, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_cap_quick_leader",
		Username: "cap-quick-leader",
		Name:     "Quick Leader",
		Email:    "cap-quick-leader@tokenhub.local",
		Role:     "team_leader",
		TeamID:   "team_quick_primary",
		Status:   StatusActive,
	}, "leader123456")
	if err != nil {
		t.Fatal(err)
	}
	viewerWithDirectIssue, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_cap_viewer_issue",
		Username: "cap-viewer-issue",
		Name:     "Viewer Direct Issue",
		Email:    "cap-viewer-issue@tokenhub.local",
		Role:     "user",
		TeamID:   "team_primary_viewer",
		Status:   StatusActive,
	}, "member123456")
	if err != nil {
		t.Fatal(err)
	}
	secAdmin, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_cap_sec",
		Username: "cap-sec",
		Name:     "Security Admin",
		Email:    "cap-sec@tokenhub.local",
		Role:     "security_admin",
		Status:   StatusActive,
	}, "security123456")
	if err != nil {
		t.Fatal(err)
	}
	platformAdmin, err := store.CreateAdminUser(AdminUser{
		ID:       "usr_cap_admin",
		Username: "cap-admin",
		Name:     "Platform Admin",
		Email:    "cap-admin@tokenhub.local",
		Role:     "admin",
		Status:   StatusActive,
	}, "admin123456")
	if err != nil {
		t.Fatal(err)
	}

	devProject := store.CreateProject(Project{
		ID:     "prj_cap_secondary_dev",
		Name:   "Secondary Dev Project",
		TeamID: "team_primary_viewer",
		Status: StatusActive,
	})
	if _, err := store.UpdateProjectTeam(devProject.ID, "team_primary_viewer", "viewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddProjectTeam(ProjectTeam{ProjectID: devProject.ID, TeamID: "team_secondary_dev", Role: "developer"}); err != nil {
		t.Fatal(err)
	}

	maintProject := store.CreateProject(Project{
		ID:     "prj_cap_secondary_maint",
		Name:   "Secondary Maintainer Project",
		TeamID: "team_primary_viewer",
		Status: StatusActive,
	})
	if _, err := store.UpdateProjectTeam(maintProject.ID, "team_primary_viewer", "viewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddProjectTeam(ProjectTeam{ProjectID: maintProject.ID, TeamID: "team_secondary_maint", Role: "maintainer"}); err != nil {
		t.Fatal(err)
	}
	peerKey, _, err := store.CreateAPIKey(maintProject.ID, APIKey{
		Name:        "Secondary Maint Peer Key",
		OwnerUserID: viewerWithDirectIssue.ID,
		Status:      StatusActive,
		Metadata:    map[string]string{"created_by": viewerWithDirectIssue.ID},
	}, "thk_cap_secondary_maint_peer")
	if err != nil {
		t.Fatal(err)
	}

	quickProject := store.CreateProject(Project{
		ID:     "prj_cap_quick_primary",
		Name:   "Quick Primary Project",
		TeamID: "team_quick_primary",
		Status: StatusActive,
	})

	disabledProject := store.CreateProject(Project{
		ID:     "prj_cap_disabled",
		Name:   "Disabled Project",
		TeamID: "team_quick_primary",
		Status: StatusDisabled,
	})
	disabledProjectKey, _, err := store.CreateAPIKey(disabledProject.ID, APIKey{
		Name:        "Existing Disabled Project Key",
		OwnerUserID: quickLeader.ID,
		Status:      StatusActive,
		Metadata:    map[string]string{"created_by": quickLeader.ID},
	}, "thk_cap_disabled_existing")
	if err != nil {
		t.Fatal(err)
	}

	store.CreateResource("project-members", AdminResource{
		Name:   "Viewer Direct Issue Member",
		Status: StatusActive,
		Fields: map[string]any{
			"project_id":     devProject.ID,
			"user_id":        viewerWithDirectIssue.ID,
			"role":           "viewer",
			"can_issue_keys": true,
		},
	})

	server := NewWithConfig(store, Config{AdminToken: "cap-platform-token", SecretKey: "cap-secret-key"})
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
	leaderToken := sessionToken(leader.ID)
	quickLeaderToken := sessionToken(quickLeader.ID)
	viewerDirectToken := sessionToken(viewerWithDirectIssue.ID)
	secToken := sessionToken(secAdmin.ID)
	adminToken := sessionToken(platformAdmin.ID)

	type projectCapability struct {
		ID              string `json:"id"`
		EffectiveRole   string `json:"effective_role"`
		CanIssueAPIKeys *bool  `json:"can_issue_api_keys"`
	}
	findCapability := func(t *testing.T, items []projectCapability, projectID string) (projectCapability, bool) {
		t.Helper()
		for _, item := range items {
			if item.ID == projectID {
				return item, true
			}
		}
		return projectCapability{}, false
	}
	loadCapabilities := func(t *testing.T, token string) ([]projectCapability, []projectCapability) {
		t.Helper()
		overviewResp := doJSON(t, app, http.MethodGet, "/api/admin/overview", nil, token)
		if overviewResp.Code != http.StatusOK {
			t.Fatalf("GET /api/admin/overview failed: %d %s", overviewResp.Code, overviewResp.Body)
		}
		var overview struct {
			Projects []projectCapability `json:"projects"`
		}
		if err := json.Unmarshal([]byte(overviewResp.Body), &overview); err != nil {
			t.Fatal(err)
		}
		projectsResp := doJSON(t, app, http.MethodGet, "/api/admin/projects", nil, token)
		if projectsResp.Code != http.StatusOK {
			t.Fatalf("GET /api/admin/projects failed: %d %s", projectsResp.Code, projectsResp.Body)
		}
		var listed struct {
			Data []projectCapability `json:"data"`
		}
		if err := json.Unmarshal([]byte(projectsResp.Body), &listed); err != nil {
			t.Fatal(err)
		}
		return overview.Projects, listed.Data
	}
	assertCapability := func(t *testing.T, items []projectCapability, source string, projectID string, wantRole string, wantCanIssue bool) {
		t.Helper()
		item, ok := findCapability(t, items, projectID)
		if !ok {
			t.Fatalf("%s missing project %s in %+v", source, projectID, items)
		}
		if item.EffectiveRole != wantRole {
			t.Fatalf("%s project %s effective_role = %q, want %q", source, projectID, item.EffectiveRole, wantRole)
		}
		if item.CanIssueAPIKeys == nil || *item.CanIssueAPIKeys != wantCanIssue {
			t.Fatalf("%s project %s can_issue_api_keys = %v, want %v", source, projectID, item.CanIssueAPIKeys, wantCanIssue)
		}
	}

	// Case 1: team_leader's GET /api/admin/resources/teams only returns primary team,
	// yet active secondary developer/maintainer teams grant server-computed capability.
	teamsResp := doJSON(t, app, http.MethodGet, "/api/admin/resources/teams", nil, leaderToken)
	if teamsResp.Code != http.StatusOK {
		t.Fatalf("leader GET /api/admin/resources/teams failed: %d %s", teamsResp.Code, teamsResp.Body)
	}
	var teamsPayload struct {
		Data []AdminResource `json:"data"`
	}
	if err := json.Unmarshal([]byte(teamsResp.Body), &teamsPayload); err != nil {
		t.Fatal(err)
	}
	if len(teamsPayload.Data) != 1 || teamsPayload.Data[0].ID != "team_primary_viewer" {
		t.Fatalf("leader teams directory should contain only primary team, got %+v", teamsPayload.Data)
	}

	leaderOverview, leaderProjects := loadCapabilities(t, leaderToken)
	assertCapability(t, leaderOverview, "leader overview", devProject.ID, "developer", true)
	assertCapability(t, leaderProjects, "leader projects", devProject.ID, "developer", true)
	assertCapability(t, leaderOverview, "leader overview", maintProject.ID, "maintainer", true)
	assertCapability(t, leaderProjects, "leader projects", maintProject.ID, "maintainer", true)

	issued := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+devProject.ID+"/keys", map[string]any{
		"name": "Secondary Active Dev Key",
	}, leaderToken)
	if issued.Code != http.StatusCreated {
		t.Fatalf("leader should issue key via active secondary developer team: %d %s", issued.Code, issued.Body)
	}
	if resp := doJSON(t, app, http.MethodPatch, "/api/admin/api-keys/"+peerKey.ID, map[string]any{
		"name": "Managed via Secondary Active Maintainer",
	}, leaderToken); resp.Code != http.StatusOK {
		t.Fatalf("leader should manage peer key via active secondary maintainer team: %d %s", resp.Code, resp.Body)
	}

	// Negative control: disabling secondary teams revokes capability and API access immediately.
	if _, err := store.UpdateResource("teams", "team_secondary_dev", AdminResource{Status: StatusDisabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateResource("teams", "team_secondary_maint", AdminResource{Status: StatusDisabled}); err != nil {
		t.Fatal(err)
	}
	leaderOverview, leaderProjects = loadCapabilities(t, leaderToken)
	assertCapability(t, leaderOverview, "leader overview after disable", devProject.ID, "viewer", false)
	assertCapability(t, leaderProjects, "leader projects after disable", devProject.ID, "viewer", false)
	assertCapability(t, leaderOverview, "leader overview after disable", maintProject.ID, "viewer", false)
	assertCapability(t, leaderProjects, "leader projects after disable", maintProject.ID, "viewer", false)

	forbidden := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+devProject.ID+"/keys", map[string]any{
		"name": "Secondary Disabled Dev Key",
	}, leaderToken)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("disabled secondary developer team must block key issuance: %d %s", forbidden.Code, forbidden.Body)
	}
	if resp := doJSON(t, app, http.MethodPatch, "/api/admin/api-keys/"+peerKey.ID, map[string]any{
		"name": "Blocked via Secondary Disabled Maintainer",
	}, leaderToken); resp.Code != http.StatusForbidden {
		t.Fatalf("disabled secondary maintainer team must block peer key management: %d %s", resp.Code, resp.Body)
	}

	// Platform admin session: active project allows issuance, disabled project advertises
	// can_issue_api_keys=false and blocks POST while still allowing GET of existing keys.
	t.Run("platform_admin_disabled_project", func(t *testing.T) {
		adminOverview, adminProjects := loadCapabilities(t, adminToken)
		assertCapability(t, adminOverview, "admin overview active project", devProject.ID, "owner", true)
		assertCapability(t, adminProjects, "admin projects active project", devProject.ID, "owner", true)
		assertCapability(t, adminOverview, "admin overview disabled project", disabledProject.ID, "owner", false)
		assertCapability(t, adminProjects, "admin projects disabled project", disabledProject.ID, "owner", false)

		if resp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+devProject.ID+"/keys", map[string]any{
			"name": "Platform Admin Active Project Key",
		}, adminToken); resp.Code != http.StatusCreated {
			t.Fatalf("platform admin should issue key on active project: %d %s", resp.Code, resp.Body)
		}
		if resp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+disabledProject.ID+"/keys", map[string]any{
			"name": "Platform Admin Disabled Project Key",
		}, adminToken); resp.Code != http.StatusForbidden {
			t.Fatalf("disabled project must block platform admin key issuance: %d %s", resp.Code, resp.Body)
		}
		if resp := doJSON(t, app, http.MethodGet, "/api/admin/projects/"+disabledProject.ID+"/keys", nil, adminToken); resp.Code != http.StatusOK || !strings.Contains(resp.Body, disabledProjectKey.ID) {
			t.Fatalf("platform admin should still read existing keys on disabled project: %d %s", resp.Code, resp.Body)
		}
	})

	// Case 2: Quick Access (overview without teams resource) receives server-computed capability
	// for primary-team project, disabled project stays non-issueable, and disabling the team revokes access.
	quickOverview, quickProjects := loadCapabilities(t, quickLeaderToken)
	assertCapability(t, quickOverview, "quick leader overview", quickProject.ID, "maintainer", true)
	assertCapability(t, quickProjects, "quick leader projects", quickProject.ID, "maintainer", true)
	assertCapability(t, quickOverview, "quick leader overview disabled project", disabledProject.ID, "maintainer", false)
	assertCapability(t, quickProjects, "quick leader projects disabled project", disabledProject.ID, "maintainer", false)
	if resp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+disabledProject.ID+"/keys", map[string]any{
		"name": "Quick Leader Disabled Project Key",
	}, quickLeaderToken); resp.Code != http.StatusForbidden {
		t.Fatalf("disabled project must block team leader key issuance: %d %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/projects/"+disabledProject.ID+"/keys", nil, quickLeaderToken); resp.Code != http.StatusOK || !strings.Contains(resp.Body, disabledProjectKey.ID) {
		t.Fatalf("team leader should still read existing keys on disabled project: %d %s", resp.Code, resp.Body)
	}

	if _, err := store.UpdateResource("teams", "team_quick_primary", AdminResource{Status: StatusDisabled}); err != nil {
		t.Fatal(err)
	}
	quickOverview, quickProjects = loadCapabilities(t, quickLeaderToken)
	if _, ok := findCapability(t, quickOverview, quickProject.ID); ok {
		t.Fatalf("disabled primary team must hide quick project from overview: %+v", quickOverview)
	}
	if _, ok := findCapability(t, quickProjects, quickProject.ID); ok {
		t.Fatalf("disabled primary team must hide quick project from projects: %+v", quickProjects)
	}
	if resp := doJSON(t, app, http.MethodPost, "/api/admin/projects/"+quickProject.ID+"/keys", map[string]any{
		"name": "Disabled Quick Primary Key",
	}, quickLeaderToken); resp.Code != http.StatusForbidden {
		t.Fatalf("disabled primary team must block key issuance: %d %s", resp.Code, resp.Body)
	}
	if resp := doJSON(t, app, http.MethodGet, "/api/admin/projects/"+disabledProject.ID+"/keys", nil, quickLeaderToken); resp.Code != http.StatusForbidden {
		t.Fatalf("disabled primary team must block reading project keys: %d %s", resp.Code, resp.Body)
	}

	// Direct viewer with explicit can_issue_keys=true keeps effective_role="viewer" and can_issue_api_keys=true.
	viewerOverview, viewerProjects := loadCapabilities(t, viewerDirectToken)
	assertCapability(t, viewerOverview, "viewer direct overview", devProject.ID, "viewer", true)
	assertCapability(t, viewerProjects, "viewer direct projects", devProject.ID, "viewer", true)

	// Security admin sees projects globally in overview but never gets key issuance capability.
	secOverviewResp := doJSON(t, app, http.MethodGet, "/api/admin/overview", nil, secToken)
	if secOverviewResp.Code != http.StatusOK {
		t.Fatalf("security admin GET /api/admin/overview failed: %d %s", secOverviewResp.Code, secOverviewResp.Body)
	}
	var secOverview struct {
		Projects []projectCapability `json:"projects"`
	}
	if err := json.Unmarshal([]byte(secOverviewResp.Body), &secOverview); err != nil {
		t.Fatal(err)
	}
	assertCapability(t, secOverview.Projects, "security overview", devProject.ID, "viewer", false)
}
