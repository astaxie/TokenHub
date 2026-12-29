## Summary

Add optional per-call billing for upstream server-side tool invocations, stacked on top of token pricing. Channel partners can report tool usage either as OpenAI Responses API `output` items or as a `usage.server_tool_use` counter map. Tenants enable charging per model with an explicit switch and configure a USD price per tool kind; unpriced tool kinds are skipped and disabling the switch leaves token-only pricing untouched. Both the live charging path and the shadow metering path apply the same rules.

## Related Issue

N/A

## Changes

- **Usage capture**: added `Usage.ToolCalls` and `Usage.ToolCallCostUSD` in `types.go`; added `tool_call_usage.go` to count completed server-side tool items from a Responses API `output` array (whitelist excluding client-side `function_call`, `custom_tool_call`, and `reasoning`) and to read `usage.server_tool_use`. `usageFromMap` in `providers.go` calls the new parser, covering non-streaming, streaming terminal frames, and protocol conversion through one entry point. An explicitly present `server_tool_use` counter map wins over `output` items, including an all-zero map that states no tools were billed. `anthropicUsageFromRawMap` and `mergeAnthropicStreamUsage` reuse the same counter parser so native Messages traffic also captures tool counts; cumulative stream snapshots replace rather than accumulate so one execution bills once.
- **Live charging**: added `tool_call_pricing.go` with exact decimal accumulation (`math/big.Rat`) over `Model.Metadata["tool_call_prices_usd"]`, gated by `Model.Metadata["tool_call_billing_enabled"] == "true"`. `priceUsageAt` in `store_backup_quota.go` calls `applyToolCallPricing`, adding the surcharge to `CostUSD` and recording it separately in `ToolCallCostUSD`. A `toolCallPricingApplied` marker makes the addition idempotent across the gateway completion path (`finishCall`) and the store persistence path (`GormStore.FinishCall`).
- **Shadow metering**: added `metering/per_call.go` with `PricePerCall` and `MergeCharges`; extended `meteringPriceSnapshot` and `meteringRateCard` with `ToolCallEnabled` and `ToolCallRates` including validation; `shadowPrice` appends per-tool `Line` entries; `appendTenantStatement` recomputes the same charge for consistency checks and `handleMeteringPreview` supports previewing per-call lines. Extended `applyNativePriceMetadata` in `text_billing.go` so rate-card snapshots carry tool-call price fields alongside audio, search-unit, and text native prices, while preserving explicitly published card settings (including a disabled card).
- **Admin console**: added a `key-value` field type to `FieldInput` for per-tool price rows serialized as a JSON map; added the `tool_call_billing_enabled` switch and `tool_call_prices_usd` price editor to the model create/edit forms, wired through `modelPayload`, `modelToForm`, and `externalModelTemplateValues`. Added English, Japanese, and Russian UI copy and form styles, and updated the model wizard regression for the new template defaults.
- **Tests**: added `tool_call_pricing_test.go`, `tool_call_completion_test.go`, and `internal/metering/per_call_test.go`; updated `model-create-wizard.test.mjs`.

## Type of Change

- [ ] Bug fix
- [x] New feature
- [ ] Refactor or maintenance
- [ ] Documentation
- [ ] Deployment or configuration

## Verification

- `cd backend && go test ./internal/metering/` — passed (including 5 new `PricePerCall` / `MergeCharges` cases).
- `cd backend && go test -overlay=<temporary Linux/CGO platform stubs> ./internal/server/ -run 'TestPriceUsage|TestUsageFromMap|TestShadowPrice|TestAnthropicUsage|TestMergeAnthropicStreamUsage|TestApplyNativePriceMetadata'` — passed: 16 new cases (Responses `output`, `server_tool_use`, explicit zero counters, precedence, invalid counters, Anthropic native and cumulative stream snapshots, idempotent completion/persistence pricing, surcharge stacking, switch off, unpriced kinds, malformed prices, card rate precedence, shadow lines, preview parity) and existing `TestPriceUsage*` / `TestUsageFromMap*` / `TestMergeAnthropicStreamUsage*` regressions.
- Two new SQLite-backed integration tests (`TestFinishCallChargesPerCallToolOnceThroughNormalPath` and `TestMeteringPreviewMatchesCapturedToolCallPrice`) assert the final stored `UsageRecord.CostUSD`, `QuotaBucket.CostUSD`, and `shadow_settlement` charge through the normal `finishCall` path. They compile on this host but require Linux CI with CGO enabled to execute.
- `cd frontend && npm run typecheck` — passed.
- `cd frontend && npx eslint <changed tsx/ts files> --max-warnings=0` — passed.
- `cd frontend && npx vitest run features/admin/resources/payloads.regression-1.test.tsx features/admin/resources/provider-model-config.test.tsx features/admin/views/model-management.test.tsx` — passed (65 tests).
- `cd frontend && node --test features/admin/domain/model-create-wizard.test.mjs` — passed (7 tests, including a new configured tool-price template case).
- `node tools/check-ui-translations.mjs` — passed.
- `npx tsc --noEmit` — passed. `node tools/check-source-lines.mjs` fails on `frontend/app/styles/legacy/providers.css` (1504 lines vs 1500 ceiling); this file is unchanged by this PR and already exceeds the ceiling on `upstream/main`.
- `git diff --check` — passed.
- Not run on this Windows host: full `go test ./...`, `go vet ./...`, `golangci-lint run ./...`, full `npm test`, `npm run build`, and Playwright e2e. The host has `CGO_ENABLED=0`, so `internal/dbschema/lock.go` (`syscall.Flock`) and `sqlite3.SQLiteConn.Backup` fail to compile regardless of this change; tests requiring a real SQLite database cannot run here. These checks must run in Linux CI with CGO enabled. No new failures were observed on the changed pure-function paths.
- Shared user-facing behavior documentation in `docs/` was not changed because the switch is self-contained in the admin UI; new UI copy is synchronized in English, Japanese, and Russian.

## Compatibility, Security, and Operations

- No database migration: settings are stored in the existing `Model.Metadata` JSON column.
- No `/v1` response contract change: counts are used for internal accounting; public usage renderers are unchanged.
- Backward compatible: `tool_call_billing_enabled` defaults to off, so existing models keep token-only pricing until an administrator enables it and configures prices.
- Configuration keys are exact string matches against upstream tool kinds (`web_search_call`, `tool_search`, etc.); unpriced kinds are never billed. Upstream-reported counters are validated for negative, fractional, and overflowing values.
- Rollback: disable the switch on the affected models, or redeploy the previous image; no schema rollback is needed.
- Deployment note: publish images built from this checkout rather than the upstream `latest` image so the new code is present.

## Checklist

- [x] The PR title and body are written in English.
- [x] Tests were added or updated for behavior changes, or the reason they are unnecessary is documented.
- [x] No credentials, local `.env` files, databases, backups, or runtime logs are included.
- [x] Environment variable changes are synchronized across examples, Compose, `start.sh`, and deployment documentation where applicable. (No environment variables were added.)
- [ ] Shared user-facing behavior is documented consistently in English, Simplified Chinese, and Japanese where applicable. (New UI copy is synchronized in en/ja/ru; no shared `docs/` behavior guide was modified.)
- [x] `data/model-catalog.yaml` remains tracked and catalog changes were reviewed where applicable. (Unchanged.)
- [x] `git diff --check` passes.
