//go:build integration

package server

import (
	"database/sql"
	"testing"

	"tokenhub/backend/internal/dbschema"
)

func TestPostgresGatewayHistoryUpgrade(t *testing.T) {
	admin, pgURL := openPostgresAdmin(t)
	for _, lineage := range []string{"enterprise_fork", "integration"} {
		t.Run(lineage, func(t *testing.T) {
			schema := createPostgresSchema(t, admin, "tokenhub_history_")
			dsn, err := withSearchPath(pgURL, schema)
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("pgx", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			baseline, err := dbschema.PostgresBaselineStatements()
			if err != nil {
				t.Fatal(err)
			}
			var historical []dbschema.Migration
			for _, migration := range SchemaMigrationRegistry() {
				if migration.Version < 7 {
					historical = append(historical, migration)
				}
			}
			if lineage == "enterprise_fork" {
				historical = append(historical, dbschema.Migration{
					Version: 8, Name: "add-gateway-control-plane-schema-postgres", Dialect: dbschema.DialectPostgres,
					Statements: gatewaySchemaMigrationPostgresStatements, ChecksumOverride: "tokenhub-schema-gateway-control-plane-postgres-v1",
				})
			} else {
				initial, storage := gatewayIntegrationMigration(), gatewayIntegrationStorageMigration()
				initial.Version, storage.Version = 7, 8
				historical = append(historical, initial, storage)
			}
			old, err := dbschema.NewRunner(db, dbschema.DialectPostgres, historical, dbschema.WithFreshBaseline(baseline))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := old.Adopt(t.Context(), nil); err != nil {
				t.Fatalf("create historical database: %v", err)
			}
			before, err := old.Status(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			current, err := dbschema.NewRunner(db, dbschema.DialectPostgres, SchemaMigrationRegistry())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := current.Adopt(t.Context(), nil); err != nil {
				t.Fatalf("upgrade historical database: %v", err)
			}
			if err := current.Verify(t.Context()); err != nil {
				t.Fatal(err)
			}
			for _, row := range before.Applied {
				var checksum string
				if err := db.QueryRow("SELECT checksum FROM schema_migrations WHERE version = $1", row.Version).Scan(&checksum); err != nil || checksum != row.Checksum {
					t.Fatalf("historical migration %d changed: checksum=%q err=%v", row.Version, checksum, err)
				}
			}
			for _, table := range []string{"image_jobs", "response_jobs"} {
				var count int
				if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1 AND column_name = 'user_quota_id'", table).Scan(&count); err != nil || count != 1 {
					t.Fatalf("missing admission scope on %s: count=%d err=%v", table, count, err)
				}
			}
		})
	}
}
