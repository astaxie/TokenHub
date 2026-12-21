package server

import (
	"context"
	"fmt"
	"strings"

	"tokenhub/backend/internal/dbschema"
)

const (
	usageRollupMigrationVersion = 22
	usageRollupSchemaVersion    = "tokenhub-schema-usage-rollup-v2"
)

// usageRollupMigration creates the storage needed by the V1 absolute daily
// recomputation. The rollup is intentionally additive: reads still use detail
// rows until the validation and fallback path is complete.
func usageRollupMigration(ctx context.Context, db dbschema.MigrationExecer) error {
	var postgresSchema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&postgresSchema); err == nil {
		statements := []string{
			`CREATE TABLE IF NOT EXISTS usage_rollup_days (
				bucket_day date NOT NULL,
				timezone text NOT NULL,
				status text NOT NULL,
				generation bigint NOT NULL DEFAULT 0,
				updated_at timestamptz NOT NULL,
				starts_at timestamptz,
				ends_at timestamptz,
				PRIMARY KEY (bucket_day, timezone)
			)`,
			`CREATE TABLE IF NOT EXISTS usage_daily_rollups (
				bucket_day date NOT NULL,
				timezone text NOT NULL,
				dimension text NOT NULL,
				project_id text NOT NULL DEFAULT '',
				model_name text NOT NULL DEFAULT '',
				attributed_user_id text NOT NULL DEFAULT '',
				provider_id text NOT NULL DEFAULT '',
				provider_resource_id text NOT NULL DEFAULT '',
				api_key_id text NOT NULL DEFAULT '',
				usage_record_count bigint NOT NULL DEFAULT 0,
				input_tokens bigint NOT NULL DEFAULT 0,
				cached_input_tokens bigint NOT NULL DEFAULT 0,
				cache_write_tokens bigint NOT NULL DEFAULT 0,
				cache_write5m_tokens bigint NOT NULL DEFAULT 0,
				cache_write1h_tokens bigint NOT NULL DEFAULT 0,
				input_audio_tokens bigint NOT NULL DEFAULT 0,
				output_tokens bigint NOT NULL DEFAULT 0,
				reasoning_tokens bigint NOT NULL DEFAULT 0,
				output_audio_tokens bigint NOT NULL DEFAULT 0,
				accepted_prediction_tokens bigint NOT NULL DEFAULT 0,
				rejected_prediction_tokens bigint NOT NULL DEFAULT 0,
				total_tokens bigint NOT NULL DEFAULT 0,
				input_cost_usd double precision NOT NULL DEFAULT 0,
				cache_read_cost_usd double precision NOT NULL DEFAULT 0,
				cache_write_cost_usd double precision NOT NULL DEFAULT 0,
				output_cost_usd double precision NOT NULL DEFAULT 0,
				estimated_cost_usd double precision NOT NULL DEFAULT 0,
				provider_cost_usd double precision NOT NULL DEFAULT 0,
				PRIMARY KEY (bucket_day, timezone, dimension, project_id, model_name, attributed_user_id, provider_id, provider_resource_id, api_key_id)
			)`,
			`CREATE TABLE IF NOT EXISTS request_daily_rollups (
				bucket_day date NOT NULL,
				timezone text NOT NULL,
				request_count bigint NOT NULL DEFAULT 0,
				success_count bigint NOT NULL DEFAULT 0,
				error_count bigint NOT NULL DEFAULT 0,
				latency_sum_ms bigint NOT NULL DEFAULT 0,
				PRIMARY KEY (bucket_day, timezone)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_usage_daily_rollups_lookup ON usage_daily_rollups (bucket_day, timezone, dimension)`,
		}
		statements = append(statements, usageRollupInvalidationStatements("postgres")...)
		for _, statement := range statements {
			if _, err := db.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("create usage rollup postgres schema: %w", err)
			}
		}
		return nil
	}

	statements := []string{
		`CREATE TABLE IF NOT EXISTS usage_rollup_days (
			bucket_day TEXT NOT NULL,
			timezone TEXT NOT NULL,
			status TEXT NOT NULL,
			generation INTEGER NOT NULL DEFAULT 0,
			updated_at DATETIME NOT NULL,
			starts_at DATETIME,
			ends_at DATETIME,
			PRIMARY KEY (bucket_day, timezone)
		)`,
		`CREATE TABLE IF NOT EXISTS usage_daily_rollups (
			bucket_day TEXT NOT NULL,
			timezone TEXT NOT NULL,
			dimension TEXT NOT NULL,
			project_id TEXT NOT NULL DEFAULT '',
			model_name TEXT NOT NULL DEFAULT '',
			attributed_user_id TEXT NOT NULL DEFAULT '',
			provider_id TEXT NOT NULL DEFAULT '',
			provider_resource_id TEXT NOT NULL DEFAULT '',
			api_key_id TEXT NOT NULL DEFAULT '',
			usage_record_count INTEGER NOT NULL DEFAULT 0,
			input_tokens INTEGER NOT NULL DEFAULT 0,
			cached_input_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write5m_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write1h_tokens INTEGER NOT NULL DEFAULT 0,
			input_audio_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			reasoning_tokens INTEGER NOT NULL DEFAULT 0,
			output_audio_tokens INTEGER NOT NULL DEFAULT 0,
			accepted_prediction_tokens INTEGER NOT NULL DEFAULT 0,
			rejected_prediction_tokens INTEGER NOT NULL DEFAULT 0,
			total_tokens INTEGER NOT NULL DEFAULT 0,
			input_cost_usd REAL NOT NULL DEFAULT 0,
			cache_read_cost_usd REAL NOT NULL DEFAULT 0,
			cache_write_cost_usd REAL NOT NULL DEFAULT 0,
			output_cost_usd REAL NOT NULL DEFAULT 0,
			estimated_cost_usd REAL NOT NULL DEFAULT 0,
			provider_cost_usd REAL NOT NULL DEFAULT 0,
			PRIMARY KEY (bucket_day, timezone, dimension, project_id, model_name, attributed_user_id, provider_id, provider_resource_id, api_key_id)
		)`,
		`CREATE TABLE IF NOT EXISTS request_daily_rollups (
			bucket_day TEXT NOT NULL,
			timezone TEXT NOT NULL,
			request_count INTEGER NOT NULL DEFAULT 0,
			success_count INTEGER NOT NULL DEFAULT 0,
			error_count INTEGER NOT NULL DEFAULT 0,
			latency_sum_ms INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (bucket_day, timezone)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_daily_rollups_lookup ON usage_daily_rollups (bucket_day, timezone, dimension)`,
	}
	statements = append(statements, usageRollupInvalidationStatements("sqlite")...)
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("create usage rollup sqlite schema: %w", err)
		}
	}
	return nil
}

// Triggers cover both current writers and older binaries during rolling upgrade.
// Do not invalidate for updates to unrelated projection markers or audit payloads.
func usageRollupInvalidationStatements(driver string) []string {
	var statements []string
	for _, table := range []string{"usage_records", "request_logs"} {
		fields := "created_at, project_id, status_code, error_code, latency_ms"
		if table == "usage_records" {
			fields = "created_at, project_id, api_key_id, attributed_user_id, model_name, provider_id, provider_resource_id, " +
				"input_tokens, cached_input_tokens, cache_write_tokens, cache_write5m_tokens, cache_write1h_tokens, input_audio_tokens, " +
				"output_tokens, reasoning_tokens, output_audio_tokens, accepted_prediction_tokens, rejected_prediction_tokens, total_tokens, " +
				"input_cost_usd, cache_read_cost_usd, cache_write_cost_usd, output_cost_usd, cost_usd, provider_cost_usd"
		}
		if driver == "sqlite" {
			// INSERT OR REPLACE may delete the old row without firing a DELETE
			// trigger when recursive_triggers is off. Account for its old day.
			statements = append(statements, fmt.Sprintf(`CREATE TRIGGER usage_rollup_%[1]s_replace BEFORE INSERT ON %[1]s BEGIN
				UPDATE usage_rollup_days SET status = 'pending' WHERE status = 'ready'
				AND bucket_day BETWEEN (SELECT date(created_at, '-2 day') FROM %[1]s WHERE id = NEW.id) AND (SELECT date(created_at, '+2 day') FROM %[1]s WHERE id = NEW.id)
				AND EXISTS (SELECT 1 FROM %[1]s WHERE id = NEW.id
				AND (starts_at IS NULL OR (julianday(created_at) >= julianday(starts_at) AND julianday(created_at) <= julianday(ends_at)))); END`, table))
		}
		for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
			rows := []string{"NEW"}
			operation := event
			if event == "UPDATE" {
				operation += " OF " + fields
				rows = []string{"OLD", "NEW"}
			} else if event == "DELETE" {
				rows = []string{"OLD"}
			}
			name := "usage_rollup_" + table + "_" + strings.ToLower(event)
			var body []string
			for _, row := range rows {
				at := row + ".created_at"
				if driver == "postgres" {
					body = append(body, fmt.Sprintf("UPDATE usage_rollup_days SET status = 'pending' WHERE status = 'ready' AND bucket_day BETWEEN (%[1]s AT TIME ZONE 'UTC')::date - 1 AND (%[1]s AT TIME ZONE 'UTC')::date + 1 AND (starts_at IS NULL OR (%[1]s >= starts_at AND %[1]s < ends_at));", at))
				} else {
					// SQLite rounds julianday to milliseconds; include the rounded
					// upper boundary rather than risking a missed invalidation.
					body = append(body, fmt.Sprintf("UPDATE usage_rollup_days SET status = 'pending' WHERE status = 'ready' AND bucket_day BETWEEN date(%[1]s, '-1 day') AND date(%[1]s, '+1 day') AND (starts_at IS NULL OR (julianday(%[1]s) >= julianday(starts_at) AND julianday(%[1]s) <= julianday(ends_at)));", at))
				}
			}
			if driver == "postgres" {
				var hours []string
				for _, row := range rows {
					hours = append(hours, "floor(extract(epoch from "+row+".created_at) / 3600)::integer")
				}
				// Lock before detail mutation; the publisher takes corresponding
				// exclusive try-locks. SQL inside this volatile function sees a
				// fresh snapshot after obtaining a potentially contended lock.
				lock := fmt.Sprintf("PERFORM pg_advisory_xact_lock_shared(%d, hour) FROM (SELECT DISTINCT hour FROM unnest(ARRAY[%s]) AS hour WHERE hour IS NOT NULL ORDER BY hour) AS hours;", usageRollupLockNamespace, strings.Join(hours, ","))
				statements = append(statements, fmt.Sprintf("CREATE FUNCTION %[1]s() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN %[2]s %[3]s RETURN %[4]s; END $$", name, lock, strings.Join(body, " "), rows[len(rows)-1]), fmt.Sprintf("CREATE TRIGGER %s BEFORE %s ON %s FOR EACH ROW EXECUTE FUNCTION %s()", name, operation, table, name))
			} else {
				statements = append(statements, fmt.Sprintf("CREATE TRIGGER %s AFTER %s ON %s BEGIN %s END", name, operation, table, strings.Join(body, " ")))
			}
		}
	}
	return statements
}
