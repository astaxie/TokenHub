# Time and cache pricing

## Current behavior

Model and Provider model pricing periods support `weekdays` (0 = Sunday, 6 = Saturday), IANA timezones, RFC3339 effective ranges, and overrides for input, cache read, generic/5-minute/1-hour cache writes, and output. Omitted weekdays mean every day. Overnight windows belong to their starting weekday. Boundaries include the start and exclude the end; identical start/end clocks mean the entire selected day.

Configure no more than 64 periods. Overlapping weekly windows are rejected when their effective ranges overlap. Such ranges must use one timezone. Defaults cover times outside the configured windows. An omitted period price inherits its default; an explicit zero is free.

The Model Directory cache-read field now preserves explicit zero through save and reload. HTTP model PATCH preserves omitted prices. Use `cache_read_price_usd_per_1m: null` to restore legacy estimation, or `metadata.cache_read_price_configured: "false"` with a zero price. Updating unrelated metadata preserves the configured-free state. Cache-write PATCH accepts zero as free and null as inherited. Token quotas and TPM continue to count actual tokens independently of price discounts.

Tenant legacy pricing remains tied to admission. Routed Provider costs capture the Provider model configuration before each attempt, so an in-flight edit cannot change that attempt's cost. Missing Provider prices remain explicit in the new evidence instead of inventing a known cost.

## Provider schedules and linked public pricing

In **Provider Channels → Model mapping**, open **Time-based prices** for an imported model. Keep the ordinary input, cache-read and output costs as defaults, then add windows with an IANA timezone and local start/end times. Input is the cache-miss rate; cache read is the cache-hit rate. Advanced settings expose weekdays, RFC3339 effective dates and cache-write overrides. Empty overrides inherit the default, while `0` explicitly means free. Saving costs confirms the displayed base rates and saves the complete schedule together. The existing non-overlap, 64-period and overnight rules above still apply.

For a chat model in **Model Directory**, choose **Follow a selected upstream model** as the pricing mode and select an active, confirmed chat model from an active Provider. Confirm the source costs in Provider inventory first, including any intentionally free prices. The source is a named pricing reference: all routes for this public model use its policy, even when routing or failover selects another Provider. Other modalities continue to use custom pricing.

The source's complete token policy is read once at request admission, including all six token rates, configuration flags and time windows. Later source edits affect new requests only. In-flight requests and historical charges keep their captured values. Public model custom rates remain stored so switching back to custom pricing restores them. Catalog labels identify linked pricing instead of presenting those inactive custom rates as current prices.

The admin model API stores the choice in `metadata.pricing_mode` (`custom` or `provider`) and `metadata.pricing_provider_model_id`. An omitted mode preserves custom behavior. Invalid source configuration is rejected on save. If the selected source is later removed, disabled, made incompatible or loses price confirmation, new requests fail with HTTP 503 `model_pricing_source_unavailable` before quota admission; there is no silent fallback to zero or the stored custom prices. Restore the source or switch the public model back to custom pricing. Source identity is retained in administrator pricing evidence and is not exposed as supplier metadata in ordinary-user model views.

Before downgrading to a binary that does not support linked pricing, switch linked models to custom pricing and verify the intended rates. Older binaries ignore the source metadata and would charge the stored custom prices. Unavailable sources do not remove a model from discovery: scoped model responses report `pricing_available: false` and omit unavailable price fields, while direct requests fail as described above.

Provider attempt costs still use the actual routed Provider's separate attempt-time snapshot. Consequently, linked customer pricing does not imply zero margin across different routes, retry attempts or a pricing boundary between admission and dispatch. Exact shadow cards remain independent comparisons and do not change actual customer charges. This feature follows administrator-maintained upstream policies; it does not fetch official prices, settle supplier invoices, or guarantee supplier-bill equivalence.

## Exact shadow pricing

Platform administrators can open **Billing → Exact pricing and shadow comparison**, select a tenant model or Provider/model pair, enter decimal-string rates and time windows, preview a specific instant, and publish a new immutable shadow version. Preview success is required before publishing from the form. Changing the form invalidates that preview. Select at least one weekday in each form window.

Shadow rates do not replace current charges or reserve budget. They record comparisons for new requests. Legacy configurations are identified as `legacy_float_configuration`; converting them to decimal strings does not create historical exact-price evidence. Adapter usage currently remains unverified for field presence and provider charging-time rules. Contradictory usage, missing rates, missing usage, or uncertain delivery produces pending evidence. No supplier reconciliation claim is implied.

Rates allow at most 18 integer digits and 12 fractional digits. Charges sum exact rational components before rounding once to 12 decimals using half-even. Currency conversion uses the unrounded sum. Missing FX leaves the original-currency amount available and USD absent. Tenant cards use USD. All six tenant rate fields are currently required; a distinct not-applicable category is not yet supported.

Administrator-only endpoints:

| Method | Path | Purpose |
| --- | --- | --- |
| GET, POST | `/api/admin/billing/rate-cards` | List or publish immutable shadow cards |
| POST | `/api/admin/billing/preview` | Preview `{card, at, usage, exchange_rate}` |
| POST | `/api/admin/billing/exchange-rates` | Publish `{currency, rate, source, effective_from?}`; one original currency unit equals `rate` USD |
| GET | `/api/admin/billing/evidence/{request_id}` | Read admission, prepared attempts, and shadow settlement evidence |

A card contains `kind` (`tenant` or `provider`), `target` (model name or `provider_id:upstream_model`), `currency`, `source`, optional `effective_from`, `rates`, and optional `periods`. Rate keys are `input`, `cache_read`, `cache_write`, `cache_write_5m`, `cache_write_1h`, and `output`. Periods combine the schedule fields above with a `rates` override object. The latest applicable effective time wins; immediate publications sharing a database timestamp use the card revision. Existing snapshots retain their original version. FX selection is frozen with each Provider attempt. Publishing a rate or FX version records an administrator audit event.

New evidence captures project/key IDs and names, user/team/cost-center IDs, UTC admission day/month, and per-attempt Provider/resource identity, prices, FX, upstream request ID and outcome. It stores no prompt, response body or credentials. A prepared attempt without completion evidence means possibly sent; it must not be automatically retried or treated as free. Shadow settlement is committed in the existing request settlement transaction, with one base record per server request ID.

## Rollout and remaining work

Schema expansion 4 adds `metering_entries` and an index without rewriting historical usage or baseline migrations. Runtime compatibility requires schema 4; normal startup upgrades older databases. Restore/rollback must preserve the evidence table and use a compatible binary. Evidence currently has no automatic retention cleanup.

This release is a pricing and shadow-evidence increment. Durable all-scope money reservations, active exact charging, protocol field-presence evidence, crash recovery and the 24-hour manual queue, immutable adjustments, ordinary-user evidence views, not-applicable categories, and links to existing reconciliation workflows remain follow-up work. The reservation rounding helper is tested but is not an active admission control. Background transports that bypass the routed attempt loop do not yet capture equivalent per-attempt evidence. No production PostgreSQL concurrency or supplier-bill equivalence has been validated by this increment.

Model price updates reject non-finite or negative base prices. Legacy Provider zero values without configuration evidence remain unknown per usage category, including inherited cache-write prices; an explicit shadow card or time-window override can declare a free rate. Missing legacy prices leave `legacy_usd` empty even when an exact card supplies a known shadow charge. `tokenhub db verify` validates the expanded schema, including the evidence table and index, while adoption still checks the unchanged historical baseline.

## Cost statements

Platform administrators can open statements from Billing, public model rows, or Provider model cost settings. Choose a date range (exclusive end, up to 93 days) and time zone, preview, then export CSV. Export uses the exact preview payload; changing filters clears it. Statements do not confirm agreement or payment.

Choose USD, CNY, JPY, or RUB as the reporting currency. For a non-USD currency, enter a positive decimal exchange rate in the direction **1 USD = N reporting-currency units**; USD always uses 1. The form accepts the decimal separator used by the selected application language, without digit-grouping separators; stored rates and API values use a decimal point (`.`). The browser remembers the currency and the manually entered rate for each currency. No live exchange-rate feed is used. Changing the currency or rate clears the preview, and CSV exports retain the preview's currency, rate, original amounts, and converted amounts.

When a recorded USD amount is known, reporting conversion applies the selected manual rate even if the original currency matches the reporting currency. If USD is absent, a known original amount is reused only when its currency matches the reporting currency; otherwise the converted amount remains unknown. Calculations use exact decimal arithmetic, and values and totals are rounded half-even to 12 decimal places, with totals summed before rounding. Original-currency amounts and existing evidence remain available. Entering a reporting rate does not supply missing historical evidence or remove existing unknown-count and margin restrictions. Converted local estimates and supplier totals remain separate by source. This reporting choice does not rewrite historical charges, change USD accounting or quotas, or update legacy pricing cards.

Customer statements require a customer label and explicit project selection. The label does not create a tenant or grant access. Projects, captured teams and API keys provide detail; exports omit supplier identities and procurement prices. Historical team attribution uses admission snapshots.

Provider statements include individual attempts and retries. Local estimates and supplier amounts are separate source/currency totals, never additive. Supplier rows retain external identifiers, quantity/unit, original currency and time zone. Overlapping records retain their full amount and are marked, not prorated. Without allocation evidence, supplier bills cannot be assigned to customer projects.

Estimated margin uses recorded customer charges minus local costs of the same requests, including cross-month retries; it is not net profit or cash balance. Unknown cost, missing FX, incomplete historical evidence or unfinished attempts suppress the margin number. Supplier totals do not replace request costs. Shadow rate cards do not change actual customer charges. Historical prices are displayed only when they explain recorded amounts; old rows without snapshots use completion time and remain marked incomplete. Legacy zero provider cost is unknown, not retail price or proof of free service; explicit zero-price evidence remains zero. Request charging and confirmation/dispute/payment workflows are unchanged.

The read-only POST /api/admin/billing/statements endpoint is platform-admin-only. JSON fields: side (tenant/provider/margin), from, to (YYYY-MM-DD), timezone, customer, project_ids, and optional provider_id, resource_id, model. Tenant requires customer and projects; tenant/margin reject supplier filters. Provider model filters use upstream names, others use public names. Results exceeding 10,000 rows fail instead of truncating; narrow the range or filters.

Optional JSON fields `display_currency` and `display_exchange_rate` request reporting conversion; the rate is a decimal string using the USD-to-reporting-currency direction above, with at most 18 integer digits and 12 fractional digits and no exponent notation. Omitting both preserves the existing response. With conversion selected, the response adds `conversion` (`currency`, `usd_exchange_rate`), per-row `display_amount` when known, `display_totals` keyed by source, and `display_estimated_margin` when the existing margin is known. The original amounts, totals, and `estimated_margin_usd` are preserved.

External billing records snapshot Provider and resource attribution at ingestion. Legacy rows are backfilled once, before a connector is changed or deleted and before a provider statement is generated, using the attribution available at upgrade time. Reimport preserves the original snapshot; changes made before upgrade cannot be reconstructed. Period filtering excludes non-instantaneous records ending exactly at the start boundary before applying the row limit. Reconciliation fails with `reconciliation_provider_cost_unknown` when a legacy zero has no cost evidence; explicit zero requires a known-cost projection or matching persisted versioned price and zero-charge evidence. Unknown cost cannot match a zero supplier bill.

## Context tier pricing

For chat models using custom client prices, context tier pricing charges the full request at one of six absolute USD/1M rates selected by the request's input context length. Enable it in the model pricing form with **Context tier pricing** and provide `metadata.context_tier_prices_usd`:

```json
{"tiers":[{"name":"standard","up_to_tokens":32000,"rates":{"input":"1","cache_read":"0.1","cache_write":"1.25","cache_write_5m":"1.5","cache_write_1h":"2","output":"4"}},{"name":"long","up_to_tokens":0,"rates":{"input":"4","cache_read":"0.4","cache_write":"5","cache_write_5m":"6","cache_write_1h":"8","output":"16"}}]}
```

Set `metadata.context_tier_pricing_enabled` to `"true"` to activate the tiers. Tier bounds are strictly increasing `(previous, up_to_tokens]`, at most 32 tiers, and the final tier must use `up_to_tokens: 0` as the unbounded fallback. Every tier must declare all six non-negative decimal rates. Time-window prices are applied first, then the selected tier overrides all six rates; pricing mode `provider` cannot combine with context tiers. Tier selection uses normalized `prompt_tokens` (including cached input), never `total_tokens`, so a longer output cannot push a request into a more expensive tier. When upstream usage is invalid or `prompt_tokens` is missing while output tokens and the admission-side input estimate are present, the request fails closed on the highest tier and records `usage_unverified_tier_fallback`.

Admission snapshots, shadow settlement, billing preview, and statement recomputation share the same tier selection and freeze the tier configuration at admission time. The matched tier is recorded as `pricing_tier` on usage, `price.context_tier` in statement evidence, and `tier` in shadow settlement.

## Supplier procurement context tiers

Procurement cost uses supplier-provided context tiers first when the Provider model catalog metadata declares them (`pricing_tiers` or embedded `reference_token_prices.tiers`, including `prompt_tokens_gt`, `input_tokens_lte`/`input_tokens_gt`, `input_length_label`, and `service_tier` variants). Catalog entries in a currency other than USD are ignored. If the upstream reports `service_tier`/`pricing_tier` in its usage response, that feedback selects the matching supplier service tier and context length chooses the tier inside that group; otherwise `standard` is used when present. Missing categories inherit from `reference_token_prices` or the tier's cache-write base.

When a supplier provides no tiers, procurement cost falls back to TokenHub's own context tier configuration on the Provider model (`context_tier_pricing_enabled` and `context_tier_prices_usd`), and then to the ordinary base/time-window rates. Client-facing tier rates on public models never override supplier procurement tiers.
