package server

import (
	"context"
	"fmt"

	"tokenhub/backend/internal/dbschema"
)

func providerResourceKeyFailuresMigration() dbschema.Migration {
	return dbschema.Migration{
		Version:          22,
		Name:             "add-provider-resource-key-failures",
		Go:               addProviderResourceKeyFailures,
		ChecksumOverride: "tokenhub-schema-provider-resource-key-failures-v1",
		StatementBudget:  6,
	}
}

func addProviderResourceKeyFailures(ctx context.Context, db dbschema.MigrationExecer) error {
	stamp, count, flag, inactive := "datetime", "integer", "numeric", "0"
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err == nil {
		stamp, count, flag, inactive = "timestamptz", "bigint", "boolean", "false"
	}
	for _, statement := range []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS provider_resource_key_failures (
			id text PRIMARY KEY NOT NULL,
			provider_resource_id text NOT NULL,
			api_key_id text NOT NULL,
			failure_count %s NOT NULL DEFAULT 0,
			cooldown_until %s,
			active_for_resource %s NOT NULL DEFAULT %s,
			updated_at %s NOT NULL
		)`, count, stamp, flag, inactive, stamp),
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_provider_resource_key_failures_pair ON provider_resource_key_failures (provider_resource_id, api_key_id)`,
		`CREATE INDEX IF NOT EXISTS idx_provider_resource_key_failures_api_key ON provider_resource_key_failures (api_key_id)`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("add provider resource key failures: %w", err)
		}
	}
	return nil
}
