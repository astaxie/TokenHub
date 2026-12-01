package server

import (
	"context"
	"time"

	"tokenhub/backend/internal/dbschema"
)

type GatewayManagedUser struct {
	ExternalPrincipalID string `gorm:"primaryKey"`
	AdminUserID         string
	LinkedExisting      bool   `gorm:"not null;default:false"`
	OIDCIssuer          string `gorm:"column:oidc_issuer"`
	OIDCSubject         string `gorm:"column:oidc_subject"`
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

func gatewayManagedUserMigration() dbschema.Migration {
	return dbschema.Migration{
		Version:          9,
		Name:             "add-gateway-managed-users",
		Go:               addGatewayManagedUsers,
		ChecksumOverride: "tokenhub-schema-gateway-managed-users-v1",
		StatementBudget:  4,
	}
}

func gatewayExistingUserLinkMigration() dbschema.Migration {
	return dbschema.Migration{
		Version:          17,
		Name:             "add-gateway-existing-user-link",
		Go:               addGatewayExistingUserLink,
		ChecksumOverride: "tokenhub-schema-gateway-existing-user-link-v1",
		StatementBudget:  3,
	}
}

func addGatewayExistingUserLink(ctx context.Context, db dbschema.MigrationExecer) error {
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err == nil {
		_, err := db.ExecContext(ctx, `ALTER TABLE gateway_managed_users ADD COLUMN IF NOT EXISTS linked_existing boolean NOT NULL DEFAULT false`)
		return err
	}
	exists, err := sqliteColumnExists(ctx, db, "gateway_managed_users", "linked_existing")
	if err != nil || exists {
		return err
	}
	_, err = db.ExecContext(ctx, `ALTER TABLE "gateway_managed_users" ADD COLUMN "linked_existing" boolean NOT NULL DEFAULT false`)
	return err
}

func addGatewayManagedUsers(ctx context.Context, db dbschema.MigrationExecer) error {
	dateType := "datetime"
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err == nil {
		dateType = "timestamptz"
	}
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS gateway_managed_users (
			external_principal_id text PRIMARY KEY,
			admin_user_id text NOT NULL,
			oidc_issuer text NOT NULL DEFAULT '',
			oidc_subject text NOT NULL DEFAULT '',
			created_at ` + dateType + ` NOT NULL,
			updated_at ` + dateType + ` NOT NULL
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_gateway_managed_user_admin ON gateway_managed_users (admin_user_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_gateway_managed_user_oidc ON gateway_managed_users (oidc_issuer, oidc_subject) WHERE oidc_subject <> ''`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}
