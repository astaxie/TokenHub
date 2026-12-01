package server

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
	"tokenhub/backend/internal/dbschema"
)

// Native clients sign in through the browser (RFC 8252). Every approved grant
// is backed by a sign-in API key, so quotas, model access, usage attribution
// and audit treat it like any other key. Only hashes of codes and tokens are
// stored, and every issued token keeps its own row so that a used refresh
// token is recognized however many rotations later it is presented again
// (RFC 9700 section 4.14.2).

const (
	oauthAuthorizationRequestTTL = 10 * time.Minute
	oauthAuthorizationCodeTTL    = 2 * time.Minute
	oauthAccessTokenTTL          = time.Hour
	oauthRefreshTokenIdleTTL     = 30 * 24 * time.Hour
	oauthGrantLifetime           = 90 * 24 * time.Hour
	oauthRequestsPerClientScope  = 32
	oauthRequestsGlobal          = 4096
	oauthAccessTokenPrefix       = "tha_"
	oauthRefreshTokenPrefix      = "thr_"
	oauthTokenKindAccess         = "access"
	oauthTokenKindRefresh        = "refresh"
	// A sign-in key stores this prefix plus its grant ID in key_hash. No
	// SHA-256 hex digest can equal it, so no secret ever authenticates as the key.
	signInKeyHashPrefix = "oauth:"
)

const oauthTokenCleanupBatch = 500

var (
	errOAuthInvalidGrant = errors.New("invalid_grant")
	errSignInKeyRotation = NewHTTPError(http.StatusConflict, "sign_in_key_rotation_unsupported", "A browser sign-in key cannot be rotated; sign in again instead")
)

// oauthReplayError is the invalid_grant answer to an authorization code or
// refresh token presented again after use. It carries the grant that the
// replay revoked so the revocation can be audited.
type oauthReplayError struct {
	grant  oauthGrant
	reason string
}

func (oauthReplayError) Error() string        { return errOAuthInvalidGrant.Error() }
func (oauthReplayError) Is(target error) bool { return target == errOAuthInvalidGrant }

func nativeClientOAuthMigration() dbschema.Migration {
	return dbschema.Migration{Version: 21, Name: "add-native-client-oauth", Statements: []string{
		`CREATE TABLE IF NOT EXISTS oauth_authorization_requests (id text PRIMARY KEY, client_scope_hash text NOT NULL, client_id text NOT NULL, redirect_uri text NOT NULL, state text NOT NULL, code_challenge text NOT NULL, user_id text NOT NULL, project_id text NOT NULL, code_hash text NOT NULL, code_expires_at bigint NOT NULL, consumed_at bigint NOT NULL, grant_id text NOT NULL, expires_at bigint NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_authorization_requests_code ON oauth_authorization_requests (code_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_authorization_requests_scope_expiry ON oauth_authorization_requests (client_scope_hash, expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_authorization_requests_expiry ON oauth_authorization_requests (expires_at)`,
		`CREATE TABLE IF NOT EXISTS oauth_grants (id text PRIMARY KEY, client_id text NOT NULL, user_id text NOT NULL, project_id text NOT NULL, api_key_id text NOT NULL, created_at bigint NOT NULL, expires_at bigint NOT NULL, revoked_at bigint NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_grants_client ON oauth_grants (client_id)`,
		`CREATE TABLE IF NOT EXISTS oauth_grant_tokens (token_hash text PRIMARY KEY, grant_id text NOT NULL, kind text NOT NULL, expires_at bigint NOT NULL, used_at bigint NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_grant_tokens_grant ON oauth_grant_tokens (grant_id)`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_grant_tokens_expiry ON oauth_grant_tokens (expires_at)`,
	}, StatementBudget: 12}
}

type oauthAuthorizationRequest struct {
	ID              string `gorm:"primaryKey"`
	ClientScopeHash string
	ClientID        string
	RedirectURI     string
	State           string
	CodeChallenge   string
	UserID          string
	ProjectID       string
	CodeHash        string
	CodeExpiresAt   int64
	ConsumedAt      int64
	GrantID         string
	ExpiresAt       int64
}

func (oauthAuthorizationRequest) TableName() string { return "oauth_authorization_requests" }

type oauthGrant struct {
	ID        string `gorm:"primaryKey"`
	ClientID  string
	UserID    string
	ProjectID string
	APIKeyID  string
	CreatedAt int64 `gorm:"autoCreateTime:false"`
	ExpiresAt int64
	RevokedAt int64
}

func (oauthGrant) TableName() string { return "oauth_grants" }

type oauthGrantToken struct {
	TokenHash string `gorm:"primaryKey"`
	GrantID   string
	Kind      string
	ExpiresAt int64
	UsedAt    int64
}

func (oauthGrantToken) TableName() string { return "oauth_grant_tokens" }

type oauthTokenSet struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int64
}

// nativeClientOAuthStore is embedded in Store.
type nativeClientOAuthStore interface {
	SaveOAuthAuthorizationRequest(request oauthAuthorizationRequest, clientIP string) (oauthAuthorizationRequest, error)
	PendingOAuthAuthorizationRequest(id string) (oauthAuthorizationRequest, bool, error)
	ApproveOAuthAuthorizationRequest(id string, userID string, projectID string, code string) (oauthAuthorizationRequest, bool, error)
	DenyOAuthAuthorizationRequest(id string) (oauthAuthorizationRequest, bool, error)
	ConsumeOAuthAuthorizationCode(code string, clientID string, redirectURI string, codeVerifier string) (oauthAuthorizationRequest, error)
	CreateOAuthGrant(request oauthAuthorizationRequest, keyName string) (APIKey, oauthTokenSet, error)
	ValidateOAuthAccessToken(rawToken string, clientIP string) (Project, APIKey, error)
	OAuthGrantForRefresh(rawToken string) (oauthGrant, error)
	RotateOAuthRefreshToken(rawToken string, grantID string) (oauthTokenSet, error)
	RevokeOAuthToken(rawToken string, clientID string) (oauthGrant, error)
}

func isSignInKey(key APIKey) bool {
	return strings.HasPrefix(key.KeyHash, signInKeyHashPrefix)
}

func (s *GormStore) SaveOAuthAuthorizationRequest(request oauthAuthorizationRequest, clientIP string) (oauthAuthorizationRequest, error) {
	scopeHash, err := s.adminOAuthClientScopeHash(clientIP)
	if err != nil {
		return oauthAuthorizationRequest{}, err
	}
	id, err := randomHex(24)
	if err != nil {
		return oauthAuthorizationRequest{}, err
	}
	request.ID = "oar_" + id
	request.ClientScopeHash = scopeHash
	var admissionErr error
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.lockScopeForUpdate(tx, "oauth_authorization_request", "capacity"); err != nil {
			return err
		}
		databaseNow, err := s.databaseNow(tx)
		if err != nil {
			return err
		}
		now := databaseNow.Unix()
		if err := tx.Where("expires_at <= ?", now).Delete(&oauthAuthorizationRequest{}).Error; err != nil {
			return err
		}
		for _, check := range []struct {
			limit int64
			where string
			args  []any
		}{
			{oauthRequestsPerClientScope, "client_scope_hash = ? AND expires_at > ?", []any{scopeHash, now}},
			{oauthRequestsGlobal, "expires_at > ?", []any{now}},
		} {
			var count int64
			if err := tx.Model(&oauthAuthorizationRequest{}).Where(check.where, check.args...).Count(&count).Error; err != nil {
				return err
			}
			if count < check.limit {
				continue
			}
			var earliest int64
			if err := tx.Model(&oauthAuthorizationRequest{}).Where(check.where, check.args...).Select("expires_at").Order("expires_at ASC").Limit(1).Scan(&earliest).Error; err != nil {
				return err
			}
			admissionErr = adminOAuthFlowLimitError(databaseNow, time.Unix(earliest, 0))
			return nil
		}
		request.ExpiresAt = databaseNow.Add(oauthAuthorizationRequestTTL).Unix()
		return tx.Create(&request).Error
	})
	if err != nil {
		return oauthAuthorizationRequest{}, err
	}
	if admissionErr != nil {
		return oauthAuthorizationRequest{}, admissionErr
	}
	return request, nil
}

// PendingOAuthAuthorizationRequest returns a request that nobody has approved
// or denied yet.
func (s *GormStore) PendingOAuthAuthorizationRequest(id string) (oauthAuthorizationRequest, bool, error) {
	var request oauthAuthorizationRequest
	err := s.db.First(&request, "id = ? AND user_id = '' AND expires_at > ?", id, time.Now().Unix()).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return oauthAuthorizationRequest{}, false, nil
	}
	return request, err == nil, err
}

func (s *GormStore) ApproveOAuthAuthorizationRequest(id string, userID string, projectID string, code string) (oauthAuthorizationRequest, bool, error) {
	var request oauthAuthorizationRequest
	approved := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		databaseNow, err := s.databaseNow(tx)
		if err != nil {
			return err
		}
		result := tx.Model(&oauthAuthorizationRequest{}).
			Where("id = ? AND user_id = '' AND expires_at > ?", id, databaseNow.Unix()).
			Updates(map[string]any{
				"user_id":         userID,
				"project_id":      projectID,
				"code_hash":       HashSecret(code),
				"code_expires_at": databaseNow.Add(oauthAuthorizationCodeTTL).Unix(),
			})
		if result.Error != nil || result.RowsAffected != 1 {
			return result.Error
		}
		approved = true
		return tx.First(&request, "id = ?", id).Error
	})
	return request, approved, err
}

func (s *GormStore) DenyOAuthAuthorizationRequest(id string) (oauthAuthorizationRequest, bool, error) {
	var request oauthAuthorizationRequest
	denied := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		databaseNow, err := s.databaseNow(tx)
		if err != nil {
			return err
		}
		if err := tx.First(&request, "id = ? AND user_id = '' AND expires_at > ?", id, databaseNow.Unix()).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		result := tx.Where("id = ? AND user_id = ''", id).Delete(&oauthAuthorizationRequest{})
		denied = result.Error == nil && result.RowsAffected == 1
		return result.Error
	})
	return request, denied, err
}

// ConsumeOAuthAuthorizationCode redeems an authorization code once. A code that
// was already redeemed revokes the grant issued for it (RFC 6749 section 4.1.2).
// A wrong client, redirect URI or PKCE verifier leaves the code unredeemed.
func (s *GormStore) ConsumeOAuthAuthorizationCode(code string, clientID string, redirectURI string, codeVerifier string) (oauthAuthorizationRequest, error) {
	challenge, valid := adminOAuthCodeChallenge(codeVerifier)
	if strings.TrimSpace(code) == "" || !valid {
		return oauthAuthorizationRequest{}, errOAuthInvalidGrant
	}
	codeHash := HashSecret(code)
	var request oauthAuthorizationRequest
	redeemed, replayed := false, false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.lockScopeForUpdate(tx, "oauth_authorization_code", codeHash); err != nil {
			return err
		}
		databaseNow, err := s.databaseNow(tx)
		if err != nil {
			return err
		}
		if err := tx.First(&request, "code_hash = ?", codeHash).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if request.ConsumedAt != 0 {
			replayed = true
			return nil
		}
		if request.CodeExpiresAt <= databaseNow.Unix() || request.ClientID != clientID ||
			request.RedirectURI != redirectURI || request.CodeChallenge != challenge {
			return nil
		}
		result := tx.Model(&oauthAuthorizationRequest{}).
			Where("id = ? AND consumed_at = 0", request.ID).
			Update("consumed_at", databaseNow.Unix())
		redeemed = result.Error == nil && result.RowsAffected == 1
		return result.Error
	})
	if err != nil {
		return oauthAuthorizationRequest{}, err
	}
	if replayed {
		return oauthAuthorizationRequest{}, s.revokeReplayedOAuthGrant(request.GrantID, "authorization_code_reuse")
	}
	if !redeemed {
		return oauthAuthorizationRequest{}, errOAuthInvalidGrant
	}
	return request, nil
}

// CreateOAuthGrant issues the first token pair for a redeemed authorization
// request and creates the sign-in key that represents the grant.
func (s *GormStore) CreateOAuthGrant(request oauthAuthorizationRequest, keyName string) (APIKey, oauthTokenSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	mode, allowed, err := normalizeModelAccess("", nil)
	if err != nil {
		return APIKey{}, oauthTokenSet{}, err
	}
	grantID := NewID("grant")
	var key APIKey
	var tokens oauthTokenSet
	err = s.db.Transaction(func(tx *gorm.DB) error {
		databaseNow, err := s.databaseNow(tx)
		if err != nil {
			return err
		}
		if err := tx.First(&Project{}, "id = ?", request.ProjectID).Error; err != nil {
			return notFound(err, "project_not_found", "Project not found")
		}
		key = APIKey{
			ID:              NewID("key"),
			ProjectID:       request.ProjectID,
			OwnerUserID:     request.UserID,
			Name:            keyName,
			Group:           "default",
			KeyHash:         signInKeyHashPrefix + grantID,
			KeyPrefix:       "oauth",
			KeySuffix:       grantID[len(grantID)-4:],
			Allowed:         allowed,
			ModelAccessMode: mode,
			Status:          StatusActive,
			CreatedAt:       databaseNow,
			Metadata: map[string]string{
				"created_by":      request.UserID,
				"oauth_client_id": request.ClientID,
				"oauth_grant_id":  grantID,
			},
		}
		key.AllowedModels = AllowedModelSet(key.Allowed)
		if err := tx.Create(&key).Error; err != nil {
			return err
		}
		grant := oauthGrant{
			ID:        grantID,
			ClientID:  request.ClientID,
			UserID:    request.UserID,
			ProjectID: request.ProjectID,
			APIKeyID:  key.ID,
			CreatedAt: databaseNow.Unix(),
			ExpiresAt: databaseNow.Add(oauthGrantLifetime).Unix(),
		}
		if err := tx.Create(&grant).Error; err != nil {
			return err
		}
		if err := tx.Model(&oauthAuthorizationRequest{}).Where("id = ?", request.ID).Update("grant_id", grantID).Error; err != nil {
			return err
		}
		tokens, err = issueOAuthTokens(tx, grant, databaseNow)
		return err
	})
	if err != nil {
		return APIKey{}, oauthTokenSet{}, err
	}
	return publicKey(key), tokens, nil
}

func (s *GormStore) ValidateOAuthAccessToken(rawToken string, clientIP string) (Project, APIKey, error) {
	var key APIKey
	var project Project
	err := s.withReadSnapshot(func(tx *gorm.DB) error {
		now := time.Now().Unix()
		var token oauthGrantToken
		if err := tx.First(&token, "token_hash = ? AND kind = ?", HashSecret(rawToken), oauthTokenKindAccess).Error; err != nil || token.ExpiresAt <= now {
			return ErrInvalidAPIKey
		}
		var grant oauthGrant
		if err := tx.First(&grant, "id = ?", token.GrantID).Error; err != nil || grant.RevokedAt != 0 || grant.ExpiresAt <= now {
			return ErrInvalidAPIKey
		}
		if err := tx.First(&key, "id = ?", grant.APIKeyID).Error; err != nil {
			return ErrInvalidAPIKey
		}
		var err error
		project, err = usableAPIKeyProject(tx, &key, clientIP)
		return err
	})
	if err != nil {
		return Project{}, APIKey{}, err
	}
	return project, s.markAPIKeyUsed(key), nil
}

// OAuthGrantForRefresh returns the live grant a refresh token belongs to. A
// refresh token that was already used revokes its grant.
func (s *GormStore) OAuthGrantForRefresh(rawToken string) (oauthGrant, error) {
	var token oauthGrantToken
	if err := s.db.First(&token, "token_hash = ? AND kind = ?", HashSecret(rawToken), oauthTokenKindRefresh).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return oauthGrant{}, errOAuthInvalidGrant
		}
		return oauthGrant{}, err
	}
	if token.UsedAt != 0 {
		return oauthGrant{}, s.revokeReplayedOAuthGrant(token.GrantID, "refresh_token_reuse")
	}
	databaseNow, err := s.databaseNow(s.db)
	if err != nil {
		return oauthGrant{}, err
	}
	if token.ExpiresAt <= databaseNow.Unix() {
		return oauthGrant{}, errOAuthInvalidGrant
	}
	return liveOAuthGrant(s.db, token.GrantID, databaseNow)
}

// RotateOAuthRefreshToken marks the refresh token used and issues a new pair.
// It holds the grant lock, so a token used by a concurrent refresh in the
// meantime is a replay. Earlier access tokens stay valid until they expire.
func (s *GormStore) RotateOAuthRefreshToken(rawToken string, grantID string) (oauthTokenSet, error) {
	var tokens oauthTokenSet
	replayed := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.lockScopeForUpdate(tx, "oauth_grant", grantID); err != nil {
			return err
		}
		databaseNow, err := s.databaseNow(tx)
		if err != nil {
			return err
		}
		var token oauthGrantToken
		if err := tx.First(&token, "token_hash = ? AND grant_id = ? AND kind = ?", HashSecret(rawToken), grantID, oauthTokenKindRefresh).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errOAuthInvalidGrant
			}
			return err
		}
		if token.UsedAt != 0 {
			replayed = true
			return nil
		}
		if token.ExpiresAt <= databaseNow.Unix() {
			return errOAuthInvalidGrant
		}
		grant, err := liveOAuthGrant(tx, grantID, databaseNow)
		if err != nil {
			return err
		}
		if err := tx.Model(&token).Update("used_at", databaseNow.Unix()).Error; err != nil {
			return err
		}
		tokens, err = issueOAuthTokens(tx, grant, databaseNow)
		return err
	})
	if err != nil {
		return oauthTokenSet{}, err
	}
	if replayed {
		return oauthTokenSet{}, s.revokeReplayedOAuthGrant(grantID, "refresh_token_reuse")
	}
	return tokens, nil
}

// liveOAuthGrant loads a grant that is neither revoked nor expired and whose
// sign-in key is still active.
func liveOAuthGrant(db *gorm.DB, grantID string, databaseNow time.Time) (oauthGrant, error) {
	var grant oauthGrant
	var key APIKey
	err := db.First(&grant, "id = ? AND revoked_at = 0 AND expires_at > ?", grantID, databaseNow.Unix()).Error
	if err == nil {
		err = db.First(&key, "id = ?", grant.APIKeyID).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return oauthGrant{}, errOAuthInvalidGrant
	}
	if err != nil {
		return oauthGrant{}, err
	}
	if key.Status != StatusActive || key.ExpiresAt != nil && !databaseNow.Before(*key.ExpiresAt) {
		return oauthGrant{}, errOAuthInvalidGrant
	}
	return grant, nil
}

// RevokeOAuthToken revokes the grant either token belongs to (RFC 7009) and
// returns it. An unknown token, or one whose grant has already ended, returns
// a zero grant; a token issued to another client is invalid_grant.
func (s *GormStore) RevokeOAuthToken(rawToken string, clientID string) (oauthGrant, error) {
	var token oauthGrantToken
	var grant oauthGrant
	err := s.db.First(&token, "token_hash = ?", HashSecret(rawToken)).Error
	if err == nil {
		err = s.db.First(&grant, "id = ?", token.GrantID).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return oauthGrant{}, nil
	}
	if err != nil {
		return oauthGrant{}, err
	}
	if grant.ClientID != clientID {
		return oauthGrant{}, errOAuthInvalidGrant
	}
	return s.revokeOAuthGrant(grant.ID)
}

// revokeReplayedOAuthGrant revokes the grant behind a code or refresh token
// that came back after use and answers invalid_grant.
func (s *GormStore) revokeReplayedOAuthGrant(grantID string, reason string) error {
	grant, err := s.revokeOAuthGrant(grantID)
	if err != nil {
		return err
	}
	if grant.ID == "" {
		return errOAuthInvalidGrant
	}
	return oauthReplayError{grant: grant, reason: reason}
}

// revokeOAuthGrant ends a grant: its sign-in key is revoked without a grace
// period and its tokens are deleted. It returns the grant it ended, or a zero
// grant when the grant was unknown or had already ended.
func (s *GormStore) revokeOAuthGrant(grantID string) (oauthGrant, error) {
	var grant oauthGrant
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.lockScopeForUpdate(tx, "oauth_grant", grantID); err != nil {
			return err
		}
		databaseNow, err := s.databaseNow(tx)
		if err != nil {
			return err
		}
		if err := tx.First(&grant, "id = ? AND revoked_at = 0", grantID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		// Key edits save the whole row under this lock and would otherwise
		// write back the active status.
		if err := s.lockScopeForUpdate(tx, "api_key", grant.APIKeyID); err != nil {
			return err
		}
		grant.RevokedAt = databaseNow.Unix()
		if err := tx.Model(&grant).Update("revoked_at", grant.RevokedAt).Error; err != nil {
			return err
		}
		if err := tx.Model(&APIKey{}).Where("id = ?", grant.APIKeyID).Updates(map[string]any{"status": StatusRevoked, "grace_until": nil}).Error; err != nil {
			return err
		}
		return tx.Where("grant_id = ?", grantID).Delete(&oauthGrantToken{}).Error
	})
	if err != nil {
		return oauthGrant{}, err
	}
	return grant, nil
}

// issueOAuthTokens adds a token pair and deletes a batch of expired tokens. A
// refresh token is kept until it expires, so its reuse is detected that long.
func issueOAuthTokens(tx *gorm.DB, grant oauthGrant, databaseNow time.Time) (oauthTokenSet, error) {
	if err := tx.Exec("DELETE FROM oauth_grant_tokens WHERE token_hash IN (SELECT token_hash FROM oauth_grant_tokens WHERE expires_at <= ? LIMIT ?)", databaseNow.Unix(), oauthTokenCleanupBatch).Error; err != nil {
		return oauthTokenSet{}, err
	}
	access, err := randomHex(32)
	if err != nil {
		return oauthTokenSet{}, err
	}
	refresh, err := randomHex(32)
	if err != nil {
		return oauthTokenSet{}, err
	}
	tokens := oauthTokenSet{AccessToken: oauthAccessTokenPrefix + access, RefreshToken: oauthRefreshTokenPrefix + refresh}
	accessExpiresAt := min(databaseNow.Add(oauthAccessTokenTTL).Unix(), grant.ExpiresAt)
	refreshExpiresAt := min(databaseNow.Add(oauthRefreshTokenIdleTTL).Unix(), grant.ExpiresAt)
	rows := []oauthGrantToken{
		{TokenHash: HashSecret(tokens.AccessToken), GrantID: grant.ID, Kind: oauthTokenKindAccess, ExpiresAt: accessExpiresAt},
		{TokenHash: HashSecret(tokens.RefreshToken), GrantID: grant.ID, Kind: oauthTokenKindRefresh, ExpiresAt: refreshExpiresAt},
	}
	if err := tx.Create(&rows).Error; err != nil {
		return oauthTokenSet{}, err
	}
	tokens.ExpiresIn = accessExpiresAt - databaseNow.Unix()
	return tokens, nil
}
