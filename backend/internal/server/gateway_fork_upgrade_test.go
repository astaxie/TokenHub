package server

import (
	"database/sql"
	"testing"

	"tokenhub/backend/internal/dbschema"
)

func TestGatewayForkSQLiteHistoryUpgradesWithoutLedgerRewrite(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	baseline, err := dbschema.SQLiteBaselineStatements()
	if err != nil {
		t.Fatal(err)
	}
	var historical []dbschema.Migration
	for _, migration := range SchemaMigrationRegistry() {
		if migration.Version < 7 {
			historical = append(historical, migration)
		}
	}
	historical = append(historical, dbschema.Migration{
		Version: 7, Name: "add-gateway-control-plane-schema-sqlite", Dialect: dbschema.DialectSQLite,
		Go: gatewaySchemaMigrationSQLite, ChecksumOverride: "tokenhub-schema-gateway-control-plane-sqlite-v1", StatementBudget: 80,
	})
	old, err := dbschema.NewRunner(db, dbschema.DialectSQLite, historical, dbschema.WithFreshBaseline(baseline))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Adopt(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	before, err := old.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	current, err := dbschema.NewRunner(db, dbschema.DialectSQLite, SchemaMigrationRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := current.Adopt(t.Context(), nil); err != nil {
		t.Fatalf("upgrade enterprise fork database: %v", err)
	}
	if err := current.Verify(t.Context()); err != nil {
		t.Fatal(err)
	}
	after, err := current.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range before.Applied {
		if row != after.Applied[i] {
			t.Fatalf("historical ledger changed: before=%+v after=%+v", row, after.Applied[i])
		}
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('gateway_projects') WHERE name = 'cost_center_id'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("missing gateway expansion: count=%d err=%v", count, err)
	}
}
