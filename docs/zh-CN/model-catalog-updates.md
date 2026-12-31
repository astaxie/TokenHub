# 模型目录更新

Language: [English](../model-catalog-updates.md) | 简体中文 | [日本語](../ja/model-catalog-updates.md)

目录核查补充了上游模型，并记录访问条件、生命周期、调用兼容性和价格边界。目录收录用于发现候选模型，不代表已具备调用支持、账号已获授权、上游实时健康或生产环境已上线。

## 2026 年 12 月 25 日 · Claude 5.6 与年末迁移

**先排查存量路由。** 12 月 28 日前迁移OpenRouter 的 `google/gemini-2.5-pro-preview`、`google/gemini-3-pro-image-preview`、`google/gemini-3.1-flash-image-preview`、`google/gemini-3.1-flash-lite-preview`。腾讯 Hy 个人版的 `hy3`、`hy3-preview`、`hy3-202608` 将于 12 月 30 日下线。12 月 31 日还需检查 OpenRouter 的 `mistralai/codestral-2508` 和 `microsoft/phi-4`。2027 年 1 月 4 日前迁移 Together Serverless 的 `Qwen/Qwen3.7-Max` 和 `Qwen/Qwen3.6-Plus`，1 月 8 日前迁移硅基流动中国站的 DeepSeek R1、V3 和 V3.1 Terminus（普通版及 Pro）。阶跃星辰国内按量 API 将 12 月 24 日列为两款旧语音模型的预计停用日，请确认实际状态。

**Claude 直连聊天。** `claude-opus-5-6`、`claude-sonnet-5-6`、`claude-fable-5-2` 的上下文为 1M，输出上限为 128K。使用 `reasoning_effort`，思考始终开启。工具选择只用 `auto` 或 `none`，省略采样参数。保持历史消息、系统提示和工具定义不变。切换到 Opus 5.6 或 Fable 5.2 前请核对 30 天数据保留要求及零保留资格。结构化输出失败时，丢弃已收到的部分结果。

网关在占用供应商额度前检查原生 Claude 路由。若插件可能改写或接管请求，则延后校验。强制选择工具时必须提供非空工具列表。预检跳过的路由不占用共享资源的每分钟请求额度。

如果 Claude 适配器在本地判定模型不支持请求的输出长度、思考设置或工具选择，网关可以尝试其他兼容路由。这类拒绝不计入供应商失败次数。

**核对渠道再发布。** Kimi Code 的 `k3.2-flash`、方舟套餐的 `kimi-k3.2-flash` 和 OpenRouter 的 `moonshotai/kimi-k3.2-flash` 分别收录，不能据此判断官方按量账号有权限。新增的受限、托管和媒体条目须先验证端点和计费。Gemini 4 自 2027 年 1 月 12 日起，符合条件的缓存写入按对应服务档输入价的 1.25 倍计，读取为 0.05 倍。此次只记录计费条件。刷新目录后，核对已导入的能力、上游成本和现有路由，已配置的费率不会自动替换。 [Claude](https://platform.claude.com/docs/en/release-notes/overview) · [Gemini](https://aistudio.google.com/docs/caching#gemini-4-caching-pricing-changes) · [Tencent](https://cloud.tencent.com/document/product/1823/130060) · [Together](https://docs.together.ai/docs/deprecations) · [SiliconFlow](https://docs.siliconflow.cn/docs/release-notes/overview) · [OpenRouter](https://openrouter.ai/api/v1/models)

## 2026 年 12 月 20 日 · DeepSeek 官方直连

V4.1 Flash 1214 请用 `deepseek-flash`。官方仍接受 `deepseek-v4-flash` 和 `deepseek-v4-flash-vision-exp`，按当前 Flash 费率计费。`deepseek-chat` 和 `deepseek-reasoner` 已于 7 月 24 日停用，官方目录会阻止用这两个 ID 发布新路由。使用 `deepseek` 类型直连 `https://api.deepseek.com` 时，即使未填写目录 ID，也会执行此检查。请手动迁移已有路由。使用 Chat 时，前者将 `reasoning_effort` 设为 `none`，后者设为 `high`。独立托管渠道沿用各自的规则。如果资源池可能回退到已停用该模型的官方地址，请将路由固定到独立托管资源。

刷新目录后请核对已有库存。重新导入参数声明可能覆盖已配置的成本，请先记录费率并在导入后复核。Jev 支持 JSON 输出和自动选择工具。Chat 用 `response_format`，指定 `top_logprobs`（0–20）时需设置 `logprobs: true`。强制调用某个函数前请关闭思考。Responses 用 `text.format`，可单独设置 `top_logprobs`。

在 Chat 和 Responses 中，同时指定 `tool_choice` 为 `required` 并声明 `deepseek_web_search` 或 `deepseek_read_url` 时，Jev 会跳过 DeepSeek。原因是[联网工具接口](https://api-docs.deepseek.com/guides/web_tools/)会把该选项视为 `auto`。

使用 Jev 路由直连 DeepSeek 时，Chat 用 `max_tokens`，不接受 `max_completion_tokens`。Responses 用 `max_output_tokens`，上游不保存会话。绑定原路由后若传入 `previous_response_id`，网关会在转发前返回 HTTP 409。请去掉该字段，并通过 `input` 重发完整历史。

Flash 在思考模式下将低于 0.95 的 `top_p` 提升至 0.95，非思考模式固定为 1.0。Pro 在思考模式下启用工具时固定为 0.95，未启用时固定为 1.0。Pro 非思考模式采用传入值，默认 1.0。 [DeepSeek](https://api-docs.deepseek.com/zh-cn/quick_start/pricing/) · [Chat](https://api-docs.deepseek.com/zh-cn/api/create-chat-completion/) · [Responses](https://api-docs.deepseek.com/zh-cn/api/create-response/) · [Changelog](https://api-docs.deepseek.com/zh-cn/updates/)

## 2026 年 12 月 19 日 · Gemini Helium 与音频模型迁移

Google 直连聊天适配器已支持 `gemini-helium` 的文本和内联图片输入。`reasoning_effort` 可选 `minimal`、`low`、`medium`、`high`（默认）和 `xhigh`。输入、推理和输出共享 1,048,576 token，单次请求的推理与输出合计上限为 65,536 token，更长的生成需要使用原生续写。Vertex 还要求企业验证和地域资格。Google API 新项目请用 Carbon 替代 Argon。[Google 发布说明](https://aistudio.google.com/docs/changelog#12-18-2026) · [Vertex 访问条件](https://docs.cloud.google.com/gemini/platform/models/gemini/helium)

国内 Step Plan 已于北京时间 12 月 22 日 12:00 停用 `step-router-v1`，请按账号权限和适配器支持情况选择 `step-5` 或 `step-3.7-flash`。国内 Step Plan 的 `step-5-preview` 已于 12 月 18 日停用，按量付费 API 单独管理。StepAudio 3 的 Chat、Realtime、Gen 和 Music 请在北京时间 12 月 31 日前移除型号的 `-preview` 后缀。Music 修改 `model_id`，其他三项修改 `model`。Google 将两个 Gemini 2.5 预览版 TTS 型号的停用日期更新为 2027 年 1 月 30 日。[Step Plan 公告](https://platform.stepfun.com/docs/zh/announcements/step-router-v1-retirement) · [Step 5 预览版](https://platform.stepfun.com/docs/zh/announcements/step-5-preview-retirement) · [StepAudio 公告](https://platform.stepfun.com/docs/zh/announcements/stepaudio-3-release) · [Google 退役表](https://aistudio.google.com/docs/deprecations)

DeepSeek 直连的 `deepseek-flash` 已指向 V4.1 Flash 1214。腾讯个人版套餐对原厂直供别名的版本说明存在差异，需固定版本时请核对独立的 1214 型号。Kimi Code 建议将 `k3` 和 `k3-256k` 迁至 `k3.1-pro`，具体下线时间待确认，TokenHub 目前仅收录 `k3.1-pro`、`k3.1-pro-highspeed` 和 Step Plan 新增的 `step-5`，适配验证完成前无法用这些条目发布新路由。在上游切换前请核对套餐上下文限制。新增的媒体、判定及托管模型中，标为仅目录收录的条目需单独验证调用和计价单位后再开放发布。[DeepSeek 价格页](https://api-docs.deepseek.com/quick_start/pricing/) · [Kimi Code 型号表](https://www.kimi.com/code/docs/kimi-code/models.html)

## 2026 年 12 月 12 日 · GPT-6.3 Astra

OpenAI API 目录新增 `gpt-6.3-astra`。上下文为 1,050,000 token，输入上限 922,000，输出上限 128,000。标准档按每百万 token 计价，输入／缓存命中／输出在输入量不超过 272,000 时为 8／0.40／40 美元。超过后整次请求为 16／0.80／60 美元。两档报价供目录参考，实际结算沿用已配置的价格。Responses 支持原生音频和 `video_read` 工具。持续推理 Beta 要求传入 `clock` 工具，设置 24 小时截止时间，并省略推理强度。API Key 渠道的目录条目需另行验证后再开放发布。[模型卡](https://developers.openai.com/api/docs/models/gpt-6.3-astra) · [持续推理指南](https://developers.openai.com/api/docs/guides/persistent-reasoning)

要查看订阅账号可用的模型，刷新已连接的 Codex 账号模型列表。TokenHub 使用 Codex 客户端版本 0.177.3，版本变更后首次刷新会拉取完整目录，后续刷新可复用新目录的 ETag。上下文和推理档位以账号返回值为准。自动测试优先使用可用的 GPT-5.6 Luna，若不可用则按账号目录顺序选择首个支持相应推理档位的模型。手动指定的型号会按原选择校验。真实请求测试只列出探测接口与所选账号共同支持的固定推理档位。没有共同档位时，可改选单个账号或其他模型。ChatGPT 直连订阅仍通过自己的账号 API 发现模型。[Codex 版本说明和内置目录](https://github.com/openai/codex/releases/tag/rust-v0.177.3)

## 2026-12-07 更新

Gemini Developer API 已将 Gemini 2.5 Pro 和 Flash 的旧 ID 分别转发至 Gemini 3.8 Flash 和 Gemini 3.5 Flash-Lite。Argon 计划于 12 月 15 日转发至 Carbon。原厂 API 按目标模型计价，Vertex 部署按其公布的退役日期处理。新建线路请使用替代 ID。迁移前请核对存量线路、请求参数和已配置成本。 [Google](https://aistudio.google.com/docs/changelog#12-01-2026) · [Vertex](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/model-versions)

目录记录腾讯 Hy4 Preview 和 DeepSeek 原厂直供的迁移条件、Claude Sonnet 4.5 退役及百炼地区套餐的别名。管理界面会显示公告中的转发时间和适用条件。新增 Gemini Live、MiniMax M4、GLM-5.4、Qwen4 35B A3B、Step 5 和 Amazon Ergo 候选。发布启用线路前，需单独验证相应接口和账号。套餐积分与原币价格均保留各自适用范围。

## 2026-11-19 更新

目录新增 Gemini 4 Carbon、Hydrogen 和 Neon、GPT-6.2 Astra 和 Sol、Qwen4-Max，以及决策、转写、图片和视频条目。地域权限、订阅 Credits 和参考价请查对应 Provider。标记为 `call_support=unsupported` 的型号可在目录中查找，暂不能发布为启用线路。

Gemini 直连聊天支持文本和内联图片。Carbon 和 Argon 的单次非流式输出上限为 32,768 tokens，流式为 65,536。Hydrogen 和 Neon 两种模式均为 65,536，并支持 `xhigh` 思考档位。四款模型均使用 1,048,576 tokens 的共享输入输出窗口。更长的输出需要上游续接流程。 [Gemini 长输出说明](https://aistudio.google.com/docs/long-decode)

调用 Gemini 进行多轮对话时，请在下一次请求中原样回传助手消息及其 `reasoning_signature`。流式调用请先收齐签名增量，再回传完整助手消息。 [Google 思考签名说明](https://aistudio.google.com/docs/thought-signatures?generate-content=true)

## Magpie 订阅与账户预设（2026-10-24）

Provider 目录现有 172 个条目。根据 [Magpie 固定版本的预设清单](https://github.com/yetone/magpie/blob/d7ad3f2a3eea4fadc6f7131bf8b0957024892ba1/internal/provider/presets.go) 新增 12 个 API Key 入口：千帆个人与企业 Token Plan、华为云 MaaS Token Plan、火山方舟 Coding 与 Agent Plan、Qwen AI Token Plan、Kimi Code 国际版、腾讯企业 Token Plan 国际版、ClinePass、Ollama Cloud 账户模型、Command Code API 和 Nous Portal API。已有 StepFun 国际版 Step Plan 及其他区域套餐继续保留。

添加密钥前请选择准确的套餐和区域。Qwen AI 与阿里云百炼使用不同主机和密钥。千帆、华为、腾讯和火山的版本化路径保持原样，不额外追加 `/v1`。文本请求使用 OpenAI-compatible 适配器；本次新增不代表支持套餐中的图片、视频或向量接口。Command Code Go 账户应使用订阅适配器，而不是 Provider API 预设。

套餐种子只包含固定来源中的候选模型 ID，不能证明账户权限、上下文限制或价格。Kimi 国际版、Ollama Cloud、Command Code API 和 Nous API 初始候选列表为空，通过账户模型发现获取实际清单。独立的 Ollama Cloud 入口避免沿用已有本地模型参考库。新增种子不填写价格或未经验证的限制，发布前需配置当前成本。公共目录刷新会保留这些套餐地址及仅账户发现的条目。

在 `tools/magpie-provider-presets.mjs` 中维护固定来源，依次运行 `node tools/sync-magpie-provider-presets.mjs` 和 `node tools/generate-builtin-provider-plugins.mjs`。目录附有来源提交和 MIT 署名。内置 OAuth/订阅适配器由 TokenHub 直接运行；Node 运行时要求见[部署说明](deployment.md)。

## 2026-10-16 更新

本次更新补充生命周期和条件价格证据、地域与套餐型号，并扩展 `gemini-4-argon` 的基础原生 Gemini 契约。范围包括国内 Kimi/GLM、阿里和腾讯订阅目录、Voyage 文本 Embedding，以及专用操作的候选条目。本次发现不一定代表新发布，文档更新时间与模型发布日期分别记录。

- **生命周期日期**：MiniMax M2.5/M2.7 按量产品于 2026 年 10 月 19 日停止向新用户开放、11 月 18 日退役；对应订阅旧 ID 则从 10 月 19 日起重定向到 `MiniMax-M3.1-Flash-Preview`，并继续接受调用。Perplexity Agent 的停用只适用于公告中的 Agent 产品。新增 GPT-4 快照公告只适用于精确的 OpenAI 官方产品，不会使第三方部署或所有相近别名一并退役。参见 [MiniMax 公告](https://platform.minimax.io/docs/guides/models-intro)、[Perplexity 变更记录](https://docs.perplexity.ai/docs/resources/changelog)及 [OpenAI 弃用公告](https://developers.openai.com/api/docs/deprecations)。
- **日期精度**：官方只公布日历日期时保存 `shutdown_date`，不编造 `shutdown_at` 或官方时区。后端与界面使用相同的保守边界：从该日期的 UTC 00:00 起经过 36 小时，确保所有民用时区均已过完当天。这是 TokenHub 的新线路检查和状态展示边界，不是官方精确停机时刻，也不保证此前调用可用。日期提示保持原日历日期，并注明时区未公布。未来的 `redirect_date` 展示为重定向计划，不停用该别名。
- **地域生命周期**：Bedrock Legacy/EOL 证据以提示元数据记录受影响地域及日期，不作为基础模型、跨地域 inference profile 或原厂 API 的全局退役规则。应按 [AWS 生命周期表](https://docs.aws.amazon.com/bedrock/latest/userguide/model-lifecycle-legacy.html)核实实际部署地域和账号权限。
- **原生 Gemini 范围**：本次加入了 `gemini-4-argon` 的 1,048,576 tokens 共享上下文，以及 `low`、`medium`、`high` 思考档位。当前单次请求上限见上方 11 月 19 日更新。
- **成本与套餐**：MiniMax M3 保留输入长度和 Standard/Priority 档位，中国人民币报价与全球美元报价分别保存。阿里、腾讯的 Credits/积分和个人套餐使用限制保留在对应产品上。OpenAI Ultrafast、Gemini 首发及后续价格均为条件参考，本次不安装服务层选择、促销时钟、换汇或按这些单价自动计费的逻辑。未知、零值、试用及订阅参考值均不足以证明免费。发布新线路前仍需核对实际账号成本；已配置成本和历史请求快照保留。来源包括 [MiniMax 价格](https://platform.minimax.io/docs/pricing/overview)、[阿里个人套餐](https://www.alibabacloud.com/help/en/model-studio/token-plan-personal-overview)、[腾讯套餐](https://cloud.tencent.com/document/product/1823/130659)及 [Ultrafast](https://developers.openai.com/api/docs/guides/ultrafast-mode)。
- **仅目录收录的操作**：专用 Agent/Decisions API、实时音频、OCR/Parse、Contextualized 或多模态 Embedding，以及其他标为 `call_support=unsupported` 的条目仍是可发现的候选，不能发布新的启用线路。通用 Chat 或文本 Embedding 支持不足以证明这些请求契约和原生计价单位已受支持。中国 MiniMax 预览型号在现有端点兼容性未核实时也保持仅目录收录。本次不代表真实账号授权、真实上游推理成功、实际账单核实或生产就绪。

## 2026-10-10 核查范围

更新覆盖标准模型模板、官方 Provider 目录，以及生成的内置 Provider 插件目录。包括 OpenAI GPT-6 Sol/Luna 与新媒体型号、Claude 5.5 与 Fable 5.1、Gemini 3.8 与 Embedding 2、Qwen 3.8 与文本检索/图片/实时型号、DeepSeek V4.1 Flash、Grok 4.7 与 Imagine、MiMo V2.6、豆包 Seed 2.1、Mistral Large 4、Cohere Embed 5/Rerank 4、Voyage Rerank 3，以及核实后的 Kimi、GLM、MiniMax 和 StepFun 型号。同一模型可能出现在多个地域或订阅 Provider 中，因此 Provider 条目数与去重后的模板数不是同一口径。

标准候选模板同时补齐 OpenAI `text-embedding-3-small` 和 `text-embedding-3-large`。Amazon Nova 2 Sonic 与 Nova Multimodal Embeddings 仅目录收录（`call_support=unsupported`）；Bedrock 原生推理和计费契约仍需单独验证。

核查同时保留旧型号的弃用、退役和重定向证据。更新不会自动改模型名称、迁移线路、修改已保存成本或发布生产版本。

新增图片、音频、视频和实时会话型号中，标为 `call_support=unsupported` 的条目仅供目录展示。本次未新增媒体或实时协议适配器。已有媒体接入仍以其自身支持范围为准，参见[媒体 API](media-apis.md)。Embedding 与重排仍以已验证的文本契约为范围，参见[文本 Embedding](embeddings.md)与[文本重排](rerank.md)。

## 管理员可见行为

Provider 选择、模型创建和 Provider 模型库存会展示预览状态、订阅或额外开通要求、停用时间、替代 ID、重定向别名、暂不支持的调用，以及需要确认的成本。时间戳按所选界面语言和本地时区显示；仅日期的提示保留官方日历日期，不作时区换算。

- `active` 表示上游产品状态，不保证当前账号有权调用。
- `preview` 保留官方预览状态；`restricted` 或访问要求说明指定套餐、审批或特殊权限。
- `deprecated` 提醒规划迁移；有效的 `shutdown_at` 或 `shutdown_date` 的保守检查边界到期后成为新线路发布限制。
- `retired` 阻止向这个确切的官方型号发布新的启用线路。
- `redirected` 表示上游仍接受旧名称，但实际由其他模型服务，不自动视为不可调用。
- `call_support=unsupported` 的模型仍可展示，但不能发布新的启用线路。

生命周期策略按 Provider 的 `catalog_id` 与精确的上游模型 ID 匹配。官方 API 退役不会全局套用到名称相近的第三方托管或自托管权重。已发布线路不会被自动停用或迁移；不改变既有线路目标与状态的无关编辑仍可保存，切换目标或重新启用会再次执行发布检查。既有运行时能力检查仍然生效。

标准模板保留来源 `provider_catalog_id` 和 `provider_model_id`。若来源与所选 Provider 目录或上游 ID 不同，继承的生命周期标记不会限制该部署；所选 Provider 目录中的精确匹配项仍执行自身的生命周期策略。DeepSeek 仍接受温度参数，思考模式下不生效的说明仅作为 metadata，不作为参数准入限制。

普通目录导入也保留来源目录和模型 ID。缺少来源信息的旧目录库存仅采用当前目录精确匹配的生命周期策略，因此切换到独立托管目录后不会继承旧官方退役限制。精确匹配时，当前生命周期和调用支持标记会替换旧提示字段，包括已撤销的限制；这种响应叠加不改写已存标记、已配置成本或既有线路。

已声明的 `reasoning_effort_options` 也参与 Chat 请求准入，兼容旧导入库存。Jev 对 Chat 和 Responses 都会检查请求中的档位值，避免不兼容的 Claude 候选中断其他候选可以处理的请求。已声明的兼容别名仍被接受，没有声明档位的库存保留原有行为。

Jev 还会对 Chat 和 Responses 候选检查已声明的正数 `max_output_tokens`。请求超过单次输出上限时会跳过该候选，即使总上下文窗口足够大；缺失或无效的上限保留原有准入行为。

## 发布前确认上游成本

目录价格字段是参考信息，不是供应商账单，也不会自动覆盖已保存的 Provider 成本。参考价缺失或为零不代表免费。计价可能取决于地域、套餐、上下文档位、时段、缓存类型、图片质量、分辨率、秒数、字符数或搜索单元。

当 Provider 模型库存项标为 `pricing_status=unverified`，且既没有已配置的正数输入/输出成本，也没有明确确认时，新启用线路发布会被阻止。进入该 Provider 的模型库存，核对实际账号的价格与计价单位，填写上游成本并保存。保存审核后的成本会将其标记为已配置。若实际价格确为零，应在核实后明确填写并保存零；保留未核实的目录零值不算确认。检索模型还需满足其原有的 Token 或搜索单元价格与成本确认要求。

正数也可能仅是目录参考价。当 `pricing_status=unverified` 且 `catalog_price_reference=true` 时，正数本身不能代替新线路的成本确认。已核查的 GPT-6 条目保留了短上下文参考单价，但输入超过 272,000 Token 时适用另一档价格。应核对适用成本并明确保存为 `pricing_status=configured`，再解除这项发布限制。提示信息叠加不会覆盖既有库存中已配置的正数成本，也不会把这组价格标记复制到该记录。

若当前目录的精确匹配项为未核实价格，而历史库存的输入/输出成本均为零、没有价格状态或明确确认，列表返回与新线路检查也会叠加未核实提示。该叠加不持久化，不改变既有线路计费；已保存的正数成本和明确配置的成本仍被保留。未精确匹配当前目录的库存不在追溯检查范围内。租户价格与上游成本仍应分开配置。本次不会自动把人民币换成美元、把峰谷或长上下文阶梯价压成单价、把按量价套用于订阅，也不会把按图片/秒/字符计费转换成 Token 价。结构化价格说明用于记录上游条件，不会安装新的计费公式；发布前还需确认所需计价单位已受支持。

保存完整的 Token 成本表单会持久化 `pricing_status=configured`，明确确认界面中的输入、输出和缓存读 Token 单价，包括零价。线路发布检查和上游计费快照使用同一确认状态。缓存写入继续使用各自的配置标记与继承规则，原生计价单位仍需单独配置价格。未确认的旧零值仍为未知，确认操作不会重新定价此前的请求快照。

检索模型的紧凑编辑器仍按原有约定确认输入或原生单位价格，不会把隐藏的输出和缓存读价格视为已确认。

## 维护者 metadata 约定

目录模型的 `metadata` 以字符串值传递。结构化证据应序列化为 JSON 字符串；除非代码明确读取，否则仅作为说明。

| 字段 | 含义与维护要求 |
| --- | --- |
| `upstream_source`、`verified_at` | 一手来源 URL 与核验日期（`YYYY-MM-DD`）；记录实际拥有该 ID 和参数定义的来源。 |
| `catalog_reviewed_at` | 人工核查标记；后续公共目录快照过旧时保留该精确模型条目。上游事实变化后需重新核查。 |
| `availability`、`access_requirement` | `active`、`preview` 或 `restricted`，以及必要套餐或审批。不可由按量 API 可用推断订阅可用。 |
| `lifecycle_status`、`lifecycle_source` | `active`、`deprecated`、`retired` 或 `redirected`，依据该 Provider 产品的官方公告。 |
| `shutdown_at`、`shutdown_date`、`replacement_model` | 官方公布精确时刻时才使用带时区偏移的 RFC 3339；否则保留 `shutdown_date`（`YYYY-MM-DD`）及未知时区，后端/界面按上述 36 小时保守规则处理。记录精确替代 ID。 |
| `redirect_at`、`redirect_date`、`replacement_note` | 上游计划重定向及条件，保留时间戳或仅日期的精度；未来日期是计划，不表示已重定向或调用必然失败。 |
| `new_user_restriction_date`、`regional_lifecycle_status`、`regional_legacy_date`、`regional_eol_date`、`lifecycle_regions` | 新用户限制和指定地域 Legacy/EOL 证据与全局退役分别记录；地域字段仅作提示，不构成无条件发布阻断。 |
| `call_support`、`support_note`、`call_support_scope` | 仅目录收录的操作用 `unsupported`；写明缺失契约或 `text-only` 等范围。未设置该标记不代表已做账号或集成测试。 |
| `pricing_status`、`pricing_source`、`pricing_note` | 可用目录参考价用 `reference`；需管理员配置成本时用 `unverified`；明确审核保存后用 `configured`。保留来源与适用条件。 |
| `catalog_price_reference` | `true` 表示已填写的价格仍仅供参考；与 `pricing_status=unverified` 同时存在时，即使输入/输出价格为正数，也须明确确认成本才能发布新的启用线路，保存为 `configured` 后解除这项限制。 |
| `original_currency`、`original_unit`、`original_prices` | 原始报价币种、单位与结构化价格，仅是证据，不隐含换汇。 |
| `pricing_tiers`、`pricing_schedule`、`reference_token_prices` | 有条件或促销参考价；保留条件与日期，不把最低值默认为通用成本。 |
| `billing_unit` 与原生单位价格字段 | 区分 Token、搜索单元、图片、秒和字符；搜索单元价不是每百万 Token 价。 |
| `max_input_tokens`、`max_output_tokens`、思考及向量字段 | 分开记录输入、输出、上下文、思考预算、维度与向量空间标识；未核实的上限留空并说明。 |

目录刷新会保留已核查的模型条目，同时允许未核查条目和新的上游 ID 继续刷新。提示信息叠加只更新生命周期与支持范围，不覆盖管理员保存的成本或自定义元数据。

## 核验与更新流程

1. 检查三层目录，对照精确 Provider ID、上游模型 ID、地域与套餐类型，保留无关本地改动。
2. 阅读官方模型卡、API 契约、价格页与停用公告。区分发布公告、预览、托管 API 与可下载权重。参数冲突以当前 API/模型页复核，并记录尚未解决的差异。
3. 核实输入输出模态、端点、思考控制、工具历史要求、上下文/输出上限及计价单位。未支持的操作明确标注，不宣称已经新增适配器。切换 Embedding 模型可能需要重建索引，维度相同不足以证明向量空间兼容。
4. 更新标准模板与适当的官方 Provider 条目，保留来源和核查 metadata，再执行 `node tools/generate-builtin-provider-plugins.mjs` 重新生成内置插件目录。不要把官方退役或价格自动复制到聚合服务商。
5. 执行与改动相关的目录、发布策略、协议契约和翻译检查。分别验证新线路与既有线路，包括明确保存零成本、不支持操作和退役型号。
6. 开启客户流量前，以实际账号核实地域、模型权限、参数、流式/工具调用、计量和实际价格。本地测试或 PR 不代表完成账号验证或生产上线；线路迁移需另行规划。

## 一手来源

以下是 2026-10-10 核查使用的官方入口。逐型号的更具体来源保存在 metadata 中；后续更新前需重新确认。

| 厂商 | 官方来源 |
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
