package server

import (
	"errors"
	"testing"
	"time"
)

// RFC 7636 appendix B.
const (
	testPKCEVerifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	testPKCEChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	testRedirectURI   = "http://127.0.0.1:53211/callback"
)

func newNativeClientOAuthTestStore(t *testing.T) (*GormStore, AdminUser) {
	t.Helper()
	store := NewMemoryStore()
	if err := SeedDemoData(store); err != nil {
		t.Fatal(err)
	}
	user, err := store.CreateAdminUser(AdminUser{Username: "native-client-user", Email: "native-client-user@example.com", Role: "user", Status: StatusActive}, "password-123")
	if err != nil {
		t.Fatal(err)
	}
	return store, user
}

func approvedOAuthCode(t *testing.T, store *GormStore, user AdminUser, projectID string, code string) oauthAuthorizationRequest {
	t.Helper()
	request, err := store.SaveOAuthAuthorizationRequest(oauthAuthorizationRequest{
		ClientID:      "eduwork-desktop",
		RedirectURI:   testRedirectURI,
		State:         "client-state",
		CodeChallenge: testPKCEChallenge,
	}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	approved, ok, err := store.ApproveOAuthAuthorizationRequest(request.ID, user.ID, projectID, code)
	if err != nil || !ok {
		t.Fatalf("approve request: ok=%v err=%v", ok, err)
	}
	return approved
}

func signedInOAuthTokens(t *testing.T, store *GormStore, user AdminUser, projectID string) oauthTokenSet {
	t.Helper()
	code := NewID("code")
	approvedOAuthCode(t, store, user, projectID, code)
	request, err := store.ConsumeOAuthAuthorizationCode(code, "eduwork-desktop", testRedirectURI, testPKCEVerifier)
	if err != nil {
		t.Fatal(err)
	}
	_, tokens, err := store.CreateOAuthGrant(request, "EduWork (browser sign-in)")
	if err != nil {
		t.Fatal(err)
	}
	return tokens
}

func requireInvalidAccessToken(t *testing.T, store *GormStore, token string) {
	t.Helper()
	if _, _, err := store.ValidateOAuthAccessToken(token, "127.0.0.1"); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("access token error = %v, want %v", err, ErrInvalidAPIKey)
	}
}

func TestNativeClientOAuthGrantIssuesKeyBackedTokens(t *testing.T) {
	store, user := newNativeClientOAuthTestStore(t)
	tokens := signedInOAuthTokens(t, store, user, defaultProjectID)

	if tokens.ExpiresIn != int64(oauthAccessTokenTTL/time.Second) {
		t.Fatalf("expires_in = %d", tokens.ExpiresIn)
	}
	project, key, err := store.ValidateOAuthAccessToken(tokens.AccessToken, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if project.ID != defaultProjectID || key.OwnerUserID != user.ID || key.Name != "EduWork (browser sign-in)" || key.Metadata["oauth_client_id"] != "eduwork-desktop" {
		t.Fatalf("unexpected project %q or key %+v", project.ID, key)
	}
	if key.KeyHash != "" {
		t.Fatal("validated key must not expose its hash")
	}
	if _, _, err := store.ValidateAPIKey(tokens.AccessToken, "127.0.0.1"); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("access token accepted as API key: %v", err)
	}
	if _, _, err := store.ValidateAPIKey(signInKeyHashPrefix+key.Metadata["oauth_grant_id"], "127.0.0.1"); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("sign-in key sentinel accepted as API key: %v", err)
	}
}

func TestNativeClientOAuthRefreshRotationDetectsReuse(t *testing.T) {
	store, user := newNativeClientOAuthTestStore(t)
	first := signedInOAuthTokens(t, store, user, defaultProjectID)

	rotate := func(refresh string) oauthTokenSet {
		t.Helper()
		grant, err := store.OAuthGrantForRefresh(refresh)
		if err != nil {
			t.Fatal(err)
		}
		next, err := store.RotateOAuthRefreshToken(refresh, grant.ID)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	second := rotate(first.RefreshToken)
	third := rotate(second.RefreshToken)
	for _, token := range []string{first.AccessToken, second.AccessToken, third.AccessToken} {
		if _, _, err := store.ValidateOAuthAccessToken(token, "127.0.0.1"); err != nil {
			t.Fatalf("unexpired access token rejected after rotation: %v", err)
		}
	}
	_, key, _ := store.ValidateOAuthAccessToken(third.AccessToken, "127.0.0.1")

	requireOAuthReplay(t, func() error {
		_, err := store.OAuthGrantForRefresh(first.RefreshToken)
		return err
	}, "refresh_token_reuse")
	requireInvalidAccessToken(t, store, third.AccessToken)
	if _, err := store.OAuthGrantForRefresh(third.RefreshToken); !errors.Is(err, errOAuthInvalidGrant) {
		t.Fatalf("latest refresh token survived reuse: %v", err)
	}
	stored, ok := store.GetAPIKey(key.ID)
	if !ok || stored.Status != StatusRevoked || stored.GraceUntil != nil {
		t.Fatalf("sign-in key after reuse = %+v", stored)
	}
}

// Two refreshes with one token can both pass OAuthGrantForRefresh before
// either rotates; the one that rotates second is a replay.
func TestNativeClientOAuthConcurrentRefreshRevokesGrant(t *testing.T) {
	store, user := newNativeClientOAuthTestStore(t)
	tokens := signedInOAuthTokens(t, store, user, defaultProjectID)
	grant, err := store.OAuthGrantForRefresh(tokens.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.OAuthGrantForRefresh(tokens.RefreshToken); err != nil {
		t.Fatal(err)
	}
	winner, err := store.RotateOAuthRefreshToken(tokens.RefreshToken, grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	requireOAuthReplay(t, func() error {
		_, err := store.RotateOAuthRefreshToken(tokens.RefreshToken, grant.ID)
		return err
	}, "refresh_token_reuse")
	requireInvalidAccessToken(t, store, winner.AccessToken)
	if _, err := store.OAuthGrantForRefresh(winner.RefreshToken); !errors.Is(err, errOAuthInvalidGrant) {
		t.Fatalf("winning refresh token survived the replay: %v", err)
	}
}

func TestNativeClientOAuthRefreshNeedsUsableSignInKey(t *testing.T) {
	past := time.Now().Add(-time.Minute)
	for name, change := range map[string]map[string]any{
		"disabled": {"status": StatusDisabled},
		"revoked":  {"status": StatusRevoked},
		"expired":  {"expires_at": past},
	} {
		t.Run(name, func(t *testing.T) {
			store, user := newNativeClientOAuthTestStore(t)
			tokens := signedInOAuthTokens(t, store, user, defaultProjectID)
			grant, err := store.OAuthGrantForRefresh(tokens.RefreshToken)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.db.Model(&APIKey{}).Where("id = ?", grant.APIKeyID).Updates(change).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := store.RotateOAuthRefreshToken(tokens.RefreshToken, grant.ID); !errors.Is(err, errOAuthInvalidGrant) {
				t.Fatalf("rotation error = %v", err)
			}
			if _, err := store.OAuthGrantForRefresh(tokens.RefreshToken); !errors.Is(err, errOAuthInvalidGrant) {
				t.Fatalf("refresh lookup error = %v", err)
			}
		})
	}
}

func requireOAuthReplay(t *testing.T, call func() error, reason string) {
	t.Helper()
	var replay oauthReplayError
	if err := call(); !errors.As(err, &replay) || !errors.Is(err, errOAuthInvalidGrant) || replay.reason != reason || replay.grant.RevokedAt == 0 {
		t.Fatalf("replay error = %v (%+v), want reason %q with a revoked grant", err, replay, reason)
	}
}

func TestNativeClientOAuthCodeChecksAndReplay(t *testing.T) {
	store, user := newNativeClientOAuthTestStore(t)
	approvedOAuthCode(t, store, user, defaultProjectID, "authorization-code")

	for name, attempt := range map[string][3]string{
		"wrong verifier": {"eduwork-desktop", testRedirectURI, "wrong-verifier-wrong-verifier-wrong-verifier-0"},
		"wrong client":   {"other-client", testRedirectURI, testPKCEVerifier},
		"wrong redirect": {"eduwork-desktop", "http://127.0.0.1:53212/callback", testPKCEVerifier},
	} {
		if _, err := store.ConsumeOAuthAuthorizationCode("authorization-code", attempt[0], attempt[1], attempt[2]); !errors.Is(err, errOAuthInvalidGrant) {
			t.Fatalf("%s: error = %v", name, err)
		}
	}
	request, err := store.ConsumeOAuthAuthorizationCode("authorization-code", "eduwork-desktop", testRedirectURI, testPKCEVerifier)
	if err != nil {
		t.Fatalf("failed attempts must not redeem the code: %v", err)
	}
	_, tokens, err := store.CreateOAuthGrant(request, "EduWork (browser sign-in)")
	if err != nil {
		t.Fatal(err)
	}
	replay := func() error {
		_, err := store.ConsumeOAuthAuthorizationCode("authorization-code", "eduwork-desktop", testRedirectURI, testPKCEVerifier)
		return err
	}
	requireOAuthReplay(t, replay, "authorization_code_reuse")
	requireInvalidAccessToken(t, store, tokens.AccessToken)
	var again oauthReplayError
	if err := replay(); !errors.Is(err, errOAuthInvalidGrant) || errors.As(err, &again) {
		t.Fatalf("a replay after the grant ended must not revoke it again: %v", err)
	}
}

func TestNativeClientOAuthRequestIsDecidedOnce(t *testing.T) {
	store, user := newNativeClientOAuthTestStore(t)
	request := approvedOAuthCode(t, store, user, defaultProjectID, "authorization-code")
	if _, ok, err := store.PendingOAuthAuthorizationRequest(request.ID); ok || err != nil {
		t.Fatalf("approved request still pending: ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.ApproveOAuthAuthorizationRequest(request.ID, user.ID, defaultProjectID, "another-code"); ok || err != nil {
		t.Fatalf("second approval: ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.DenyOAuthAuthorizationRequest(request.ID); ok || err != nil {
		t.Fatalf("deny after approval: ok=%v err=%v", ok, err)
	}

	pending, err := store.SaveOAuthAuthorizationRequest(oauthAuthorizationRequest{ClientID: "eduwork-desktop", RedirectURI: testRedirectURI, State: "s", CodeChallenge: testPKCEChallenge}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	denied, ok, err := store.DenyOAuthAuthorizationRequest(pending.ID)
	if err != nil || !ok || denied.State != "s" {
		t.Fatalf("deny: ok=%v err=%v request=%+v", ok, err, denied)
	}
	if _, ok, _ := store.ApproveOAuthAuthorizationRequest(pending.ID, user.ID, defaultProjectID, "late-code"); ok {
		t.Fatal("denied request was approved")
	}
}

func TestNativeClientOAuthRevocationEndsGrant(t *testing.T) {
	store, user := newNativeClientOAuthTestStore(t)
	tokens := signedInOAuthTokens(t, store, user, defaultProjectID)
	_, key, err := store.ValidateOAuthAccessToken(tokens.AccessToken, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if grant, err := store.RevokeOAuthToken("tha_unknown", "eduwork-desktop"); grant.ID != "" || err != nil {
		t.Fatalf("unknown token revocation: grant=%+v err=%v", grant, err)
	}
	if _, err := store.RevokeOAuthToken(tokens.RefreshToken, "other-client"); !errors.Is(err, errOAuthInvalidGrant) {
		t.Fatalf("revocation by another client: %v", err)
	}
	if _, _, err := store.ValidateOAuthAccessToken(tokens.AccessToken, "127.0.0.1"); err != nil {
		t.Fatalf("another client's revocation ended the grant: %v", err)
	}
	grant, err := store.RevokeOAuthToken(tokens.RefreshToken, "eduwork-desktop")
	if err != nil || grant.APIKeyID != key.ID || grant.RevokedAt == 0 {
		t.Fatalf("revocation: grant=%+v err=%v", grant, err)
	}
	requireInvalidAccessToken(t, store, tokens.AccessToken)
	if _, err := store.OAuthGrantForRefresh(tokens.RefreshToken); !errors.Is(err, errOAuthInvalidGrant) {
		t.Fatalf("refresh after revocation: %v", err)
	}
	stored, _ := store.GetAPIKey(key.ID)
	if stored.Status != StatusRevoked || stored.GraceUntil != nil {
		t.Fatalf("sign-in key after revocation = %+v", stored)
	}
}

func TestSignInKeyCannotRotateAndDeletionSignsOut(t *testing.T) {
	store, user := newNativeClientOAuthTestStore(t)
	tokens := signedInOAuthTokens(t, store, user, defaultProjectID)
	_, key, err := store.ValidateOAuthAccessToken(tokens.AccessToken, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.RotateAPIKey(key.ID, nil); AsHTTPError(err).Code != "sign_in_key_rotation_unsupported" {
		t.Fatalf("rotation error = %v", err)
	}
	if err := store.DeleteAPIKey(key.ID); err != nil {
		t.Fatal(err)
	}
	requireInvalidAccessToken(t, store, tokens.AccessToken)
	if _, err := store.OAuthGrantForRefresh(tokens.RefreshToken); !errors.Is(err, errOAuthInvalidGrant) {
		t.Fatalf("refresh after key deletion: %v", err)
	}
}

func TestNativeClientOAuthAccessTokenExpires(t *testing.T) {
	store, user := newNativeClientOAuthTestStore(t)
	tokens := signedInOAuthTokens(t, store, user, defaultProjectID)
	if err := store.db.Model(&oauthGrantToken{}).Where("token_hash = ?", HashSecret(tokens.AccessToken)).Update("expires_at", time.Now().Unix()).Error; err != nil {
		t.Fatal(err)
	}
	requireInvalidAccessToken(t, store, tokens.AccessToken)
}

func TestNativeClientOAuthIssuingTokensDeletesExpiredOnes(t *testing.T) {
	store, user := newNativeClientOAuthTestStore(t)
	first := signedInOAuthTokens(t, store, user, defaultProjectID)
	expired := HashSecret(first.AccessToken)
	if err := store.db.Model(&oauthGrantToken{}).Where("token_hash = ?", expired).Update("expires_at", time.Now().Unix()-1).Error; err != nil {
		t.Fatal(err)
	}
	grant, err := store.OAuthGrantForRefresh(first.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RotateOAuthRefreshToken(first.RefreshToken, grant.ID); err != nil {
		t.Fatal(err)
	}
	var remaining int64
	if err := store.db.Model(&oauthGrantToken{}).Where("token_hash = ?", expired).Count(&remaining).Error; err != nil || remaining != 0 {
		t.Fatalf("expired access token rows=%d err=%v", remaining, err)
	}
}

func TestNativeClientOAuthRequestsAreRateLimitedPerClientScope(t *testing.T) {
	store, _ := newNativeClientOAuthTestStore(t)
	request := oauthAuthorizationRequest{ClientID: "eduwork-desktop", RedirectURI: testRedirectURI, State: "s", CodeChallenge: testPKCEChallenge}
	for i := 0; i < oauthRequestsPerClientScope; i++ {
		if _, err := store.SaveOAuthAuthorizationRequest(request, "198.51.100.7"); err != nil {
			t.Fatal(err)
		}
	}
	_, err := store.SaveOAuthAuthorizationRequest(request, "198.51.100.8")
	if httpErr := AsHTTPError(err); httpErr == nil || httpErr.Status != 429 || httpErr.Headers["Retry-After"] == "" {
		t.Fatalf("over-limit error = %v", err)
	}
	if _, err := store.SaveOAuthAuthorizationRequest(request, "203.0.113.7"); err != nil {
		t.Fatalf("another client scope was limited: %v", err)
	}
}
