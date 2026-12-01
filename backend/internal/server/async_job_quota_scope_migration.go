package server

import (
	"context"
	"fmt"

	"tokenhub/backend/internal/dbschema"
)

func asyncJobUserQuotaScopeMigration() dbschema.Migration {
	return dbschema.Migration{
		Version: 21, Name: "persist-async-job-user-quota-scope",
		Go: addAsyncJobUserQuotaScope, ChecksumOverride: "tokenhub-schema-async-job-user-quota-scope-v1",
		StatementBudget: 5,
	}
}

// A NULL or empty scope identifies an admission whose original bucket has not
// been recorded. Recovery resolves it from preserved admission evidence rather
// than copying the reporting tenant into the reservation or concurrency scope.
func addAsyncJobUserQuotaScope(ctx context.Context, db dbschema.MigrationExecer) error {
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err == nil {
		for _, table := range []string{"image_jobs", "response_jobs"} {
			if _, err := db.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN IF NOT EXISTS user_quota_id text"); err != nil {
				return err
			}
		}
		return nil
	}
	for _, table := range []string{"image_jobs", "response_jobs"} {
		exists, err := sqliteColumnExists(ctx, db, table, "user_quota_id")
		if err != nil {
			return err
		}
		if !exists {
			if _, err := db.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE %q ADD COLUMN user_quota_id text`, table)); err != nil {
				return err
			}
		}
	}
	return nil
}
