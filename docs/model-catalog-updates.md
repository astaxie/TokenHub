# Model Catalog Updates

Language: English | [简体中文](zh-CN/model-catalog-updates.md) | [日本語](ja/model-catalog-updates.md)

Catalog reviews add upstream model offers and record access, retirement, compatibility, and pricing boundaries. Catalog inclusion lets administrators discover an offer; it does not establish call support, account entitlement, live health, or production deployment.

## December 25, 2026 · Claude 5.6 and year-end migrations

**Check existing routes first.** Migrate the following OpenRouter previews (`google/gemini-2.5-pro-preview`, `google/gemini-3-pro-image-preview`, `google/gemini-3.1-flash-image-preview`, `google/gemini-3.1-flash-lite-preview`) before December 28. Tencent Hy personal plan retires `hy3`, `hy3-preview` and `hy3-202608` on December 30. Check OpenRouter routes to `mistralai/codestral-2508` and `microsoft/phi-4` before December 31. Migrate Together Serverless `Qwen/Qwen3.7-Max` and `Qwen/Qwen3.6-Plus` before January 4, 2027. Migrate both regular and Pro DeepSeek R1, V3 and V3.1 Terminus offers on SiliconFlow China before January 8. StepFun China listed December 24 as the estimated end of two pay-as-you-go speech models. Confirm their actual availability.

**Direct Claude chat.** `claude-opus-5-6`, `claude-sonnet-5-6` and `claude-fable-5-2` have a 1M context window and 128K output limit. Use `reasoning_effort` with always-on thinking. Choose `auto` or `none` for tools and omit sampling parameters. Keep prior messages, system prompts and tools unchanged. Check 30-day data retention and zero-retention eligibility before switching to Opus 5.6 or Fable 5.2. Discard partial output on schema enforcement failures.

The gateway checks native Claude routes before reserving provider capacity, unless a plugin can transform or handle the request. A forced tool choice requires a nonempty tools list. A local rejection does not consume the shared provider request limit when this preflight runs.

If the Claude adapter rejects a model’s token budget, thinking settings or tool choice locally, the gateway can try another compatible route. The rejection does not count as a provider failure.

**Check the channel before publishing.** Kimi Code `k3.2-flash`, Ark plan `kimi-k3.2-flash` and OpenRouter `moonshotai/kimi-k3.2-flash` are separate listings. Direct pay-as-you-go access requires separate confirmation. Verify the endpoint and billing contract for new restricted, hosted and media offers. Starting January 12, 2027, eligible Gemini 4 cache writes cost 1.25 times the service tier input rate and reads cost 0.05 times that rate. This update records the terms only. Review imported capabilities, costs and existing routes after refresh. Configured rates stay unchanged. [Claude](https://platform.claude.com/docs/en/release-notes/overview) · [Gemini](https://aistudio.google.com/docs/caching#gemini-4-caching-pricing-changes) · [Tencent](https://cloud.tencent.com/document/product/1823/130060) · [Together](https://docs.together.ai/docs/deprecations) · [SiliconFlow](https://docs.siliconflow.cn/docs/release-notes/overview) · [OpenRouter](https://openrouter.ai/api/v1/models)

## December 20, 2026 · DeepSeek direct API

Use `deepseek-flash` for V4.1 Flash 1214. The official API still accepts `deepseek-v4-flash` and `deepseek-v4-flash-vision-exp` at current Flash rates. It discontinued `deepseek-chat` and `deepseek-reasoner` on July 24. New routes to those IDs are blocked in the official catalog and on direct `deepseek` providers at `https://api.deepseek.com` even without a catalog ID. Migrate existing routes explicitly. For Chat, set `reasoning_effort` to `none` for the former or `high` for the latter. Independent hosts retain their own policies. Pin an independent resource if its pool could fall back to an official endpoint that has retired the model.

Refresh the catalog and check existing inventory before importing the updated declarations. Reimport can replace configured costs, so record prices and verify them afterward. Jev accepts JSON output and automatic tool selection. Chat uses `response_format` and requires `logprobs: true` with `top_logprobs` (0–20). Disable thinking to force a function. Responses uses `text.format` and accepts `top_logprobs` on its own.

In Chat and Responses, Jev skips DeepSeek when `tool_choice` is `required` and the request includes `deepseek_web_search` or `deepseek_read_url`. The [web tools API](https://api-docs.deepseek.com/guides/web_tools/) treats this choice as `auto`.

For direct DeepSeek routes with Jev, use `max_tokens` for Chat and `max_output_tokens` for Responses. Chat rejects `max_completion_tokens`. DeepSeek Responses is stateless. A bound continuation with `previous_response_id` returns HTTP 409 before dispatch. Resend the full history in `input` without that ID.

Flash clamps `top_p` to at least 0.95 while thinking and uses 1.0 otherwise. Pro uses 0.95 while thinking with tools enabled and 1.0 while thinking without tools. Outside thinking mode Pro uses the supplied value, defaulting to 1.0. [DeepSeek](https://api-docs.deepseek.com/quick_start/pricing/) · [Chat](https://api-docs.deepseek.com/api/create-chat-completion/) · [Responses](https://api-docs.deepseek.com/api/create-response/) · [Changelog](https://api-docs.deepseek.com/updates/)

## December 19, 2026 · Gemini Helium and audio migrations

The direct Google chat adapter accepts text and inline images for `gemini-helium`. Set `reasoning_effort` to `minimal`, `low`, `medium`, `high` (default), or `xhigh`. A single request supports up to 65,536 tokens of thinking and output within the shared 1,048,576-token window. Longer generations require native continuation. Vertex access depends on enterprise verification and region. New Google API projects should use Carbon in place of Argon. [Google release notes](https://aistudio.google.com/docs/changelog#12-18-2026) · [Vertex access](https://docs.cloud.google.com/gemini/platform/models/gemini/helium)

China Step Plan retired `step-router-v1` at 12:00 Beijing time on December 22. Choose `step-5` or `step-3.7-flash` according to account access and adapter support. China Step Plan retired `step-5-preview` on December 18. Pay-as-you-go access has a separate lifecycle. Before December 31 (UTC+8), remove the `-preview` suffix from StepAudio 3 Chat, Realtime, Gen and Music requests. Music uses `model_id` and the other three use `model`. Google now lists January 30, 2027 for both Gemini 2.5 preview TTS models. [Step Plan](https://platform.stepfun.com/docs/zh/announcements/step-router-v1-retirement) · [Step 5 Preview](https://platform.stepfun.com/docs/zh/announcements/step-5-preview-retirement) · [StepAudio](https://platform.stepfun.ai/docs/en/announcements/stepaudio-3-release) · [Google dates](https://aistudio.google.com/docs/deprecations)

DeepSeek serves `deepseek-flash` with V4.1 Flash 1214. Tencent personal plan documentation lists different versions for its direct-supply alias. Check the explicit 1214 ID when the version matters. Kimi Code recommends `k3.1-pro` for `k3` and `k3-256k` without a confirmed cutoff. TokenHub lists `k3.1-pro`, `k3.1-pro-highspeed` and the new Step Plan `step-5` entries for reference only. New routes for these entries are blocked pending adapter validation. Check plan limits before switching upstream. New media, decision and hosted offers marked catalog-only require separate validation. Confirm the account's billing units before publication. [DeepSeek](https://api-docs.deepseek.com/quick_start/pricing/) · [Kimi Code](https://www.kimi.com/code/docs/en/kimi-code/models.html)

## December 12, 2026 · GPT-6.3 Astra

The OpenAI API catalog lists `gpt-6.3-astra` with a 1,050,000-token context window, up to 922,000 input tokens and 128,000 output tokens. Standard reference prices per million tokens (input / cached input / output) are $8 / $0.40 / $40 through 272,000 input tokens. Above that threshold the entire request uses $16 / $0.80 / $60. The catalog keeps these reference bands separate from configured billing. Responses supports native audio and the `video_read` tool. Its persistent reasoning beta requires the `clock` tool and a 24-hour deadline, with reasoning effort omitted. Active publication of this API-key catalog offer requires separate validation. [Model card](https://developers.openai.com/api/docs/models/gpt-6.3-astra) · [Persistent reasoning](https://developers.openai.com/api/docs/guides/persistent-reasoning)

Refresh the connected Codex account's model list to discover Astra if the account is eligible. TokenHub uses Codex client version 0.177.3. The first refresh after a version change fetches the full list and later refreshes reuse its ETag. Codex reports its own limits and reasoning levels. Automatic probes prefer GPT-5.6 Luna when eligible, then use the first account model with a compatible reasoning level. Explicit model choices are validated as supplied. The account test offers only fixed reasoning levels supported by the probe and all selected accounts. If the accounts have no common level, select a single account or another model. The ChatGPT direct-token connection continues to discover models through its account API. [Codex release and bundled catalog](https://github.com/openai/codex/releases/tag/rust-v0.177.3)

## 2026-12-07 update

Gemini Developer API now redirects the Gemini 2.5 Pro and Flash IDs to Gemini 3.8 Flash and Gemini 3.5 Flash-Lite. Argon is scheduled to redirect to Carbon on December 15. The Developer API aliases use the destination rates. Vertex retirement dates apply to Vertex deployments. Publish new routes using the replacement IDs. Review existing routes, request parameters, and configured costs before migration. [Google](https://aistudio.google.com/docs/changelog#12-01-2026) · [Vertex](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/model-versions)

The catalog records the Tencent Hy4 Preview and DeepSeek direct-supply migration conditions, Claude Sonnet 4.5 retirement, and regional Alibaba Token Plan aliases. The admin console shows the announced redirect time and the provider’s eligibility conditions. New Gemini Live, MiniMax M4, GLM-5.4, Qwen4 35B A3B, Step 5, and Amazon Ergo offers are visible as catalog candidates. The new entries require separate endpoint and account validation before active route publication. Subscription credits and regional currency rates remain attached to their offers.

## 2026-11-19 update

The catalog adds Gemini 4 Carbon, Hydrogen, and Neon, GPT-6.2 Astra and Sol, Qwen4-Max, and new decision, transcription, image, and video entries. Check the Provider entry for regional access, subscription credits, and current reference prices. Models marked `call_support=unsupported` can be discovered in the catalog and cannot be published as active routes.

The direct Gemini chat adapter accepts text and inline images. Carbon and Argon allow up to 32,768 tokens per non-streaming request and 65,536 when streaming. Hydrogen and Neon allow up to 65,536 in either mode and support the `xhigh` thinking level. All four share a 1,048,576-token input and output window. Longer generations require the upstream continuation workflow. [Gemini long decode](https://aistudio.google.com/docs/long-decode)

For multi-turn Gemini chat, keep the assistant message and its opaque `reasoning_signature` when sending the next request. For streaming, collect the signature delta before replaying the complete message. [Google thought signatures](https://aistudio.google.com/docs/thought-signatures?generate-content=true)

## Magpie subscription and account presets (2026-10-24)

The Provider catalog now has 172 entries. Twelve API-key presets were added from [Magpie's pinned preset inventory](https://github.com/yetone/magpie/blob/d7ad3f2a3eea4fadc6f7131bf8b0957024892ba1/internal/provider/presets.go): Qianfan personal and enterprise Token Plans, Huawei Cloud MaaS Token Plan, Volcengine Coding and Agent Plans, Qwen AI Token Plan, Kimi Code Global, Tencent enterprise Token Plan Global, ClinePass, Ollama Cloud account models, Command Code API, and Nous Portal API. Existing StepFun Global Step Plan and other regional plans remain available.

Select the exact plan and region before adding its key. Qwen AI and Alibaba Cloud Bailian use different hosts and keys. Versioned Qianfan, Huawei, Tencent, and Volcengine paths are preserved without appending `/v1`. Text requests use the OpenAI-compatible adapter; this addition does not claim the plans' image, video, or embedding operations. Command Code Go accounts use the subscription adapter instead of the Provider API preset.

Plan seeds are candidate IDs from the pinned source. They do not prove account entitlement, context limits, or pricing. Kimi Global, Ollama Cloud, Command Code API, and Nous API begin with an empty candidate list and use account model discovery. The separate Ollama Cloud entry avoids copying the existing local-model reference library. All new seeds omit prices and unverified limits; configure current costs before publishing. Public catalog refreshes retain these plan endpoints and account-only entries.

Maintain the pinned facts in `tools/magpie-provider-presets.mjs`, run `node tools/sync-magpie-provider-presets.mjs`, then `node tools/generate-builtin-provider-plugins.mjs`. The source commit and MIT attribution accompany the catalog. The bundled OAuth/subscription adapters run directly inside TokenHub; see [Deployment](deployment.md) for the Node runtime requirement.

## 2026-10-16 update

This update refreshes lifecycle and conditional-price evidence, adds region- and plan-specific offers, and extends the basic native Gemini contract for `gemini-4-argon`. It includes domestic Kimi and GLM coverage, Alibaba and Tencent subscription catalogs, Voyage text embeddings, and candidates for specialized operations. A discovery in this review is not necessarily a new release; source update dates and model release dates remain distinct.

- **Lifecycle dates:** MiniMax M2.5/M2.7 PAYG offers stop accepting new users on October 19 and retire on November 18, 2026. The corresponding subscription aliases instead redirect to `MiniMax-M3.1-Flash-Preview` from October 19 and remain accepted. Perplexity Agent retirement applies only to the named Agent offers. The new GPT-4 snapshot notices apply to exact official OpenAI offers; they do not retire third-party deployments or every similarly named alias. See the [MiniMax notice](https://platform.minimax.io/docs/guides/models-intro), [Perplexity changelog](https://docs.perplexity.ai/docs/resources/changelog), and [OpenAI deprecations](https://developers.openai.com/api/docs/deprecations).
- **Date precision:** An announcement with only a calendar date is stored as `shutdown_date`, without an invented `shutdown_at` or vendor timezone. The backend and UI use the same conservative cutoff: 36 hours after that date's 00:00 UTC, when the calendar day has ended across civil timezones. This is TokenHub's boundary for new-route checks and status presentation, not an official shutdown instant or a promise that calls work until then. Date-only notices retain their calendar date and say that the timezone is unpublished. A future `redirect_date` is shown as a planned redirect; it does not disable the alias.
- **Regional lifecycle:** Bedrock Legacy/EOL evidence records the affected regions and dates as advisory metadata. It is not a global retirement rule for the base model, a cross-region inference profile, or the original vendor's API. Verify the actual deployment region and account access against the [AWS lifecycle table](https://docs.aws.amazon.com/bedrock/latest/userguide/model-lifecycle-legacy.html).
- **Native Gemini scope:** This update added a shared 1,048,576-token context window for `gemini-4-argon`, with `low`, `medium`, and `high` thinking levels. For the current per-request limits, see the November 19 update above.
- **Costs and plans:** MiniMax M3 retains input-length and Standard/Priority tiers, with China CNY and global USD quotes kept separate. Alibaba/Tencent Credits or points and personal-plan usage restrictions remain attached to the relevant offer. OpenAI Ultrafast and Gemini launch/future prices are conditional references; this update does not install tier selection, a promotional clock, currency conversion, or automatic metering at those prices. Unknown, zero, trial, and subscription reference values do not establish free usage. Confirm the applicable account costs before publishing a new route; existing configured costs and request snapshots are preserved. Sources include [MiniMax pricing](https://platform.minimax.io/docs/pricing/overview), [Alibaba personal plans](https://www.alibabacloud.com/help/en/model-studio/token-plan-personal-overview), [Tencent plans](https://cloud.tencent.com/document/product/1823/130659), and [Ultrafast](https://developers.openai.com/api/docs/guides/ultrafast-mode).
- **Catalog-only operations:** Dedicated Agent/Decisions APIs, realtime audio, OCR/Parse, contextualized or multimodal embeddings, and other entries marked `call_support=unsupported` remain visible candidates that cannot be published as new active routes. Standard chat or text-embedding support does not validate those request contracts or native billing units. The China MiniMax preview also remains catalog-only while compatibility with the configured endpoint is unverified. The update does not establish real-account entitlement, successful upstream inference, actual billing, or production readiness.

## 2026-10-10 review scope

The update covers the standard model templates, official Provider catalogs, and generated built-in Provider plugin catalogs. It includes OpenAI GPT-6 Sol/Luna and newer media offers; Claude 5.5 and Fable 5.1; Gemini 3.8 and Embedding 2; Qwen 3.8, text retrieval, images, and realtime models; DeepSeek V4.1 Flash; Grok 4.7 and Imagine; MiMo V2.6; Doubao Seed 2.1; Mistral Large 4; Cohere Embed 5/Rerank 4; Voyage Rerank 3; and reviewed Kimi, GLM, MiniMax, and StepFun offers. A model can appear under several regions or subscription providers, so Provider entries and unique model templates are different counts.

The standard candidate templates also include OpenAI `text-embedding-3-small` and `text-embedding-3-large`. Amazon Nova 2 Sonic and Nova Multimodal Embeddings are catalog-only (`call_support=unsupported`); Bedrock native inference and billing support still require separate validation.

This review also retains evidence for earlier offers that are deprecated, retired, or redirected. It does not automatically rename models, move routes, change saved costs, or deploy a production release.

Newly listed image, audio, video, and live-session offers are catalog-only where marked `call_support=unsupported`. This update adds no new media or realtime protocol adapter. Existing media integrations retain their own support scope; see [Media APIs](media-apis.md). Embedding and reranking support remains limited to the validated text contracts described in [Text Embeddings](embeddings.md) and [Text Reranking](rerank.md).

## What administrators see

Provider selection, model creation, and the Provider inventory show notices for preview access, subscription or special access requirements, retirement dates, replacement IDs, redirected aliases, unsupported operations, and prices that require confirmation. Timestamps are rendered in the selected UI locale and local timezone; date-only notices keep the published calendar date without timezone conversion.

- `active` describes the upstream offer. It does not guarantee that a particular account can call it.
- `preview` retains the upstream preview status. `restricted` or an access requirement identifies a named plan, approval, or special entitlement.
- `deprecated` requires migration planning. A valid `shutdown_at`, or the conservative cutoff for `shutdown_date`, becomes a new-route restriction when reached.
- `retired` prevents publishing a new active route to that exact official offer.
- `redirected` means the upstream accepts the old name but serves another model. It is not automatically treated as an unavailable endpoint.
- `call_support=unsupported` prevents publishing a new active route even when the model remains visible in the catalog.

Lifecycle policy is matched by the Provider's `catalog_id` and the exact upstream model ID. An official API retirement is not applied globally to a third-party host or a self-hosted copy with a similar name. Existing published routes are not automatically disabled or migrated. Unrelated edits that preserve an existing route's target and status remain allowed; changing the target or re-enabling a route runs publication checks again. Existing runtime capability checks still apply.

Standard templates retain their source `provider_catalog_id` and `provider_model_id`. If either identifies a different offer from the selected Provider catalog and upstream ID, inherited lifecycle annotations do not restrict that deployment. An exact match in the selected Provider catalog still applies its own lifecycle policy. DeepSeek temperature requests remain accepted; the thinking-mode qualification is descriptive metadata, not a parameter-admission restriction.

Catalog imports also retain their source catalog and model IDs. Legacy catalog inventory without provenance uses only the current exact-match catalog lifecycle policy, so changing a Provider to an independently hosted catalog does not carry over an old official retirement notice. For an exact match, current lifecycle and call-support annotations replace earlier advisory fields, including restrictions that have been withdrawn. This response overlay does not rewrite stored annotations, configured costs, or existing routes.

Declared `reasoning_effort_options` also participate in Chat request admission, including older imported inventories. Jev checks the requested effort value for both Chat and Responses, so an incompatible Claude candidate does not stop a request that another candidate can serve. Declared compatibility aliases remain accepted, while inventories without declared effort options retain their prior behavior.

Jev also checks a declared positive `max_output_tokens` limit for Chat and Responses candidates. Requests above that per-response limit skip the candidate even when its total context window is large enough; missing or malformed limits preserve existing eligibility.

## Confirm upstream costs before publishing

The catalog's price fields are reference data, not a supplier bill or an automatic update to saved Provider costs. A missing or zero reference price does not mean free usage. Prices can depend on region, subscription, context tier, time window, cache type, image quality, resolution, seconds, characters, or search units.

When a Provider inventory item is marked `pricing_status=unverified` and has no configured positive input/output cost or explicit confirmation, publication of a new active route is blocked. Open that Provider's model inventory, verify the account's actual price and billing unit, enter the upstream costs, and save. Saving reviewed costs marks them as configured. If the actual price is zero, enter and save zero deliberately after verification; leaving an unverified catalog zero untouched is not confirmation. Retrieval models also require the relevant token or search-unit price and their existing pricing confirmation checks.

A positive number can still be only a catalog reference. If `pricing_status=unverified` and `catalog_price_reference=true`, that number alone does not satisfy new-route cost confirmation. The reviewed GPT-6 entries retain verified short-context reference rates, but requests above 272,000 input tokens use another tier. Verify the applicable costs and explicitly save them as `pricing_status=configured` to clear this restriction. The advisory overlay does not replace an existing inventory item's configured positive costs or copy these pricing flags onto it.

For an exact match to a currently unverified catalog entry, a legacy inventory item with zero input/output costs and no pricing-status or explicit confirmation also receives the unverified notice during listing and new-route checks. This overlay is not persisted and does not change existing route billing. Saved positive costs and explicitly configured costs remain intact. Inventory outside that exact catalog match is not retroactively audited. Keep tenant prices separate from upstream costs. The refresh does not convert CNY to USD, flatten peak/off-peak or long-context tiers, reuse PAYG prices for a subscription, or convert image/second/character charges into token prices. Structured pricing notes describe the upstream terms; they do not install a new billing formula. Confirm support for the required unit before publishing.

Saving the full token-cost form persists `pricing_status=configured` as explicit confirmation of the displayed input, output, and cache-read token rates, including zero. Publication checks and provider metering snapshots both honor that confirmation. Cache-write rates retain their separate configuration flags and inheritance rules; native-unit rates still require their own prices. Unconfirmed legacy zero values remain unknown, and earlier request snapshots are not repriced after confirmation.

The compact retrieval editor retains its separate input/native-unit confirmation contract; it does not confirm hidden output or cache-read prices.

## Metadata reference for maintainers

Catalog model `metadata` is transported as string values. Serialize structured evidence as JSON strings; it is descriptive unless code explicitly consumes the field.

| Field | Meaning and maintenance rule |
| --- | --- |
| `upstream_source`, `verified_at` | Primary source URL and verification date (`YYYY-MM-DD`). Record the source that owns the ID and parameters. |
| `catalog_reviewed_at` | Review marker used to retain that exact model entry when a later public catalog refresh contains stale data. Re-review marked entries when upstream facts change. |
| `availability`, `access_requirement` | `active`, `preview`, or `restricted`, plus any required plan or approval. Do not infer subscription access from PAYG availability. |
| `lifecycle_status`, `lifecycle_source` | `active`, `deprecated`, `retired`, or `redirected`, supported by an official notice for the specific Provider offer. |
| `shutdown_at`, `shutdown_date`, `replacement_model` | Use RFC 3339 with an explicit offset only for a published instant. Otherwise retain `shutdown_date` (`YYYY-MM-DD`) and the unknown timezone; backend/UI use the 36-hour conservative rule above. Preserve the exact replacement ID. |
| `redirect_at`, `redirect_date`, `replacement_note` | Planned upstream redirection and its conditions, preserving timestamp or date-only precision. A future date is a plan, not a completed redirect or an unconditional call failure. |
| `new_user_restriction_date`, `regional_lifecycle_status`, `regional_legacy_date`, `regional_eol_date`, `lifecycle_regions` | Keep new-account restrictions and region-specific Legacy/EOL evidence separate from global retirement. Regional fields are advisories, not an unconditional publication block. |
| `call_support`, `support_note`, `call_support_scope` | Use `unsupported` for catalog-only operations; describe the missing contract or a scope such as `text-only`. Omitting the flag is not an account or integration test result. |
| `pricing_status`, `pricing_source`, `pricing_note` | `reference` for usable catalog reference prices, `unverified` when an operator must configure costs, and `configured` after explicit operator review. Preserve source and conditions. |
| `catalog_price_reference` | `true` means a populated price is only a reference. Combined with `pricing_status=unverified`, even positive input/output prices require explicit cost confirmation before a new active route can be published; saving as `configured` clears that restriction. |
| `original_currency`, `original_unit`, `original_prices` | Original quoted currency, billing unit, and structured prices. These are evidence, not implicit currency conversion. |
| `pricing_tiers`, `pricing_schedule`, `reference_token_prices` | Conditional or promotional reference prices. Keep their conditions and dates; do not silently write the lowest number as a universal cost. |
| `billing_unit`, native-unit price fields | Distinguish tokens, search units, images, seconds, and characters. A search-unit rate is not a per-million-token rate. |
| `max_input_tokens`, `max_output_tokens`, reasoning and embedding fields | Keep input, output, context, thinking budgets, dimensions, and vector-space identity separate. Omit unverified limits and record uncertainty. |

A catalog refresh preserves reviewed model entries while allowing unreviewed entries and new upstream IDs to refresh. Advisory overlays update lifecycle and support information without overwriting an operator's stored costs or custom metadata.

## Verification and update workflow

1. Inspect all three catalog layers and compare exact Provider IDs, upstream model IDs, regions, and plan types. Preserve unrelated local changes.
2. Read the official model card, API contract, pricing page, and retirement notice. Distinguish a release announcement, a preview, a hosted API offer, and downloadable weights. Resolve conflicting limits against the current API/model page and record remaining uncertainty.
3. Verify modalities, endpoints, thinking controls, tool-history requirements, context/output limits, and billing units. Catalog an unsupported operation explicitly rather than claiming a new adapter exists. Changing an embedding model may require rebuilding the index; matching dimensions alone do not establish vector-space compatibility.
4. Update the standard templates and appropriate official Provider entries. Keep review/source metadata, then regenerate the built-in plugin catalogs with `node tools/generate-builtin-provider-plugins.mjs`. Do not copy official retirements or prices onto aggregator offers automatically.
5. Run the catalog, publication-policy, protocol-contract, and translation checks relevant to the change. Test new and existing route behavior separately, including explicit zero-cost confirmation and unsupported/retired offers.
6. Before enabling customer traffic, verify the real account's region, model entitlement, request parameters, streaming/tool use, metering, and actual price. A local test or PR is not that account verification or a production rollout. Plan any route migration separately.

## Primary sources

These links are the starting points used for the 2026-10-10 review. Per-model metadata carries the more specific source; recheck it before later updates.

| Vendor | Official sources |
| --- | --- |
| OpenAI | [API changelog](https://developers.openai.com/api/docs/changelog) |
| Amazon Nova | [Core inference](https://docs.aws.amazon.com/nova/latest/nova2-userguide/core-inference.html) |
| Anthropic | [Release notes](https://platform.claude.com/docs/en/release-notes/overview) |
| Google | [Gemini changelog](https://ai.google.dev/gemini-api/docs/changelog), [deprecations](https://ai.google.dev/gemini-api/docs/deprecations) |
| Qwen / Alibaba Cloud | [Model releases](https://help.aliyun.com/zh/model-studio/newly-released-models), [China pricing](https://help.aliyun.com/zh/model-studio/model-pricing), [international pricing](https://www.alibabacloud.com/help/en/model-studio/model-pricing) |
| DeepSeek | [Models and pricing](https://api-docs.deepseek.com/quick_start/pricing/), [Chat API](https://api-docs.deepseek.com/api/create-chat-completion/) |
| xAI | [Models](https://docs.x.ai/developers/models), [pricing](https://docs.x.ai/developers/pricing), [Image Quality migration](https://docs.x.ai/developers/migration/imagine-image-quality-nov-2) |
| Xiaomi MiMo | [Models](https://mimo.mi.com/docs/en-US/quick-start/model), [pricing](https://mimo.mi.com/docs/pricing) |
| Doubao | [Models](https://docs.volcengine.com/docs/ark/model-list?lang=zh), [retirement notices](https://docs.volcengine.com/docs/ark/model-deprecation-notice?lang=zh) |
| Mistral | [Models and lifecycle](https://docs.mistral.ai/models), [changelog](https://docs.mistral.ai/resources/changelogs) |
| Cohere | [Models](https://docs.cohere.com/docs/models), [pricing](https://cohere.com/pricing) |
| Voyage AI | [Rerank](https://docs.voyageai.com/docs/reranker), [pricing](https://docs.voyageai.com/docs/pricing) |
| MiniMax | [Models](https://platform.minimax.io/docs/guides/models-intro), [M Plan](https://platform.minimax.io/docs/m-plan/intro) |
| Kimi | [Models](https://platform.kimi.ai/docs/models) |
| GLM / Z.AI | [Model documentation](https://docs.z.ai/guides/llm/glm-5.3) |
| StepFun | [Model migration](https://platform.stepfun.ai/docs/en/guides/model-migration) |
