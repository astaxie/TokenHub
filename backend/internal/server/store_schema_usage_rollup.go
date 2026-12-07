package server

import (
	"context"
	"fmt"

	"tokenhub/backend/internal/dbschema"
)

const (
	usageRollupMigrationVersion = 22
	usageRollupSchemaVersion    = "tokenhub-schema-usage-rollup-v1"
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
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("create usage rollup sqlite schema: %w", err)
		}
	}
	return nil
}
