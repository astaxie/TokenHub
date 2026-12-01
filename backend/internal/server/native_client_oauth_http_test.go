package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testOAuthIssuer = "https://gateway.example/tokenhub-api"

type nativeClientOAuthFixture struct {
	t       *testing.T
	store   *GormStore
	handler http.Handler
	user    AdminUser
	session string
}

func newNativeClientOAuthFixture(t *testing.T) *nativeClientOAuthFixture {
	t.Helper()
	store, user := newNativeClientOAuthTestStore(t)
	if _, err := store.CreateNativeClient(AdminResource{ID: "eduwork-desktop", Name: "EduWork", Fields: map[string]any{nativeClientRedirectURIField: "http://127.0.0.1/callback"}}); err != nil {
		t.Fatal(err)
	}
	return &nativeClientOAuthFixture{
		t:       t,
		store:   store,
		handler: NewWithConfig(store, Config{PublicBaseURL: testOAuthIssuer}).Handler(),
		user:    user,
		session: newAdminSessionToken(t, store, user.ID),
	}
}

func newAdminSessionToken(t *testing.T, store *GormStore, userID string) string {
	t.Helper()
	_, session, err := store.CreateAdminSession(userID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return session.Token
}

func (f *nativeClientOAuthFixture) do(method string, target string, body string, header map[string]string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for name, value := range header {
		req.Header.Set(name, value)
	}
	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, req)
	return rr
}

func (f *nativeClientOAuthFixture) form(target string, values url.Values) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do(http.MethodPost, target, values.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
}

func (f *nativeClientOAuthFixture) console(method string, target string, body string, session string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do(method, target, body, map[string]string{"Authorization": "Bearer " + session, "Content-Type": "application/json"})
}

func authorizeQuery(overrides map[string]string) string {
	values := url.Values{
		"response_type":         {"code"},
		"client_id":             {"eduwork-desktop"},
		"redirect_uri":          {testRedirectURI},
		"state":                 {"client-state"},
		"code_challenge":        {testPKCEChallenge},
		"code_challenge_method": {"S256"},
	}
	for key, value := range overrides {
		if value == "" {
			values.Del(key)
		} else {
			values.Set(key, value)
		}
	}
	return oauthAuthorizePath + "?" + values.Encode()
}

// startSignIn follows the authorization endpoint to the consent page and
// returns the pending request ID.
func (f *nativeClientOAuthFixture) startSignIn() string {
	f.t.Helper()
	rr := f.do(http.MethodGet, authorizeQuery(nil), "", nil)
	if rr.Code != http.StatusFound {
		f.t.Fatalf("authorize status=%d body=%s", rr.Code, rr.Body.String())
	}
	location, err := url.Parse(rr.Header().Get("Location"))
	if err != nil || location.Host != "gateway.example" || location.Path != oauthConsentPage {
		f.t.Fatalf("authorize redirected to %q", rr.Header().Get("Location"))
	}
	return location.Query().Get("request")
}

func (f *nativeClientOAuthFixture) approve(requestID string, session string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.console(http.MethodPost, "/api/admin/oauth/authorizations/"+requestID+"/approve", "{}", session)
}

func clientRedirect(t *testing.T, rr *httptest.ResponseRecorder) url.Values {
	t.Helper()
	var body struct {
		RedirectURL string `json:"redirect_url"`
	}
	if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &body) != nil {
		t.Fatalf("consent status=%d body=%s", rr.Code, rr.Body.String())
	}
	target, err := url.Parse(body.RedirectURL)
	if err != nil || target.Host != "127.0.0.1:53211" || target.Path != "/callback" {
		t.Fatalf("redirect_url=%q", body.RedirectURL)
	}
	query := target.Query()
	if query.Get("state") != "client-state" || query.Get("iss") != testOAuthIssuer {
		t.Fatalf("authorization response lacks state or iss: %s", target.RawQuery)
	}
	return query
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	Error        string `json:"error"`
}

func decodeTokenResponse(t *testing.T, rr *httptest.ResponseRecorder) tokenResponse {
	t.Helper()
	var body tokenResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("token response %d: %s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("token endpoint responses must not be cached")
	}
	return body
}

func (f *nativeClientOAuthFixture) signIn() tokenResponse {
	f.t.Helper()
	code := clientRedirect(f.t, f.approve(f.startSignIn(), f.session)).Get("code")
	rr := f.form(oauthTokenPath, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {"eduwork-desktop"},
		"redirect_uri":  {testRedirectURI},
		"code_verifier": {testPKCEVerifier},
	})
	tokens := decodeTokenResponse(f.t, rr)
	if rr.Code != http.StatusOK || tokens.TokenType != "Bearer" || tokens.ExpiresIn != 3600 || tokens.AccessToken == "" || tokens.RefreshToken == "" {
		f.t.Fatalf("code exchange status=%d body=%s", rr.Code, rr.Body.String())
	}
	return tokens
}

func (f *nativeClientOAuthFixture) refresh(refreshToken string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.form(oauthTokenPath, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
}

func (f *nativeClientOAuthFixture) models(header string, credential string) int {
	f.t.Helper()
	value := credential
	if header == "Authorization" {
		value = "Bearer " + credential
	}
	return f.do(http.MethodGet, "/v1/models", "", map[string]string{header: value}).Code
}

func TestNativeClientOAuthMetadataFollowsRFC8414(t *testing.T) {
	f := newNativeClientOAuthFixture(t)
	for _, path := range []string{oauthMetadataPath + "/tokenhub-api", oauthMetadataPath} {
		rr := f.do(http.MethodGet, path, "", nil)
		var metadata map[string]any
		if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &metadata) != nil {
			t.Fatalf("%s status=%d body=%s", path, rr.Code, rr.Body.String())
		}
		if metadata["issuer"] != testOAuthIssuer || metadata["token_endpoint"] != testOAuthIssuer+oauthTokenPath ||
			metadata["authorization_response_iss_parameter_supported"] != true {
			t.Fatalf("%s metadata=%v", path, metadata)
		}
	}
	if rr := f.do(http.MethodGet, oauthMetadataPath+"/another-path", "", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("foreign issuer path status=%d", rr.Code)
	}

	for _, publicBaseURL := range []string{"http://gateway.example", testOAuthIssuer + "?tenant=one", testOAuthIssuer + "?"} {
		rr := httptest.NewRecorder()
		NewWithConfig(f.store, Config{PublicBaseURL: publicBaseURL}).Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, oauthMetadataPath, nil))
		if rr.Code != http.StatusInternalServerError || !strings.Contains(rr.Body.String(), "invalid_public_base_url") {
			t.Fatalf("issuer %q status=%d body=%s", publicBaseURL, rr.Code, rr.Body.String())
		}
	}
}

func auditEvent(store *GormStore, action string, resourceID string) (AuditEvent, bool) {
	for _, event := range store.ListAuditEvents() {
		if event.Action == action && event.ResourceType == "api_key" && event.ResourceID == resourceID {
			return event, true
		}
	}
	return AuditEvent{}, false
}

func TestNativeClientOAuthSignInRefreshAndRevoke(t *testing.T) {
	f := newNativeClientOAuthFixture(t)
	consent := f.console(http.MethodGet, "/api/admin/oauth/authorizations/"+f.startSignIn(), "", f.session)
	if consent.Code != http.StatusOK || !strings.Contains(consent.Body.String(), `"client_name":"EduWork"`) ||
		!strings.Contains(consent.Body.String(), `"redirect_port":"53211"`) || !strings.Contains(consent.Body.String(), `"project_selectable":false`) {
		t.Fatalf("consent details status=%d body=%s", consent.Code, consent.Body.String())
	}

	first := f.signIn()
	_, key, err := f.store.ValidateOAuthAccessToken(first.AccessToken, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if event, ok := auditEvent(f.store, "create", key.ID); !ok || event.ActorUserID != f.user.ID {
		t.Fatalf("sign-in key creation audit = %+v", event)
	}
	for _, header := range []string{"Authorization", "x-api-key"} {
		if code := f.models(header, first.AccessToken); code != http.StatusOK {
			t.Fatalf("/v1/models with access token in %s status=%d", header, code)
		}
	}
	rr := f.refresh(first.RefreshToken)
	second := decodeTokenResponse(t, rr)
	if rr.Code != http.StatusOK || second.RefreshToken == first.RefreshToken {
		t.Fatalf("refresh status=%d body=%s", rr.Code, rr.Body.String())
	}
	if code := f.models("Authorization", first.AccessToken); code != http.StatusOK {
		t.Fatalf("earlier access token rejected before expiry: %d", code)
	}
	if rr := f.form(oauthRevokePath, url.Values{"token": {second.RefreshToken}}); rr.Code != http.StatusBadRequest || decodeTokenResponse(t, rr).Error != "invalid_request" {
		t.Fatalf("revoke without client_id status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr := f.form(oauthRevokePath, url.Values{"token": {second.RefreshToken}, "client_id": {"another-client"}}); rr.Code != http.StatusBadRequest || decodeTokenResponse(t, rr).Error != "invalid_grant" {
		t.Fatalf("revoke by another client status=%d body=%s", rr.Code, rr.Body.String())
	}
	if code := f.models("Authorization", second.AccessToken); code != http.StatusOK {
		t.Fatalf("access token after a refused revocation status=%d", code)
	}
	if rr := f.form(oauthRevokePath, url.Values{"token": {second.RefreshToken}, "client_id": {"eduwork-desktop"}}); rr.Code != http.StatusOK {
		t.Fatalf("revoke status=%d", rr.Code)
	}
	if code := f.models("Authorization", second.AccessToken); code != http.StatusUnauthorized {
		t.Fatalf("access token after revocation status=%d", code)
	}
	if event, ok := auditEvent(f.store, "revoke", key.ID); !ok || event.ActorUserID != f.user.ID || event.Message != "client_revocation" {
		t.Fatalf("revocation audit = %+v", event)
	}
	if rr := f.refresh(second.RefreshToken); decodeTokenResponse(t, rr).Error != "invalid_grant" {
		t.Fatalf("refresh after revocation: %s", rr.Body.String())
	}
}

func TestNativeClientOAuthAuthorizeErrors(t *testing.T) {
	f := newNativeClientOAuthFixture(t)
	for name, overrides := range map[string]map[string]string{
		"unknown client":       {"client_id": "unknown"},
		"foreign redirect":     {"redirect_uri": "https://attacker.example/callback"},
		"different path":       {"redirect_uri": "http://127.0.0.1:53211/other"},
		"missing redirect uri": {"redirect_uri": ""},
	} {
		rr := f.do(http.MethodGet, authorizeQuery(overrides), "", nil)
		if rr.Code != http.StatusBadRequest || rr.Header().Get("Location") != "" {
			t.Fatalf("%s: status=%d location=%q", name, rr.Code, rr.Header().Get("Location"))
		}
	}
	for name, testCase := range map[string]struct {
		overrides map[string]string
		error     string
	}{
		"plain pkce":        {map[string]string{"code_challenge_method": "plain"}, "invalid_request"},
		"missing challenge": {map[string]string{"code_challenge": ""}, "invalid_request"},
		"token flow":        {map[string]string{"response_type": "token"}, "unsupported_response_type"},
		"scope":             {map[string]string{"scope": "openid"}, "invalid_scope"},
	} {
		rr := f.do(http.MethodGet, authorizeQuery(testCase.overrides), "", nil)
		location, _ := url.Parse(rr.Header().Get("Location"))
		if rr.Code != http.StatusFound || location == nil || location.Host != "127.0.0.1:53211" {
			t.Fatalf("%s: status=%d location=%q", name, rr.Code, rr.Header().Get("Location"))
		}
		query := location.Query()
		if query.Get("error") != testCase.error || query.Get("state") != "client-state" || query.Get("iss") != testOAuthIssuer {
			t.Fatalf("%s: redirect query %s", name, location.RawQuery)
		}
	}
}

func TestNativeClientOAuthDenyRedirectsWithAccessDenied(t *testing.T) {
	f := newNativeClientOAuthFixture(t)
	requestID := f.startSignIn()
	query := clientRedirect(t, f.console(http.MethodPost, "/api/admin/oauth/authorizations/"+requestID+"/deny", "", f.session))
	if query.Get("error") != "access_denied" || query.Get("code") != "" {
		t.Fatalf("deny redirect query %v", query)
	}
	if rr := f.approve(requestID, f.session); rr.Code != http.StatusNotFound {
		t.Fatalf("approve after deny status=%d", rr.Code)
	}
}

func TestNativeClientOAuthApprovalFlowBlocksSignInWithoutApprovalRequest(t *testing.T) {
	f := newNativeClientOAuthFixture(t)
	f.store.CreateResource("approval-flows", AdminResource{Name: "Key approval", Status: StatusActive, Fields: map[string]any{"trigger": "api_key_create"}})
	before := len(f.store.ListApprovalRequests())
	rr := f.approve(f.startSignIn(), f.session)
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "api_key_approval_required") {
		t.Fatalf("approve status=%d body=%s", rr.Code, rr.Body.String())
	}
	if after := len(f.store.ListApprovalRequests()); after != before {
		t.Fatalf("browser sign-in created %d approval requests", after-before)
	}
}

func TestNativeClientOAuthRefreshRechecksUserAndClient(t *testing.T) {
	for name, revoke := range map[string]func(*nativeClientOAuthFixture){
		"disabled user": func(f *nativeClientOAuthFixture) {
			if _, err := f.store.UpdateAdminUser(f.user.ID, AdminUser{Status: StatusDisabled}, ""); err != nil {
				t.Fatal(err)
			}
		},
		"disabled client": func(f *nativeClientOAuthFixture) {
			if _, err := f.store.UpdateResource(nativeClientResourceKind, "eduwork-desktop", AdminResource{Status: StatusDisabled}); err != nil {
				t.Fatal(err)
			}
		},
		"approval flow added": func(f *nativeClientOAuthFixture) {
			f.store.CreateResource("approval-flows", AdminResource{Name: "Key approval", Status: StatusActive, Fields: map[string]any{"trigger": "api_key_create"}})
		},
		// The console now issues this user's personal keys in the new
		// project, so it would no longer create one in the default project.
		"joined a project": func(f *nativeClientOAuthFixture) {
			project := f.store.CreateProject(Project{Name: "Joined Project", Status: StatusActive})
			f.store.CreateResource("project-members", AdminResource{Name: "Developer", Status: StatusActive, Fields: map[string]any{
				"project_id": project.ID, "user_id": f.user.ID, "role": "developer",
			}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newNativeClientOAuthFixture(t)
			tokens := f.signIn()
			revoke(f)
			rr := f.refresh(tokens.RefreshToken)
			if rr.Code != http.StatusBadRequest || decodeTokenResponse(t, rr).Error != "invalid_grant" {
				t.Fatalf("refresh status=%d body=%s", rr.Code, rr.Body.String())
			}
		})
	}
}

func TestNativeClientOAuthTokenErrors(t *testing.T) {
	f := newNativeClientOAuthFixture(t)
	for name, testCase := range map[string]struct {
		values url.Values
		status int
		error  string
	}{
		"missing grant type": {url.Values{}, http.StatusBadRequest, "invalid_request"},
		"password grant":     {url.Values{"grant_type": {"password"}}, http.StatusBadRequest, "unsupported_grant_type"},
		"unknown client":     {url.Values{"grant_type": {"authorization_code"}, "client_id": {"unknown"}, "code": {"x"}}, http.StatusUnauthorized, "invalid_client"},
		"unknown code":       {url.Values{"grant_type": {"authorization_code"}, "client_id": {"eduwork-desktop"}, "code": {"x"}, "redirect_uri": {testRedirectURI}, "code_verifier": {testPKCEVerifier}}, http.StatusBadRequest, "invalid_grant"},
		"unknown refresh":    {url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"thr_unknown"}}, http.StatusBadRequest, "invalid_grant"},
		"refresh scope":      {url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"thr_unknown"}, "scope": {"models"}}, http.StatusBadRequest, "invalid_scope"},
	} {
		rr := f.form(oauthTokenPath, testCase.values)
		if rr.Code != testCase.status || decodeTokenResponse(t, rr).Error != testCase.error {
			t.Fatalf("%s: status=%d body=%s", name, rr.Code, rr.Body.String())
		}
	}
	tokens := f.signIn()
	rr := f.form(oauthTokenPath, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tokens.RefreshToken}, "client_id": {"another-client"}})
	if rr.Code != http.StatusBadRequest || decodeTokenResponse(t, rr).Error != "invalid_grant" {
		t.Fatalf("refresh by another client status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestNativeClientOAuthReplayRevocationIsAudited(t *testing.T) {
	f := newNativeClientOAuthFixture(t)
	first := f.signIn()
	_, key, err := f.store.ValidateOAuthAccessToken(first.AccessToken, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	second := decodeTokenResponse(t, f.refresh(first.RefreshToken))
	if rr := f.refresh(first.RefreshToken); rr.Code != http.StatusBadRequest || decodeTokenResponse(t, rr).Error != "invalid_grant" {
		t.Fatalf("replayed refresh status=%d body=%s", rr.Code, rr.Body.String())
	}
	if code := f.models("Authorization", second.AccessToken); code != http.StatusUnauthorized {
		t.Fatalf("access token after replay status=%d", code)
	}
	event, ok := auditEvent(f.store, "revoke", key.ID)
	if !ok || event.ActorUserID != "system" || event.Message != "refresh_token_reuse" || !strings.Contains(event.AfterSnapshot, key.Metadata["oauth_grant_id"]) {
		t.Fatalf("replay audit = %+v", event)
	}
	for _, secret := range []string{first.RefreshToken, second.RefreshToken, second.AccessToken} {
		if strings.Contains(event.AfterSnapshot, secret) {
			t.Fatal("audit snapshot contains a token")
		}
	}
}

func TestNativeClientOAuthCredentialsStaySeparateFromConsoleSessions(t *testing.T) {
	f := newNativeClientOAuthFixture(t)
	tokens := f.signIn()
	if rr := f.console(http.MethodGet, "/api/admin/auth/me", "", tokens.AccessToken); rr.Code != http.StatusUnauthorized {
		t.Fatalf("access token reached the console: %d", rr.Code)
	}
	if code := f.models("Authorization", f.session); code != http.StatusUnauthorized {
		t.Fatalf("console session reached /v1: %d", code)
	}
}

func TestNativeClientRegistrationIsPlatformAdminOnly(t *testing.T) {
	f := newNativeClientOAuthFixture(t)
	roles := map[string]string{}
	for _, role := range []string{"admin", "security_admin", "team_leader", "user"} {
		user, err := f.store.CreateAdminUser(AdminUser{Username: "role-" + role, Email: role + "@example.com", Role: role, Status: StatusActive}, "password-123")
		if err != nil {
			t.Fatal(err)
		}
		roles[role] = newAdminSessionToken(t, f.store, user.ID)
	}
	const collection = "/api/admin/resources/native-clients"
	for _, role := range []string{"security_admin", "team_leader", "user"} {
		for method, path := range map[string]string{http.MethodGet: collection, http.MethodPost: collection, http.MethodPatch: collection + "/eduwork-desktop", http.MethodDelete: collection + "/eduwork-desktop"} {
			if rr := f.console(method, path, `{"name":"x"}`, roles[role]); rr.Code != http.StatusForbidden {
				t.Fatalf("%s %s %s status=%d", role, method, path, rr.Code)
			}
		}
	}
	admin := roles["admin"]
	if rr := f.console(http.MethodGet, collection, "", admin); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "eduwork-desktop") {
		t.Fatalf("admin list status=%d body=%s", rr.Code, rr.Body.String())
	}
	for name, testCase := range map[string]struct {
		body   string
		status int
	}{
		"duplicate client id": {`{"id":"eduwork-desktop","name":"Copy","fields":{"redirect_uri":"http://127.0.0.1/callback"}}`, http.StatusConflict},
		"remote redirect":     {`{"id":"remote","name":"Remote","fields":{"redirect_uri":"https://example.com/callback"}}`, http.StatusBadRequest},
		"redirect with query": {`{"id":"query","name":"Query","fields":{"redirect_uri":"http://127.0.0.1/callback?x=1"}}`, http.StatusBadRequest},
		"invalid client id":   {`{"id":"bad id","name":"Bad","fields":{"redirect_uri":"http://127.0.0.1/callback"}}`, http.StatusBadRequest},
		"generated client id": {`{"name":"Generated","fields":{"redirect_uri":"http://[::1]/callback"}}`, http.StatusCreated},
	} {
		if rr := f.console(http.MethodPost, collection, testCase.body, admin); rr.Code != testCase.status {
			t.Fatalf("%s: status=%d body=%s", name, rr.Code, rr.Body.String())
		}
	}
	client, _, _ := f.server().nativeClient("eduwork-desktop")
	if client.Name != "EduWork" {
		t.Fatalf("duplicate registration overwrote the client: %+v", client)
	}
}

func (f *nativeClientOAuthFixture) server() *Server {
	return NewWithConfig(f.store, Config{PublicBaseURL: testOAuthIssuer})
}

func TestNativeClientOAuthConsoleURLFollowsSetting(t *testing.T) {
	f := newNativeClientOAuthFixture(t)
	settings, err := f.server().findResource("settings", gatewaySettingsID)
	if err != nil {
		t.Fatal(err)
	}
	settings.Fields[consolePublicURLField] = "https://console.example/gateway/tokenhub/"
	if _, err := f.store.UpdateResource("settings", gatewaySettingsID, settings); err != nil {
		t.Fatal(err)
	}
	rr := f.do(http.MethodGet, authorizeQuery(nil), "", nil)
	if location := rr.Header().Get("Location"); !strings.HasPrefix(location, "https://console.example/gateway/tokenhub/authorize?request=oar_") {
		t.Fatalf("consent redirect=%q", location)
	}
	if err := validateConsolePublicURLSetting(map[string]any{consolePublicURLField: "https://console.example/?next=1"}); AsHTTPError(err).Code != "invalid_console_public_url" {
		t.Fatalf("console URL with query: %v", err)
	}
}
