package server

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The console consent page reads a pending sign-in request and approves or
// denies it. Approval follows the console's own key issuance rules, so a
// browser sign-in never grants more than the user could create by hand.

type oauthConsentProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Server) handleOAuthConsentGet(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorizeAdminUser(w, r)
	if !ok {
		return
	}
	request, client, ok := s.pendingOAuthConsent(w, r)
	if !ok {
		return
	}
	redirect, _ := url.Parse(request.RedirectURI)
	personal := normalizeAdminRole(user.Role) == "user"
	projects := []oauthConsentProject{}
	if personal {
		if project, err := s.personalAPIKeyProject(user); err == nil {
			projects = append(projects, oauthConsentProject{ID: project.ID, Name: project.Name})
		}
	} else {
		for _, project := range s.store.ListProjects() {
			if s.activeProject(project.ID) && s.canUseProjectForAPIKey(user, project.ID) {
				projects = append(projects, oauthConsentProject{ID: project.ID, Name: project.Name})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"client_name":              client.Name,
		"redirect_port":            redirect.Port(),
		"project_selectable":       !personal,
		"projects":                 projects,
		"access_token_ttl_seconds": int64(oauthAccessTokenTTL / time.Second),
		"sign_in_lifetime_seconds": int64(oauthGrantLifetime / time.Second),
		"refresh_idle_ttl_seconds": int64(oauthRefreshTokenIdleTTL / time.Second),
	})
}

func (s *Server) handleOAuthConsentApprove(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorizeAdminUser(w, r)
	if !ok {
		return
	}
	request, _, ok := s.pendingOAuthConsent(w, r)
	if !ok {
		return
	}
	var body struct {
		ProjectID string `json:"project_id"`
	}
	if err := s.decodeJSONOptional(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	projectID, err := s.oauthApprovalProject(user, body.ProjectID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := s.checkOAuthSubject(user, projectID); err != nil {
		writeError(w, r, err)
		return
	}
	issuer, err := s.oauthIssuer(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	code, err := randomHex(32)
	if err != nil {
		writeError(w, r, err)
		return
	}
	approved, ok, err := s.store.ApproveOAuthAuthorizationRequest(request.ID, user.ID, projectID, code)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !ok {
		writeError(w, r, errOAuthConsentGone)
		return
	}
	s.recordAdminAudit(r, user, "oauth_approve", nativeClientResourceKind, approved.ClientID, nil, map[string]any{"project_id": projectID})
	writeJSON(w, http.StatusOK, map[string]any{
		"redirect_url": oauthClientRedirect(approved.RedirectURI, issuer, approved.State, url.Values{"code": {code}}),
	})
}

func (s *Server) handleOAuthConsentDeny(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeAdminUser(w, r); !ok {
		return
	}
	issuer, err := s.oauthIssuer(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	denied, ok, err := s.store.DenyOAuthAuthorizationRequest(r.PathValue("request_id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !ok {
		writeError(w, r, errOAuthConsentGone)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"redirect_url": oauthClientRedirect(denied.RedirectURI, issuer, denied.State, url.Values{
			"error":             {"access_denied"},
			"error_description": {"The user denied the sign-in request"},
		}),
	})
}

var errOAuthConsentGone = NewHTTPError(http.StatusNotFound, "oauth_request_not_found", "This sign-in request has expired or was already handled")

// pendingOAuthConsent loads the request named in the path while its client is
// still registered with the same redirect URI.
func (s *Server) pendingOAuthConsent(w http.ResponseWriter, r *http.Request) (oauthAuthorizationRequest, AdminResource, bool) {
	request, found, err := s.store.PendingOAuthAuthorizationRequest(r.PathValue("request_id"))
	if err != nil {
		writeError(w, r, err)
		return oauthAuthorizationRequest{}, AdminResource{}, false
	}
	if !found {
		writeError(w, r, errOAuthConsentGone)
		return oauthAuthorizationRequest{}, AdminResource{}, false
	}
	client, active, err := s.nativeClient(request.ClientID)
	if err != nil {
		writeError(w, r, err)
		return oauthAuthorizationRequest{}, AdminResource{}, false
	}
	if !active || !nativeClientRedirectMatches(stringField(client.Fields, nativeClientRedirectURIField), request.RedirectURI) {
		writeError(w, r, errOAuthConsentGone)
		return oauthAuthorizationRequest{}, AdminResource{}, false
	}
	return request, client, true
}

// oauthApprovalProject picks the project the way key creation does: the user
// role gets its personal key project, other roles name a project.
func (s *Server) oauthApprovalProject(user AdminUser, requested string) (string, error) {
	if normalizeAdminRole(user.Role) == "user" {
		project, err := s.personalAPIKeyProject(user)
		return project.ID, err
	}
	if strings.TrimSpace(requested) == "" {
		return "", NewHTTPError(http.StatusBadRequest, "project_required", "Project ID is required")
	}
	return requested, nil
}

// checkOAuthSubject decides whether user could create a key in projectID from
// the console right now, through the project's key route or the personal one.
// It runs at approval, code exchange and every refresh. Ineligibility is a
// 403; a failed read is returned as is.
func (s *Server) checkOAuthSubject(user AdminUser, projectID string) error {
	if user.Status != "" && user.Status != StatusActive {
		return NewHTTPError(http.StatusForbidden, "admin_user_disabled", "Admin user is disabled")
	}
	if !canAdmin(user.Role, "api_key", http.MethodPost) {
		return NewHTTPError(http.StatusForbidden, "api_key_create_forbidden", "Your role cannot create API keys")
	}
	if !s.activeProject(projectID) || (!s.canUseProjectForAPIKey(user, projectID) && !s.isPersonalAPIKeyProject(user, projectID)) {
		return NewHTTPError(http.StatusForbidden, "project_forbidden", "You cannot create API keys in this project")
	}
	flows, err := s.store.ListResourcesChecked("approval-flows")
	if err != nil {
		return err
	}
	payload := map[string]any{"project_id": projectID, "owner_user_id": user.ID, "requested_action": "api_key_create"}
	if _, required := matchingApprovalFlow(flows, "api_key_create", payload); required {
		return NewHTTPError(http.StatusForbidden, "api_key_approval_required", "Creating API keys requires approval, so browser sign-in is not available")
	}
	return nil
}

func (s *Server) isPersonalAPIKeyProject(user AdminUser, projectID string) bool {
	project, err := s.personalAPIKeyProject(user)
	return err == nil && project.ID == projectID
}

func (s *Server) activeProject(projectID string) bool {
	project, ok := s.store.GetProject(projectID)
	return ok && (project.Status == "" || project.Status == StatusActive)
}
