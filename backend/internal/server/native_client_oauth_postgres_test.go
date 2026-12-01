//go:build integration

package server

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
)

// postgresOAuthProject is a project whose browser sign-in rows are removed
// after the test, since the integration database is shared.
func postgresOAuthProject(t *testing.T, store *GormStore) (Project, AdminUser) {
	t.Helper()
	suffix := NewID("oauth_pg")
	project := store.CreateProject(Project{ID: "prj_" + suffix, Name: "PostgreSQL browser sign-in", Status: StatusActive})
	t.Cleanup(func() {
		grants := store.db.Model(&oauthGrant{}).Select("id").Where("project_id = ?", project.ID)
		_ = store.db.Where("grant_id IN (?)", grants).Delete(&oauthGrantToken{}).Error
		_ = store.db.Where("project_id = ?", project.ID).Delete(&oauthGrant{}).Error
		_ = store.db.Where("project_id = ?", project.ID).Delete(&oauthAuthorizationRequest{}).Error
		_ = store.db.Where("project_id = ?", project.ID).Delete(&APIKey{}).Error
		_ = store.DeleteProject(project.ID)
	})
	return project, AdminUser{ID: "usr_" + suffix}
}

func TestNativeClientOAuthPostgresRefreshIsSingleUse(t *testing.T) {
	storeA, storeB, _ := openSharedPostgresStores(t)
	project, user := postgresOAuthProject(t, storeA)
	for round := range 10 {
		tokens := signedInOAuthTokens(t, storeA, user, project.ID)
		results := make(chan error, 2)
		start := make(chan struct{})
		for _, store := range []*GormStore{storeA, storeB} {
			go func() {
				<-start
				grant, err := store.OAuthGrantForRefresh(tokens.RefreshToken)
				if err == nil {
					_, err = store.RotateOAuthRefreshToken(tokens.RefreshToken, grant.ID)
				}
				results <- err
			}()
		}
		close(start)
		succeeded := 0
		for _, err := range []error{<-results, <-results} {
			if err == nil {
				succeeded++
			} else if !errors.Is(err, errOAuthInvalidGrant) {
				t.Fatalf("round %d: %v", round, err)
			}
		}
		if succeeded != 1 {
			t.Fatalf("round %d: %d refreshes succeeded with one token", round, succeeded)
		}
		// The losing refresh presented a used token, which ends the grant.
		requireInvalidAccessToken(t, storeB, tokens.AccessToken)
	}
}

func TestNativeClientOAuthPostgresRevocationSurvivesKeyEdit(t *testing.T) {
	storeA, storeB, _ := openSharedPostgresStores(t)
	project, user := postgresOAuthProject(t, storeA)
	tokens := signedInOAuthTokens(t, storeA, user, project.ID)
	_, key, err := storeA.ValidateOAuthAccessToken(tokens.AccessToken, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	readDone := make(chan struct{})
	release := make(chan struct{})
	var readOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	var running sync.WaitGroup
	// Runs before the project cleanup, so an edit still in flight after a
	// failure cannot write the deleted key back.
	t.Cleanup(func() { unblock(); running.Wait() })

	// Pause the edit after it has read the active key under its lock.
	pauseCallback := "oauth_pause_key_edit"
	if err := storeB.db.Callback().Query().After("gorm:query").Register(pauseCallback, func(tx *gorm.DB) {
		if tx.Statement.Table == "api_keys" {
			readOnce.Do(func() { close(readDone); <-release })
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storeB.db.Callback().Query().Remove(pauseCallback) })
	editDone := make(chan error, 1)
	running.Go(func() {
		_, err := storeB.UpdateAPIKey(key.ID, APIKey{Name: "Renamed while signing out"})
		editDone <- err
	})
	select {
	case <-readDone:
	case <-time.After(5 * time.Second):
		t.Fatal("key edit did not reach the read barrier")
	}

	// The revocation reads its grant inside its transaction; remember that
	// connection so only its own lock wait counts.
	pid := make(chan int, 1)
	pidCallback := "oauth_revocation_backend_pid"
	if err := storeA.db.Callback().Query().Before("gorm:query").Register(pidCallback, func(tx *gorm.DB) {
		if tx.Statement.Table != "oauth_grants" {
			return
		}
		var backendPID int
		if err := tx.Statement.ConnPool.QueryRowContext(context.Background(), "SELECT pg_backend_pid()").Scan(&backendPID); err != nil {
			_ = tx.AddError(err)
			return
		}
		select {
		case pid <- backendPID:
		default:
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storeA.db.Callback().Query().Remove(pidCallback) })
	revokeDone := make(chan error, 1)
	running.Go(func() {
		_, err := storeA.revokeOAuthGrant(key.Metadata["oauth_grant_id"])
		revokeDone <- err
	})
	var backendPID int
	select {
	case backendPID = <-pid:
	case <-time.After(5 * time.Second):
		t.Fatal("revocation did not start")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case err := <-revokeDone:
			t.Fatalf("revocation did not wait for the key edit: %v", err)
		default:
		}
		var waiting int64
		if err := storeA.db.Raw("SELECT count(*) FROM pg_stat_activity WHERE pid = ? AND wait_event_type = 'Lock' AND wait_event = 'advisory'", backendPID).Scan(&waiting).Error; err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("revocation never waited for the key lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
	unblock()
	for _, done := range []chan error{editDone, revokeDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent key edit and revocation did not finish")
		}
	}
	stored, ok := storeA.GetAPIKey(key.ID)
	if !ok || stored.Status != StatusRevoked || stored.Name != "Renamed while signing out" {
		t.Fatalf("sign-in key after edit and revocation = %+v", stored)
	}
}
