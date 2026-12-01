package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
)

// Public endpoints of the native-client authorization server: RFC 8414
// metadata, the authorization endpoint that hands the browser to the console
// consent page, and the token and revocation endpoints. They live under /api
// so the reverse-proxy rules that already forward /api reach them.

const (
	oauthAuthorizePath   = "/api/oauth/authorize"
	oauthTokenPath       = "/api/oauth/token"
	oauthRevokePath      = "/api/oauth/revoke"
	oauthMetadataPath    = "/.well-known/oauth-authorization-server"
	oauthConsentPage     = "/authorize"
	oauthFormBodyLimit   = 16 << 10
	signInKeyNamePattern = "%s (browser sign-in)"
)

func (s *Server) registerNativeClientOAuthRoutes() {
	s.registerSingleMethodRoute(http.MethodGet, oauthMetadataPath, s.handleOAuthMetadata, jsonMethodNotAllowed(http.MethodGet))
	s.registerSingleMethodRoute(http.MethodGet, oauthMetadataPath+"/{issuer_path...}", s.handleOAuthMetadata, jsonMethodNotAllowed(http.MethodGet))
	s.registerSingleMethodRoute(http.MethodGet, oauthAuthorizePath, s.handleOAuthAuthorize, jsonMethodNotAllowed(http.MethodGet))
	s.registerSingleMethodRoute(http.MethodPost, oauthTokenPath, s.handleOAuthToken, jsonMethodNotAllowed(http.MethodPost))
	s.registerSingleMethodRoute(http.MethodPost, oauthRevokePath, s.handleOAuthRevoke, jsonMethodNotAllowed(http.MethodPost))
	s.registerSingleMethodRoute(http.MethodGet, "/api/admin/oauth/authorizations/{request_id}", s.handleOAuthConsentGet, s.adminAuthenticationMethodNotAllowed(http.MethodGet))
	s.registerSingleMethodRoute(http.MethodPost, "/api/admin/oauth/authorizations/{request_id}/approve", s.handleOAuthConsentApprove, s.adminAuthenticationMethodNotAllowed(http.MethodPost))
	s.registerSingleMethodRoute(http.MethodPost, "/api/admin/oauth/authorizations/{request_id}/deny", s.handleOAuthConsentDeny, s.adminAuthenticationMethodNotAllowed(http.MethodPost))
}

// oauthIssuer is the authorization server identifier (RFC 8414 section 2). It
// comes from the same public address as /openapi.json but must use HTTPS
// unless the host is loopback, and must not have a query.
func (s *Server) oauthIssuer(r *http.Request) (string, error) {
	raw := s.publicGatewayURL(r)
	if strings.Contains(raw, "?") {
		return "", NewHTTPError(http.StatusInternalServerError, "invalid_public_base_url", "Public base URL must not include a query to serve as the OAuth issuer")
	}
	return normalizeOpenAPIServerURL(raw, false)
}

func (s *Server) handleOAuthMetadata(w http.ResponseWriter, r *http.Request) {
	issuer, err := s.oauthIssuer(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	// RFC 8414 section 3.1 inserts the well-known segment before the issuer
	// path. The suffix-free form also arrives here when a reverse proxy strips
	// the issuer path prefix.
	if suffix := r.PathValue("issuer_path"); suffix != "" {
		parsed, _ := url.Parse(issuer)
		if "/"+suffix != parsed.Path {
			writeError(w, r, NewHTTPError(http.StatusNotFound, "not_found", "Not found"))
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         issuer,
		"authorization_endpoint":                         issuer + oauthAuthorizePath,
		"token_endpoint":                                 issuer + oauthTokenPath,
		"revocation_endpoint":                            issuer + oauthRevokePath,
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"revocation_endpoint_auth_methods_supported":     []string{"none"},
		"authorization_response_iss_parameter_supported": true,
	})
}

// handleOAuthAuthorize shows an error in place until the client and redirect
// URI are trusted; afterwards every error goes back to the client (RFC 6749
// section 4.1.2.1).
func (s *Server) handleOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	clientID := query.Get("client_id")
	redirectURI := query.Get("redirect_uri")
	client, active, err := s.nativeClient(clientID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !active || !nativeClientRedirectMatches(stringField(client.Fields, nativeClientRedirectURIField), redirectURI) {
		writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_oauth_client", "The client is not registered or the redirect URI does not match its registration"))
		return
	}
	issuer, err := s.oauthIssuer(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	state := query.Get("state")
	reject := func(code string, description string) {
		target := oauthClientRedirect(redirectURI, issuer, state, url.Values{"error": {code}, "error_description": {description}})
		http.Redirect(w, r, target, http.StatusFound)
	}
	if query.Get("response_type") != "code" {
		reject("unsupported_response_type", "response_type must be code")
		return
	}
	if query.Get("scope") != "" {
		reject("invalid_scope", "Omit scope; a sign-in grants the access of a key the user could create")
		return
	}
	codeChallenge := query.Get("code_challenge")
	if query.Get("code_challenge_method") != "S256" || !validAdminOAuthCodeChallenge(codeChallenge) {
		reject("invalid_request", "PKCE with code_challenge_method S256 is required")
		return
	}
	request, err := s.store.SaveOAuthAuthorizationRequest(oauthAuthorizationRequest{
		ClientID:      clientID,
		RedirectURI:   redirectURI,
		State:         state,
		CodeChallenge: codeChallenge,
	}, s.clientIP(r))
	if err != nil {
		if AsHTTPError(err).Status == http.StatusTooManyRequests {
			reject("temporarily_unavailable", "Too many pending sign-ins; try again later")
			return
		}
		log.Printf("[tokenhub] save oauth authorization request client_id=%s: %v", clientID, err)
		reject("server_error", "The sign-in request could not be saved")
		return
	}
	http.Redirect(w, r, s.consolePageURL(r, oauthConsentPage+"?request="+url.QueryEscape(request.ID)), http.StatusFound)
}

// oauthClientRedirect builds the authorization response, which always names
// the issuer (RFC 9207).
func oauthClientRedirect(redirectURI string, issuer string, state string, values url.Values) string {
	target, _ := url.Parse(redirectURI)
	if state != "" {
		values.Set("state", state)
	}
	values.Set("iss", issuer)
	target.RawQuery = values.Encode()
	return target.String()
}

func (s *Server) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, oauthFormBodyLimit)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "The request body must be form-encoded")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		s.redeemNativeClientOAuthCode(w, r)
	case "refresh_token":
		s.refreshNativeClientOAuthGrant(w, r)
	case "":
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "grant_type is required")
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "Only authorization_code and refresh_token are supported")
	}
}

func (s *Server) redeemNativeClientOAuthCode(w http.ResponseWriter, r *http.Request) {
	form := r.PostForm
	client, active, err := s.nativeClient(form.Get("client_id"))
	if err != nil {
		writeOAuthServerError(w, "read native client", err)
		return
	}
	if !active {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "The client is not registered or is disabled")
		return
	}
	request, err := s.store.ConsumeOAuthAuthorizationCode(form.Get("code"), client.ID, form.Get("redirect_uri"), form.Get("code_verifier"))
	s.auditOAuthReplay(r, err)
	if errors.Is(err, errOAuthInvalidGrant) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "The authorization code is invalid, expired or already used")
		return
	}
	if err != nil {
		writeOAuthServerError(w, "redeem authorization code", err)
		return
	}
	user, ok := s.findAdminUser(request.UserID)
	if !ok {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "The approving user no longer exists")
		return
	}
	if err := s.checkOAuthSubject(user, request.ProjectID); err != nil {
		s.writeOAuthSubjectError(w, err)
		return
	}
	key, tokens, err := s.store.CreateOAuthGrant(request, fmt.Sprintf(signInKeyNamePattern, client.Name))
	if err != nil {
		writeOAuthServerError(w, "create oauth grant", err)
		return
	}
	s.recordAdminAudit(r, user, "create", "api_key", key.ID, "", map[string]any{
		"project_id": key.ProjectID, "name": key.Name, "owner_user_id": key.OwnerUserID,
		"oauth_client_id": client.ID,
	})
	writeOAuthTokens(w, tokens)
}

func (s *Server) refreshNativeClientOAuthGrant(w http.ResponseWriter, r *http.Request) {
	form := r.PostForm
	if form.Get("scope") != "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_scope", "Omit scope; a refresh keeps the access of the original sign-in")
		return
	}
	refreshToken := form.Get("refresh_token")
	grant, err := s.store.OAuthGrantForRefresh(refreshToken)
	s.auditOAuthReplay(r, err)
	if errors.Is(err, errOAuthInvalidGrant) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "The refresh token is invalid, expired or revoked")
		return
	}
	if err != nil {
		writeOAuthServerError(w, "read oauth grant", err)
		return
	}
	if clientID := form.Get("client_id"); clientID != "" && clientID != grant.ClientID {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "The refresh token was issued to another client")
		return
	}
	_, active, err := s.nativeClient(grant.ClientID)
	if err != nil {
		writeOAuthServerError(w, "read native client", err)
		return
	}
	user, ok := s.findAdminUser(grant.UserID)
	if !active || !ok {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "The client or user is no longer available")
		return
	}
	if err := s.checkOAuthSubject(user, grant.ProjectID); err != nil {
		s.writeOAuthSubjectError(w, err)
		return
	}
	tokens, err := s.store.RotateOAuthRefreshToken(refreshToken, grant.ID)
	s.auditOAuthReplay(r, err)
	if errors.Is(err, errOAuthInvalidGrant) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "The refresh token is invalid, expired or revoked")
		return
	}
	if err != nil {
		writeOAuthServerError(w, "rotate refresh token", err)
		return
	}
	writeOAuthTokens(w, tokens)
}

// handleOAuthRevoke ends the grant behind either token (RFC 7009). The client
// names itself, as public clients do at the token endpoint, and may only end
// its own grants. Unknown tokens succeed so callers learn nothing about them.
func (s *Server) handleOAuthRevoke(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, oauthFormBodyLimit)
	if err := r.ParseForm(); err != nil || r.PostForm.Get("token") == "" || r.PostForm.Get("client_id") == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "token and client_id are required")
		return
	}
	grant, err := s.store.RevokeOAuthToken(r.PostForm.Get("token"), r.PostForm.Get("client_id"))
	if errors.Is(err, errOAuthInvalidGrant) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "The token was issued to another client")
		return
	}
	if err != nil {
		writeOAuthServerError(w, "revoke oauth token", err)
		return
	}
	if grant.ID != "" {
		owner, ok := s.findAdminUser(grant.UserID)
		if !ok {
			owner.ID = grant.UserID
		}
		s.recordOAuthRevocation(r, owner, grant, "client_revocation")
	}
	w.WriteHeader(http.StatusOK)
}

// auditOAuthReplay records the grant that a replayed code or refresh token
// revoked. The replay may come from an attacker, so the system is the actor.
func (s *Server) auditOAuthReplay(r *http.Request, err error) {
	var replay oauthReplayError
	if errors.As(err, &replay) {
		s.recordOAuthRevocation(r, AdminUser{ID: "system", Name: "System", Role: "system"}, replay.grant, replay.reason)
	}
}

func (s *Server) recordOAuthRevocation(r *http.Request, actor AdminUser, grant oauthGrant, reason string) {
	s.recordAdminAuditWithStatus(r, actor, "revoke", "api_key", grant.APIKeyID, "success", reason, nil, map[string]any{
		"project_id": grant.ProjectID, "owner_user_id": grant.UserID,
		"oauth_client_id": grant.ClientID, "oauth_grant_id": grant.ID,
	})
}

// writeOAuthSubjectError turns a failed eligibility check into invalid_grant;
// a failed read stays a server error so the client keeps its tokens.
func (s *Server) writeOAuthSubjectError(w http.ResponseWriter, err error) {
	if AsHTTPError(err).Status == http.StatusForbidden {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", AsHTTPError(err).Message)
		return
	}
	writeOAuthServerError(w, "check oauth subject", err)
}

func writeOAuthTokens(w http.ResponseWriter, tokens oauthTokenSet) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  tokens.AccessToken,
		"token_type":    "Bearer",
		"expires_in":    tokens.ExpiresIn,
		"refresh_token": tokens.RefreshToken,
	})
}

// writeOAuthError uses the RFC 6749 section 5.2 error body that OAuth clients
// parse, not the gateway's own error envelope.
func writeOAuthError(w http.ResponseWriter, status int, code string, description string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, status, map[string]string{"error": code, "error_description": description})
}

func writeOAuthServerError(w http.ResponseWriter, operation string, err error) {
	log.Printf("[tokenhub] oauth %s failed: %v", operation, err)
	writeOAuthError(w, http.StatusInternalServerError, "server_error", "The request could not be completed; try again later")
}

// validateGatewayCredential accepts a project API key or a browser sign-in
// access token.
func (s *Server) validateGatewayCredential(raw string, clientIP string) (Project, APIKey, error) {
	project, key, err := s.store.ValidateAPIKey(raw, clientIP)
	if errors.Is(err, ErrInvalidAPIKey) && strings.HasPrefix(raw, oauthAccessTokenPrefix) {
		return s.store.ValidateOAuthAccessToken(raw, clientIP)
	}
	return project, key, err
}
