# 管理员指南

Language: [English](../administrator-guide.md) | 简体中文 | [日本語](../ja/administrator-guide.md)

本指南面向将 TokenHub 作为企业 AI 网关运行的平台管理员、安全运维和基础设施负责人。

## 管理员范围

| 区域 | 责任 |
| --- | --- |
| Provider Channels | 配置上游连接、引入模型库存并维护 Provider 真实成本 |
| 模型目录 | 从内置模型目录挑选模型、创建对外 API 契约、选择初始 Provider 线路并设置统一对客价格 |
| Routing Policies | 细调 Provider 映射、优先级、权重、项目作用域和故障转移策略 |
| Projects and Teams | 定义 Key、额度和成本归因的组织边界 |
| Identity Sources | 配置 OAuth 或 OIDC 企业登录 |
| 插件管理 | 安装和检查外部包、管理生命周期状态，并运行受支持的内置或声明式能力 |
| Security and Audit | 审查请求日志、后台操作、Key 轮换和策略变更 |

## 生产上线顺序

1. 至少配置一个身份源，并保留可控的管理员账号。
2. 添加上游 Provider，例如 `OpenAI Production`、`Azure East US` 或 `Internal Model Gateway`。保存前先用「测试连接」校验 Base URL 和 API Key，并查看实测响应耗时，再引入它可提供的上游模型。
3. 为每个已引入的 Provider 模型记录真实的输入、缓存读取和输出成本，用于审计。
4. 创建需要向业务开放的对外模型，并设置统一对客价格。
5. 将每个对外模型路由到一个或多个已引入的 Provider 模型。
6. 创建团队、项目、成本中心和默认额度策略。
7. 用 Model Playground 和请求日志验证链路。
8. 在大规模发放 Key 前检查用量归因。

Anthropic Provider 默认使用 `x-api-key` 认证。如果 Anthropic 兼容上游要求 `Authorization: Bearer`，请打开 Provider 的「高级」页签，保持「渠道商类型」为「Claude / Anthropic」，并在「Anthropic 认证方式」中选择「Authorization Bearer」。TokenHub 会从加密保存的 Provider API Key 生成对应 Header，并且只发送所选的认证 Header；不要在自定义 Headers 中重复填写凭据。

## 管理供应商、模型和路由

点击「添加供应商」即可直接选择供应商卡片。可以搜索已安装的目录或选择自定义接入；已经接入的供应商仍可添加新实例，用于其他账号、地域或环境。API 接入将凭据和模型选择放在同一页面。供应商连接参数未改变时，重复测试连接会保留待引入模型的选择。测试尚未完成时切换供应商，稍后返回的旧测试结果不会改变新供应商的草稿。手动加载或连接测试成功后完成模型加载时，同一连接待执行的自动发现不会再次加载并清空已选模型。账号接入直接打开授权，默认通道以摘要展示，高级设置保留手动凭据及连接覆盖配置。保存供应商只会引入上游模型库存，不会发布对外模型。

供应商选择弹窗顶部支持「全部」「订阅与账号」「供应商」「中转聚合」和「本地部署」分类筛选。切换分类保留搜索内容并显示匹配数量，筛选不会触发连接测试；没有匹配供应商时仍可选择自定义接入。

自定义接入会在名称和 Base URL 旁直接显示「渠道商类型」，方便在测试前确认协议。返回供应商选择页并重新选择同一个自定义接入时，会保留当前草稿中的协议、认证设置和模型选择。

供应商默认列表分别展示配置启用状态和观测健康状态。页顶统计已启用供应商数量，不根据配置推断健康状态。没有观测记录时显示「待观测」。进入「可用性监控」只读取最近一次已保存的探测、性能和账号额度快照，不会在打开页面时调用供应商上游；后台任务每 5 分钟刷新健康状态和支持的额度，手动测试及账号刷新仍会立即执行。搜索与分类条件在切换时保留。每行在空间足够时直接展示全部有权限的操作，仅将放不下的操作收进「更多」；可用宽度或界面语言变化时，操作布局会自动调整。

「模型目录」以「新增模型」为主操作。先选择目录模板，再确认对外模型 ID、已引入的上游模型和价格。模板元数据收进高级设置并显示摘要；自定义模型及校验错误会展开必要字段。发布状态与线路可用性仍分别呈现。每行在空间足够时直接展示编辑、路由、账单、发布/下线和删除，仅将放不下的操作收进「…」菜单；可用宽度或界面语言变化时，操作布局会自动调整。关闭账单后，键盘焦点返回可见的账单操作或该模型的「…」按钮。供应商成本与统一对外价格保持独立，未知价格与明确免费也继续区分。点击模型名称可查看完整能力、支持协议和参数；管理员还可查看全部上游映射及其项目作用域。只读用户可以查看模型详情，但不会看到上游信息。

展开「高级模型设置」可调整可选的缓存写入价格（包括 5 分钟和 1 小时价格）及分时价格。字段折叠时，模板预填的值仍会随模型保存，包括明确填写的零价格。

「路由策略」按对外模型显示一行摘要，默认只看已配置模型。点击「配置」在弹层中编辑该模型的策略。七种策略仍全部可见，单线路资源绑定、项目范围和插件字段也继续保留。策略混合时明确提示不一致；保存失败保留草稿，离开有修改的策略前需要确认放弃。删除最后一条线路后，该模型的弹层保持打开并显示空状态，便于添加替代线路或主动关闭。质量与成本策略仍依据管理员维护的评分，不代表自动模型评测或实时市场价格。

如果现有线路使用编辑器无法识别的策略，界面会显示已保存的策略标识，并要求明确选择受支持的策略后才能保存。仅打开编辑器不会替换原有策略。

使用合成数据的界面截图：[供应商选择](../assets/screenshots/admin-management/provider-picker.png)、[供应商列表](../assets/screenshots/admin-management/providers.png)、[API 连接](../assets/screenshots/admin-management/provider-connection.png)、[模型目录](../assets/screenshots/admin-management/models.png)、[创建模型](../assets/screenshots/admin-management/model-create.png)、[路由摘要](../assets/screenshots/admin-management/routes.png)、[路由编辑器](../assets/screenshots/admin-management/route-editor.png)和[移动端路由](../assets/screenshots/admin-management/mobile-routes.png)。

### 一个 Provider 使用多个 API Key

一个 API Provider 可以包含多个上游 API Key 资源，共享模型库存和默认连接配置。编辑 Provider，在「连接」页签中使用「API Key 资源池」添加、编辑、启用、禁用或删除资源。每个资源都有独立的名称、可选 Base URL 覆盖值、优先级、权重、最大并发、RPM 和 TPM。密钥池操作立即保存，独立于 Provider 表单的「保存」操作；关闭 Provider 编辑器不会撤销这些操作。

密钥池编辑器要求权重为正整数。新建或修改优先级时须填写从 1 开始的正整数，数值越小越优先。已有优先级为 0 的资源可以在编辑时保留 0：它仍表示未指定，按优先级 9999 调度，因此改名或轮换密钥不会改变调度顺序。并发、RPM 或 TPM 填 0 表示不限制。启用资源会恢复其健康状态，并清除失败次数和冷却时间，使其可以重新接收流量。

添加资源时填写新密钥，或明确勾选「使用 Provider 已保存的密钥」以继承 Provider 已保存的凭据。已保存的密钥不会回填到编辑器。编辑现有资源时，API Key 留空会保留当前凭据，填写新值则轮换密钥。没有独立凭据的资源会继承 Provider API Key，因此更新 Provider 凭据也会改变该资源实际使用的密钥。

在「路由策略」中，将线路的资源绑定留空，即可从该 Provider 的可用资源中选择；可选的资源组会进一步缩小范围。明确绑定资源后，该线路只使用所选资源。资源优先级和权重参与路由，并发、RPM 和 TPM 设置作用于所选资源。存在可用资源时，Provider 的主 API Key 不会自动作为额外成员加入密钥池；如果希望它与其他密钥共同参与，请添加一个继承主密钥的资源。

编辑密钥会保留现有资源组，包括空资源组，因此改名或轮换密钥不会改变按资源组筛选的线路对它的选择范围。

普通 API Provider 的未绑定线路保留现有回退行为：没有可用资源时（例如所有资源均被禁用或不健康），会回退到 Provider 连接。因此，禁用全部池成员不会停用 Provider 的主凭据。要停止这类流量，请禁用 Provider 或线路；如果线路必须依赖某个资源，请明确绑定该资源。订阅/账号型 Provider 仍要求使用其账号资源。

删除资源会清除其线路绑定，这些线路会恢复自动选择资源，可能使用池内其他密钥或 Provider 的主凭据。如果需要保留线路绑定，请禁用资源而非删除。

例如，为两个 DeepSeek 密钥配置密钥池：

1. 添加一个 DeepSeek Provider，测试连接并引入所需模型。
2. 编辑该 Provider，进入「连接 > API Key 资源池」，添加 `DeepSeek Key A`；如果第一个密钥已保存在 Provider 上，勾选「使用 Provider 已保存的密钥」。
3. 添加 `DeepSeek Key B` 并填写第二个密钥。按各自上游额度设置资源限制。如果使用优先级加权策略并希望均衡分配，为两个资源设置相同优先级和相等权重。
4. 发布对外模型，配置到此 DeepSeek Provider 及已引入上游模型的线路。资源绑定留空即可使用密钥池，也可以选择某个资源，将线路固定到该资源。
5. 在「模型演练场」发起请求，通过诊断信息或请求日志检查实际选中的 Provider 资源。

在「添加供应商」中再次选择 DeepSeek 会创建独立的 Provider 实例，不会覆盖已有连接。不同配置或模型库存适合使用独立实例；多个密钥需要共享同一 Provider 的配置和模型时，使用 API Key 资源池。

接入订阅/账号时，如果 Provider 已保存但账号资源保存失败，请保持编辑器打开，修正错误后重试。重试会用当前设置和已选模型更新该 Provider，再创建账号资源，不会新建另一个 Provider。关闭编辑器会结束本次重试会话；之后应打开已保存的 Provider，为其添加账号资源。

## 插件管理

打开「插件管理」，可以按 Provider 集成、请求链路、UI 模板或自动化分类浏览统一的内置与已安装插件列表。每个详情页都会说明插件用途并展示插件包文件；只有已经实现的声明式设置界面才会显示设置页。从插件市场或本地包安装时，系统会校验 checksum，将包写入 `TOKENHUB_PLUGIN_DIR`，并通过运行时热加载评估。声明式界面包可以生效。带后端命令的启用外部包则会显示为「启动失败」，保持已安装且可检查，并且不会注册 Provider、Hook、任务或 Action，因为当前版本尚不支持外部执行。内置插件可以启用或禁用，但不能卸载；外部包还可以更新或卸载。

Provider 插件可以在 manifest 中声明路由和凭据策略。对上游密钥必须放在 Provider Resource、而不是 Provider 自身上的订阅/账号型 Provider，设置 `capabilities.provider.credentials_scope: resource`。如果每次路由尝试都必须选中可用的 Provider Resource，则设置 `capabilities.provider.route_requires_resource: true`；Core 会在创建 Provider 时持久化这些策略，并应用与内置订阅 Provider 一致的缺失、禁用、不健康、冷却和资源组检查。设置 `capabilities.provider.reasoning_configurable` 可以显式显示或隐藏 Admin 推理参数控制；没有该字段的旧插件仍会回退到路由协议推断。

如果 Provider 插件在兼容桥接后接收 Responses 形态的请求，可以在 `capabilities.provider.route_protocols` 中列出 `codex/responses`。随后 Chat Completions 和 Anthropic Messages 路由会对该 Provider 使用共享的 Chat/Anthropic 到 Responses 桥接，而不是依赖某个内置 Provider 类型。

支持请求会话亲和性的插件还可以在 `capabilities.gateway` 中声明 `session_affinity`，并把 `capabilities.provider.session_affinity_kind` 设置为 `provider_session` 或 `codex_session`。当 Responses、Chat、Anthropic、Gemini 或 Responses Compact 路由根据 session header 或请求 metadata 生成粘性 Provider Resource 绑定时，Core 会使用该策略。

已注册的进程内后台任务可以在后台任务清单中手动运行。手动运行会使用与定时任务相同的 Core runner，包括输入 Schema 校验、重试设置、超时处理、并发限制、最近运行记录、结果脱敏和管理员审计事件。TokenHub 在把运行结果返回给控制台前，会遮蔽 access token、refresh token、API key、密码、cookie、私钥等疑似敏感字段。外部执行不可用期间，外部命令型任务不会注册。

## 模型演练场诊断

从控制台打开「模型演练场」，可以通过与网关流量相同的路由和 Provider 适配器验证模型。每个 assistant 轮次都保留独立的紧凑诊断摘要，包括返回模式、网关实测首 Token 时间（TTFT）、输出吞吐、总耗时、完整上下文输入 Tokens、输出 Tokens、估算成本、本地完成时间和 Request ID。展开「诊断详情」可查看毫秒级时间及实际响应详情。除非用户明确导出，否则会话只保留在当前浏览器页面。

TokenHub 会向演练场输出统一的 SSE 事件格式。所选上游支持流式时，TTFT 从网关接收请求计到首个内容增量，输出吞吐按首个到最后一个内容增量之间的时长计算。上游只支持非流式响应时，TokenHub 自动退化为缓冲模式，将 TTFT 标为不适用，并展示端到端输出吞吐，不伪造首 Token 指标。停止请求会保留已生成的部分文本并把候选标为已取消；只有 Provider 返回权威 Token 用量时才展示对应数值。

重跑某个 assistant 轮次会为该轮创建新候选，并移除后续轮次，防止新分支悄悄复用旧上下文。切换模型默认新建会话；如需沿用上下文，必须显式选择。参数控件以所选模型声明的 `supported_parameters` 为准，避免发送模型目录已标记为不支持的参数。

所有获准使用演练场的用户都能查看性能、用量、Request ID 以及自己的响应详情。Provider、资源、上游 Request ID 和逐次路由尝试仅对拥有路由读取权限的角色展示。成本会明确标为「估算」，因为它采用对外模型配置价格，而不是上游账单。

## 内容安全策略

在「安全策略 > 内容安全」中，可以创建适用于全部项目或指定项目的策略。一条策略可以组合关键词或正则表达式匹配、敏感数据检测，以及可选的 Qwen3Guard 模型检测器。所有检测项会共同判定，并采用命中动作中最严格的一项：`block` 高于 `mask`，`mask` 高于 `audit`。保存后立即生效。

确定性检测器在 TokenHub 内部运行。调用已配置的 Qwen3Guard 检测器前，TokenHub 会在仅供检测的文本副本中，把本地 `mask` 规则已经命中的敏感值替换为 `[REDACTED]`，避免把这些原始值发送给模型服务。未被本地脱敏规则命中的文本仍会发送到 `TOKENHUB_GUARDRAIL_MODEL_URL` 配置的服务。该服务应部署在获准的数据边界内，并评估其传输、日志和保留策略；远端服务保留的副本不受 TokenHub 管理。URL 留空时不会发起模型调用，并按各模型检测项配置的不可用行为处理。

敏感数据检测覆盖带标签或经过结构校验的中国大陆身份证号、手机号、电子邮箱、银行卡号、凭证与私钥、姓名、地址和出生日期等样例。日期合法性、身份证校验位和 Luhn 校验等规则用于降低常见数字误报。策略广泛启用前，应使用「测试策略」同时验证有代表性的正例和反例。

当前请求侧拦截覆盖 `/v1/chat/completions`、`/v1/responses`、`/v1/responses/compact` 和 `/v1/messages`，也包括模型演练场发出的请求。TokenHub 会在路由到 Provider 前检查普通的用户可见文本。本版本暂不检查结构化工具参数、JSON 载荷中的值、需要代码语义解析的内容，也不检查 Provider 响应。安全检查本身不再设置独立的文本大小上限，请求仍受已配置的请求体大小限制。确定性检测还会应用按规则复杂度加权的累计工作预算和命中数量预算，避免超长文本、高开销表达式或密集脱敏命中的病态组合长期占用 CPU 或内存；超限时返回 HTTP 503 `guardrail_evaluation_budget_exceeded`，普通长上下文配合适量规则仍可正常处理。

策略阻断请求时，兼容 API 返回 HTTP 403 和 `guardrail_blocked`。错误详情包含 `categories`、`reason_codes` 和 `policy_matches`；每条策略命中会标明策略、检测项、检测器类型、分类和原因码。响应还包含用于关联审计记录的 `request_id`，但不会返回命中的原始文本。模型演练场展示相同的策略与原因信息，方便管理员反馈可复现的问题，而不只是看到“请求已被内容安全策略阻断”。

## API Key 归属与用量归因

控制台新发放的 Key 默认跟随适用的额度策略。若 Key 单独设置了正数上限，策略提额后仍受该值限制。已有 Key 可在「Key 管理 → 编辑」中清空对应字段或点击「清除全部 Key 限额」，保存后下一次请求即按最新策略执行，沿用原 Key 和已有用量。留空或填 0 且没有适用策略时，该项不限额。

在项目空间或额度策略中编辑启用的项目额度时，默认勾选「将本次额度调整同步到项目已有 Key」。保存或审批通过后，本项目所有未吊销的 Key 会清除本次修改项的独立限额（包括自定义值），跟随项目策略。例如只修改日请求数，会保留单独设置的并发上限和已用额度。取消勾选可保留全部 Key 独立限额。API 调用方可在请求顶层设置 `sync_existing_keys: true` 启用同步。

通过 PATCH 修改额度策略时，`fields` 中只需提交要调整的限额。省略的限额和作用域字段沿用原值。要移除某项限额，请将该项设为 0。

项目空间会在同一事务中保存额度策略和项目关联，取消同步 Key 时也一样。如果其他管理员在保存或审批前创建、修改或更换了项目额度策略，请刷新页面，核对最新额度后重新提交。

请求数、Token 数和并发上限须为非负整数，成本上限可填非负小数。填 0 可移除对应限制。若审批期间策略已更新，审批会返回 HTTP 409（`quota_policy_changed`），请核对最新策略后重新提交申请。批量重置的审批结果写入失败时，系统会回滚重置操作，可重试原审批单。

平台管理员调整启用的全局额度时，默认勾选「将本次全局额度调整同步到所有项目的已有 Key」。界面预估本次修改项设有独立限额的 Key 数量。保存或审批通过后，所有项目中未吊销的 Key（含已停用的 Key）都会清除对应项的独立限额。更严格的项目限制、用户聚合额度等策略继续生效。取消勾选可保留自定义限额。

平台管理员可在「Key 管理」点击「批量恢复额度继承」，处理当前搜索结果的所有分页，也可限定到单个项目。默认只选择与两套历史默认值中任一套完全一致的启用 Key，手动填写相同数值的 Key 也会被选中。勾选后可一并清除其他启用 Key 的自定义限额。开启额度审批时，整批只生成一张审批单。执行时若所选 Key 已删除、已停用或限额有变，整批回滚。

发放 API Key 时，应在「归属用户」中选择实际使用人。发放人仍保留在审计元数据中，但 Key 的用量会统计到归属用户。平台管理员可以选择任一启用用户；团队负责人只能选择本团队的启用用户；普通用户只能把 Key 归属给自己。

有归属用户的 Key，只在归属用户存在且处于启用状态时可用。归属用户被停用后，Key 会被拒绝并返回 HTTP 403 `api_key_disabled`；重新启用该用户即恢复，Key 本身的状态不变。归属用户已不存在的 Key 会被拒绝；改为归属另一位启用用户即可恢复。没有归属用户的 Key 只受 Key 和项目状态约束。

每条新用量记录都会固化当时的归属用户，因此以后转移归属或删除 Key 不会改写已记录的历史。对该字段上线前的旧记录，系统只使用能够从不可变用量记录或请求历史证明的归因，否则保留为「未知」。升级时旧额度桶会保留为未归属的规范历史，绝不会静默归属给当前 owner。个人排行会分别展示用量中实际出现过的 Key 数，以及当前归属且未吊销的 Key 数。

单 Key「用量」页以保存的 Key ID 作为趋势、模型与错误分布和请求明细的严格边界。轮换关系只用于提示，不会合并新旧 Key 的用量。当前日/月 Key 额度卡使用配置的配额时区，并采用网关单 Key 准入检查所用的全局、项目、团队和 Key 额度解析。用户聚合额度会单独执行，不包含在这个单 Key 视图中。平台管理员还可以查看 Provider 和 Resource 聚合表现；其他角色仍遵守现有请求详情权限，Provider 真实成本只对平台管理员可见。

项目归因表会显示可解析的可见项目名称，无法解析时保留项目 ID（默认项目使用内置名称）。「资源账号」维度指请求使用的上游 Provider Resource，而非 API Key 的归属用户；历史用量记录缺少 Provider Resource ID 时会聚合为 `unknown`，不会从 Key 的归属用户推断上游资源。

## 全局用量看板

打开「用量」页面，使用顶部的「今日」「7 天」「30 天」「全部」切换统计时间，默认选中今日。估算成本、Token、缓存读取、推理 Token、调用次数、输入/输出趋势和归因表格会同步使用所选时间范围。缓存读取已包含在输入 Token 中，推理 Token 已包含在输出 Token 中，不会重复计入总量。估算成本来自 TokenHub 已记录用量，不是供应商账号余额，也不是已对账的上游账单。请求数包含失败请求；归因表中的「用量记录」按实际用量记录计数，因此两者可能不同。演练场请求不计入统计。

自然日边界来自「系统设置 > Gateway Base Settings > 用量看板时区」。请使用 IANA 时区，例如 `UTC`、`Asia/Shanghai` 或 `America/New_York`。「今日」从该时区本地零点开始；「7 天」「30 天」分别包含今日及此前 6 个、29 个自然日；「全部」从当前权限范围内最早的用量记录或请求日志开始，包括首条用量记录之前的失败请求。两类记录都不存在时，报表不提供开始时间。各范围均截至当前时间。今日趋势按小时聚合，其余范围按天聚合；全部历史超过 90 天时按月聚合。页面显示统计窗口和时区，便于确认统计口径。

页面打开期间，所选范围每 30 秒刷新一次，也可点击「刷新」立即更新。切换时间范围会重新加载报表；加载或失败时，不会把上一范围的总量显示为新结果。请求失败可点击「重试」，无记录的范围会明确显示空状态。

归因数据仍按权限裁剪。平台管理员可查看 Provider 和 Provider Resource 表；其他角色只会收到有权限的其余维度。团队负责人还会看到本团队成员用量，治理角色会看到成本中心归因。时间筛选不会扩大这些权限。

## 配额重置时区

在「系统设置 > Gateway Base Settings > 配额时区」中设置 IANA 时区，例如 `Asia/Shanghai`（对应 `cfg_gateway` 的 `quota_timezone` 字段）。默认值为 `UTC`，旧安装缺少该字段或留空时也使用 UTC。`TZ` 和 `dashboard_timezone` 不会覆盖此设置。每日请求数、Token 和费用配额在本地零点重置；每月配额在本地每月第一天零点重置，并遵循夏令时规则。API Key 限额、继承的限额、用户聚合配额及其当前用量卡均使用此设置。分钟限流和账单/预算周期仍保持现有的 UTC 边界。

修改立即影响新请求准入和当前用量视图。执行中的请求以及后台任务的结算、退款和恢复仍使用准入时保存的桶；未保存快照的旧请求仍使用 UTC。历史计数不会重新分配，因此切换时区可能缩短或延长过渡周期，也可能复用已有的日期/月度桶。建议在低流量时段切换，并检查限额与当前消耗。启用非 UTC 时区前须升级所有后端副本；回滚到不支持此设置的版本前，先恢复 UTC 并等待未完成任务结束。

## 本地 Agent 只读成本访问

不要为了采集用量而把管理员会话或模型调用 API Key 交给自动化 Agent。应创建独立的 `tha_` 分析凭证，尽可能限制到单个项目，并可单独吊销。[Agent Token 成本 API 指南](agent-token-cost-api.md)说明凭证生命周期、过滤、聚合、JSON/CSV Schema、快照分页、增量 watermark、审计行为和查询限制。

## 单 Key RPM 与 TPM 限制

每个 API Key 都可以设置可选的每分钟请求数（RPM）和每分钟 Token 数（TPM）限制。未设置或 `null` 表示继承适用的全局、项目和团队策略；`0` 表示不增加 Key 自身的限制，但不能绕过上层限制；正数表示增加 Key 级限制。当多个正数限制同时适用时，TokenHub 执行其中最严格的值。禁用 Key 后，无论限制值如何，所有请求都会被拒绝。

RPM 在调用 Provider 前扣减。TPM 同时按请求的预估输入量和最大输出量进行预留；文本请求未显式指定最大输出时，会预留 4,096 个输出 Token。请求结束后，系统按 Provider 返回的总 Token 数结算；若无总数，则使用提示词与补全 Token 之和。缓存与推理 Token 已包含在这些总数中，不会重复累加。失败或中断的请求会返还未使用的预留量。

超过限制时返回 HTTP 429，错误码为 `api_key_rpm_exceeded` 或 `api_key_tpm_exceeded`，并附带 `Retry-After` 以及对应的 `X-RateLimit-Limit-*`、`X-RateLimit-Remaining-*` 和 `X-RateLimit-Reset-*` 响应头。分钟桶保存在数据库中；PostgreSQL 会在多个 TokenHub 实例之间共享强制状态，SQLite 保持其受支持的单后端运行方式。指标只暴露短哈希形式的 Key 引用，绝不会包含完整 API Key。

高并发部署可以配置 `TOKENHUB_BILLING_REDIS_URL`。设置后，TokenHub 会把高写入的准入路径放到 Redis：API Key 与用户维度的每分钟 RPM/TPM 预留，以及 API Key 与用户维度的并发租约。数据库仍是持久账本，负责日/月计数、用量记录、请求日志、审计轨迹和结算幂等。配置了 Redis 端点时，服务启动必须能连接它；留空则继续使用数据库准入路径。Docker Compose 部署可以追加 `deploy/docker-compose.redis.yml`，由同一个 Compose 项目运行可选 Redis 组件。

## 用户聚合额度

平台管理员和团队负责人都可在「成本治理 > 额度策略」中选择 `user` 作用域，并把有效用户 ID 填入 `scope_id`，以配置用户聚合限额。团队负责人只能管理自己团队内用户的策略；平台管理员可以管理任意启用用户。用户选择器会按当前管理员权限列出可用用户，策略表会显示当前日用量和月用量。用户策略支持完整额度字段：RPM、TPM、日/月请求数、日/月 Token、日/月成本和最大并发。

为每位用户配置默认额度时，平台管理员选择 `user` 作用域和「所有用户（每人独立额度）」，填写限额并启用策略。API 使用 `scope: "user", scope_id: "all_users"` 表示此模板；`all_users` 是保留的模板标识，不是实际用户，也不是所有用户共享的额度桶。该模板自动覆盖现有及未来用户，每位归属用户跨 Key、跨项目独立累计用量。仅平台管理员可管理此模板；团队负责人仍只能按既有权限管理单个用户策略。空 `scope_id` 仍然无效，不会创建默认策略。

默认策略与匹配的单用户策略按各项限额中最小的正数共同生效。更大的单用户限额或零值均不能放宽已生效的正数默认限额。模板没有单一的 `current_usage`，因此表格显示「按用户分别统计」。启用或修改默认策略时，当前日/月额度周期内已记录的用量同样计入；禁用策略不会清空用户计数。

此功能无需数据库结构迁移。旧版本不会执行 `all_users` 模板；回滚前，应为仍需限制的用户建立等效的单用户策略。

TokenHub 使用与用量统计相同的归属顺序解析用户：先取 API Key 的 `owner_user_id`，再取旧 Key 元数据中的 `created_by`，最后取项目的 `owner_user_id`。归属于同一用户的所有 Key 都会消耗同一组用户桶，包括不同项目中的 Key。轮换、吊销、删除或替换 Key 不会重置这些计数，因为桶归属于用户而不是 Key。

用户限额会与适用的 API Key、项目、团队和全局限额同时执行。所有正数限额继续使用现有的最严格值规则，但用户计数始终是跨 Key 聚合，而不是为每个 Key 单独发放额度。用户最大并发租约会与有效的 Key 级并发租约同时持有，因此任一约束都不能绕过另一个约束。

系统会在调用任何 Provider 前预留用户请求数和预估 Token。共享结算事务会把预留量对账为实际计量用量，并以请求 ID 作为持久化幂等标记，覆盖普通、流式、图片和后台 Responses 调用。后台任务会持久化预留状态，使取消、重启恢复和过期 worker 无法重复结算。PostgreSQL 使用事务级 advisory lock 与行锁在多个副本间协调；SQLite 使用单后端事务串行化。被阻止的请求会在调用 Provider 前返回 HTTP 429，并把 `details.scope` 设为 `user`。审计载荷、告警和指标只保留这一有限作用域，不暴露用户 ID 或任何 API Key 密钥。

## 自托管兼容 API

接入使用 OpenAI-compatible 适配器的自托管服务时，如果上游未启用认证，可将认证密钥留空。测试连接、模型发现和推理均支持此方式，无需填写占位 API Key；上游启用认证时应填写真实密钥。编辑已有 Provider 时，留空会保留已保存的密钥，需使用明确的移除密钥选项才能切换为无认证访问。其他适配器仍遵循各自声明的认证要求。

`http://192.168.1.10:8000/v1` 等 RFC1918/ULA 字面量 HTTP 地址默认可用。回环地址仅在自动模式且私网清单为空时自动放行；否则仍需 `TOKENHUB_PROVIDER_UPSTREAM_ALLOW_LOOPBACK`。`host.docker.internal` 等内网域名需要 `TOKENHUB_PROVIDER_UPSTREAM_ACCESS_MODE=auto`。已有非空私网清单继续限制范围。严格模式及代理规则见部署指南。

## Provider 目录可用性

TokenHub 会把最后一次成功加载的 Provider 目录保存在数据库中。每次后端启动时，系统都会校验并加载配置的本地 `provider-catalog.json`，然后原子替换数据库快照。普通「Provider 渠道」请求只读取数据库快照。管理员显式刷新时，系统会下载最新的 `PublicProviderConf` 目录，执行相同的完整性校验，并仅在校验通过后原子替换快照。若上游请求或校验失败，TokenHub 会回退到配置的本地目录；若本地回退也失败，刷新请求会返回错误，并继续使用最后一次有效快照。刷新响应会用 `upstream-provider-catalog` 或 `local-provider-catalog` 标明实际采用的来源。

## Codex OAuth Token 续租

对于已启用且保存了刷新 Token 的 OpenAI Codex Subscription 账号，TokenHub 会在后端启动时检查一次，之后每分钟检查一次。只有访问 Token 将在五分钟内过期时才会续租。数据库凭证租约保证集群部署中同一个账号只会由一个实例续租。在「Provider 渠道 > 高级 > 订阅额度」中，管理员可以点击「续租 Token」手动续租单个账号。手动续租用于故障恢复，不要重复点击：上游可能在续租响应中轮换刷新 Token，TokenHub 会自动保存返回的新值。如果 OpenAI 返回刷新 Token 已失效，TokenHub 会把账号标记为需要重新授权，停止后续定时续租，并向管理员显示重新授权提示。

### Kronk 本地推理

在「Provider 渠道」中选择 **Kronk**，即可连接独立运行的 Kronk Model Server。默认 Base URL 为 `http://127.0.0.1:11435/v1`，仅在自动模式且私网清单为空时自动放行；否则需要 `TOKENHUB_PROVIDER_UPSTREAM_ALLOW_LOOPBACK`。Kronk 运行在其他主机时，应填写可达的私网 IP，默认严格模式即可使用。Kronk 未启用认证时可将 application token 留空；启用认证后，TokenHub 只会将保存的密钥作为 `Authorization: Bearer <token>` 发送。连接测试会分别检查 `/v1/liveness`、`/v1/readiness` 和 `/v1/models`，从而区分进程可达、服务就绪和本地模型可用状态。

模型选择器通过 `GET /v1/models` 发现实时库存，并完整保留 Kronk 模型 ID 中的 `/`、`:` 和量化后缀。引入选中的库存后，在「模型目录」中创建对外标准模型名，再到「路由策略」将其映射到 Kronk 模型 ID。重复引入保持幂等。后续模型发现成功时，已从 Kronk 移除的模型会被标记为不可用，但不会删除其库存或路由；发现失败不会改写现有配置。

Kronk 路由支持 OpenAI-compatible Chat Completions、Responses 和 Embeddings，包括 SSE 流式输出。TokenHub 继续执行客户端认证、项目隔离、配额、审计、路由与故障转移策略；不会把调用方的 `Authorization` 请求头转发给 Kronk，也不会在管理响应、审计载荷、日志或上游错误响应中暴露保存的 Kronk token。

### Dify 应用

创建类型为 `dify` 的 Provider，即可把一个 Dify 应用作为 chat-completion 模型对外提供。Base URL 填 Dify 实例根地址（末尾带 `/v1` 会被自动归一），API key 填该应用「API 访问」页面中的 Service API key。一个 Provider 恰好对应一个 Dify 应用；路由到该 Provider 的模型名是 TokenHub 本地名称，照常在「模型目录」创建对外模型，再到「路由策略」完成映射。该 Provider 通过管理 API 以 `"type": "dify"` 创建，应用清单以自定义模型导入，连接测试通过 `GET /v1/parameters` 校验应用密钥，而不拉取模型列表。

Provider 选项决定应用协议：

| 选项 | 含义 |
| --- | --- |
| `dify_app_type` | `chat`（默认）对应 Chatflow、Agent、Chatbot 应用，走 `/v1/chat-messages`；`workflow` 对应 Workflow 应用，走 `/v1/workflows/run` |
| `dify_input_variable` | 接收拼接后完整对话的 Workflow 输入变量名；默认 `query` |
| `dify_output_variable` | 保存回答的 Workflow 输出变量名；默认 `answer`，找不到时依次尝试 `text`、`result`、`output` 以及唯一的字符串输出 |

网关对 Dify 无状态：每个请求都会开启新的 Dify 会话，完整的 OpenAI 消息列表会被拼接进请求，因此不会使用 Dify 侧的会话记忆。Chat 类应用从 Dify 的 `metadata.usage` 上报完整的 prompt、completion 和 total 用量；Workflow 运行只在 `total_tokens` 中上报运行总量，TokenHub 如实记录、不虚构输入/输出拆分，因此基于组件计价的成本核算取决于该模型的定价方式。

流式请求把 Dify SSE 事件映射为 OpenAI 分片：chat 应用为 `message` 与 `message_end`（Agent 应用的可见回答改经 `agent_message` 送达），workflow 应用为 `text_chunk` 与 `workflow_finished`；未收到终止事件就结束的 Dify 流会被视为截断而非完成。Dify Provider 仅支持 chat 与流式 chat；Responses 与 embeddings 请求返回 `501 provider_capability_not_supported`。

如果想让 Dify 应用反向通过 TokenHub 调用模型，在 Dify 内添加指向 TokenHub `/v1` 端点、使用 TokenHub API key 的 `OpenAI-API-compatible` 模型供应商即可，TokenHub 侧无需任何配置。

## 系统提示词转换处理

Claude Code 可能在 Anthropic Messages 请求的 `system` 数组开头插入归因文本块。该块包含可能随请求变化的客户端元数据，可能导致第三方上游无法复用原本稳定的提示词前缀。

每个 Provider 都可以设置 `system_prompt_transform_policy`。Provider 插件通过 `system_prompt_transform_default` provider policy capability 声明默认策略。新建第三方 Provider 在插件未声明其他默认值时使用 `strip`，以提高上游提示词前缀缓存复用率。已有 Provider 未配置该字段时继续保留归因块。旧的 `claude_code_attribution_policy` option 和 `claude_code_attribution_default` capability 仍作为升级兼容别名被接受。`strip` 只在第一个顶层 `system` 元素的 `type` 为 `"text"`，且文本严格以 `x-anthropic-billing-header:` 开头时移除该元素。字符串形式的 `system` 提示词、后续元素、带前导空格的文本及其他元素类型均不会被移除。

Provider Resource 默认继承 Provider 策略，也可以通过 `options.system_prompt_transform_policy` 将策略覆盖为 `preserve` 或 `strip`；省略该 Resource 选项即可恢复继承。TokenHub 会为每次路由尝试单独应用实际生效的策略，因此故障切换后的 Resource 会收到原始请求，再执行自身策略。审计载荷同样保留原始请求。`POST /v1/messages/count_tokens` 不会选择具体的 Provider Resource，因此仍按原始请求计数。

## Codex 指纹收敛

OpenAI Codex Subscription 资源可以在 Responses 或 Compact 请求发往上游前收敛客户端设备与会话标识。在账号资源中配置「Codex 指纹收敛」。默认的 `session` 模式会派生账号级稳定的 installation ID 和 session ID，并根据客户端原始会话派生稳定的 thread ID；`device` 只改写 installation ID，`full` 还会把所有客户端收敛到同一个 thread，`off` 则原样透传客户端标识。

该策略使用同一组预计算 ID 改写 Codex 协议请求头、`client_metadata` 及其内嵌的 `x-codex-turn-metadata`，确保一次请求在重试期间保持内部一致。在 `session` 和 `full` 模式下，原始 parent、fork 和 parent-turn 关系标识属于改写前的线程命名空间，因此会被移除。稳定值由 Provider Resource ID 派生，不会暴露保存的 OAuth 凭据。配置保存在 `options.codex_fingerprint_mode`；默认的 `session` 以省略该选项表示。需要回滚到透传行为时，将模式设为 `off`。

## Codex 用量重置资格

对于已启用的 OpenAI Codex Subscription 账号，打开「Provider 渠道」，编辑对应 Provider，再展开「高级 > 订阅额度」。账号卡片会显示 OpenAI 返回的权威剩余重置次数及最近到期时间。「重置套餐用量」会先弹出二次确认，确认后消耗 1 次不可恢复的资格，并重置当前符合条件的 Codex 用量窗口；该操作不会更改 ChatGPT 计费套餐。操作成功或幂等重试成功后，界面会重新拉取额度和重置资格明细。

重置操作的幂等状态会作为 `codex-quota-reset-operations` 类型的 `AdminResource` 记录写入现有管理资源表，因此不需要数据库结构迁移。成功和失败记录会持续保留且不会自动删除，因为它们用于阻止重放请求再次消耗重置资格；应将这些记录纳入正常的数据库保留和备份策略。升级时必须保留数据库。`pending` 或 `unknown` 记录会阻止同一账号发起不同的重置，服务重启后仍会在控制台恢复显示；在 OpenAI 返回确定结果前，只能使用相同的幂等键、预期次数和资格 ID 重试。

## Provider 库存、模型目录与发布

TokenHub 将模型生命周期拆成三个独立的管理区域：

| 管理区域 | 含义 |
| --- | --- |
| **Provider Channels** | 上游连接及其已引入的模型库存。基于目录创建 Provider 时必须至少选择一个模型，但只引入库存不会对客户端开放；自定义 Provider 可以先空建，待上游连接可用后再加载模型。 |
| **模型目录** | 只管理提供给业务应用的对外模型，即 API 契约。可以从内置参考模板或空白自定义模型开始，选择初始 Provider 线路；也可以通过**从 Provider 引入**，为每个选中的上游模型创建同名对外模型及一条路由。这里的价格是统一对客价格，不随实际命中的 Provider 路由变化。 |
| **Routing Policies** | 管理对外模型的 Provider 映射，并细调优先级、权重、项目作用域、流量分配和故障转移策略。 |

先添加 Provider 并引入库存。需要自定义对外契约时，从内置参考目录挑选模型或选择空白自定义模型，选择至少一条初始 Provider 线路并设置统一对外价格。所选模板会带出模型名、能力、上下文和建议价格，保存前均可调整。创建后，映射的新增、修改和删除只在 Routing Policies 中进行。模型目录只保留只读的上游摘要，行内入口会打开 Routing Policies 并筛选当前对外模型；Provider 渠道列表的“配置路由”会进入完整的 Routing Policies 页面，以便新增映射。例如，可以向客户端开放 `DeepSeek`，但将它路由到 `OpenAI Production / gpt-4.5`。同一个 Provider 模型可以支持多个对外别名，一个对外模型也可以路由到多个 Provider。

需要直接沿用上游模型 ID 时，打开**模型目录 > 从 Provider 引入**，选择已有且已启用的 Provider，再逐个勾选或批量选择已引入模型。搜索会缩小可选列表；批量选择只影响匹配结果，保留搜索范围之外的选择。已禁用或适配器不支持调用的模型不可选。保存前可查看一一对应关系：每个上游 ID 分别生成一个同名对外模型，以及指向当前 Provider 的一条路由。

逐个确认对外售价，也可以向所选模型统一应用输入价和输出价。音频模型还需明确填写每秒美元价格；重排序模型可填写搜索单元价格。上游成本与对外售价仍分别维护，未知价格不等于免费。对于尚未确认零按量成本的订阅模型，可以显式确认按量成本为 0，订阅费用另行核算；这不会替你设置对外售价。其他尚未确认的上游成本需先在 Provider 库存中配置。成本确认先于模型创建保存；即使后续创建失败，已确认的成本仍会保留。

选中模型后，**引入所选模型**可点击并检查必填项。底部会提示未填完整或无效的对外价格，订阅成本确认也固定在引入按钮旁。价格缺失或无效时，点击引入会清除搜索筛选并定位第一个待填写的价格，不会保存任何内容。统一价格只有点击**应用到所选模型**后才生效；若对客免费，请明确填写 `0`。价格填写完整后，按需确认订阅成本，再次点击引入即可。缺少必填项时点击引入会显示明确的错误提示。所选模型全部引入成功且目录刷新完成后，弹窗会自动关闭并显示更新后的模型目录；如有模型引入失败或目录刷新失败，弹窗保持打开，在底部显示结果和错误，剩余模型重试成功后也会自动关闭。

已有对外模型的同名项不可引入，因此不会覆盖其价格或路由；仅用作参考模板的同名条目可以提升为对外模型。每个模型与初始路由一起保存；批量操作允许部分成功，对话框会保留成功结果，重试时只处理尚未完成的项目。需要为已有对外模型增加其他 Provider 时，请使用**路由策略**。

内置 StepFun 渠道会严格区分普通 API 与 Step Plan 凭据：`StepFun (China)` 和 `StepFun (Global)` 使用按量付费的 `/v1` 地址；`StepFun Step Plan (China)` 和 `StepFun Step Plan (Global)` 使用订阅专用的 `/step_plan/v1` 地址。普通 API 与 Step Plan 的 Key 和 Base URL 不能混用，请选择与 Key 所属环境一致的渠道。

Provider 模型价格代表真实上游成本，用于内部审计；模型目录价格代表统一对外收费，用于客户计费估算、额度计算、指标和用量报表。路由只选择上游实现，不会改变对外价格。chat 模型还可以跟随指定且已确认的 Provider 模型定价策略，所有线路使用同一价格来源。可视化分时编辑、准入快照、来源不可用时的处理及适用边界见[供应商分时价格与对外价格跟随](billing-pricing.md#供应商分时价格与对外价格跟随)。

当 Provider 渠道、模型目录或路由策略还没有配置数据时，控制台会展示同一套三步引导：引入 Provider 库存、从参考目录或直接从 Provider 创建对外模型、再配置路由。主操作按钮始终指向最早尚未完成的前置步骤，避免管理员进入当前还无法完成的表单。

「发布状态」与「运行健康」相互独立。模型要出现在 `GET /v1/models` 中，必须同时满足：对外 `Model` 已启用、至少有一条已启用 `ModelRoute`，且在 API Key 配置了模型白名单时获得授权。Provider 或 Provider Resource 短时不健康不会改变该列表，只会影响当前请求能否成功，并在目录和路由诊断中单独展示。下线对外模型会将它从 `GET /v1/models` 移除，但保留映射，便于之后重新发布。

### GPT-6 模型

标准模型目录和内置 OpenAI Provider 库存已包含 `gpt-6-astra`。创建模型时选择它，并配置有访问权限的上游路由；目录收录不代表获得上游权限。Codex 订阅库存仍从账户发现。支持的推理档位为 `low`、`medium`、`high`、`xhigh`、`max`；Codex 探测和 Anthropic 到 Codex 的转换会保留 `max`。

模板采用 OpenAI Standard 每百万 token 价格：输入 10 美元、缓存读取 1 美元、缓存写入 12.50 美元、输出 50 美元。输入超过 272,000 token 时，OpenAI 对整个请求的输入及缓存价格乘以 2，输出价格乘以 1.5。Provider 阶梯元数据记录了该差异；标准模板的固定价格不会自动应用上下文阶梯或 Batch/Flex/Fast 折扣及加价，请单独配置适用价格。参见 [OpenAI 模型说明](https://developers.openai.com/api/docs/models/gpt-6-astra)。

同一目录还包含 `gpt-6.1-sol`、`gpt-6-sol` 和 `gpt-6-luna`，上下文窗口均为 1,050,000 token，最大输出均为 128,000 token。GPT-6.1 Sol 支持 `low`、`medium`、`high`、`xhigh`、`max` 推理档位；工具调用必须使用 Responses，Chat Completions 仅支持不带工具的请求。GPT-6 Sol 和 GPT-6 Luna 还支持 `none`；通过 Chat Completions 调用工具时须设置 `reasoning_effort=none`，启用推理的工具调用须使用 Responses。启用推理时不支持采样参数。这些条目仅补充目录元数据，使用前仍须配置有权限的 Provider 路由并验证上游访问。参见 [GPT-6.1 Sol](https://developers.openai.com/api/docs/models/gpt-6.1-sol)、[GPT-6 Sol](https://developers.openai.com/api/docs/models/gpt-6-sol) 和 [GPT-6 Luna](https://developers.openai.com/api/docs/models/gpt-6-luna) 官方说明。


## 自定义上游请求头

在「Provider 渠道」中，可以在 Provider 连接设置或 Provider Resource 高级设置里添加固定自定义请求头。Provider 请求头是默认值；Resource 中名称相同（不区分大小写）的请求头会在该次实际路由尝试中覆盖 Provider 值。因此切换账号资源时，TokenHub 会为每个选中的 Resource 重新计算最终请求头。例如，可在 Provider 级设置 `User-Agent: TokenHub-Custom-Client/1.0`，再在各 Resource 上分别覆盖 `X-Tenant`。

最终请求头会一致应用于连接测试、自定义模型发现、OpenAI 兼容的 Chat Completions、Responses、Embeddings、Images（包括流式请求和图片编辑）、原生 Anthropic Messages 以及 Gemini 请求。Azure OpenAI 与 OpenAI Codex 适配器会自行管理协议身份，因此不支持自定义请求头。

凭据或租户 Token 应标记为敏感值。TokenHub 会加密保存敏感值，在管理响应和预览中遮盖，并从审计快照中排除所有请求头值。编辑已保存的敏感行时，保持遮盖值不变或留空即可保留原密钥；删除整行才会清除。非敏感值仍对管理员可见。

TokenHub 禁止鉴权头、API Key 与 Cookie 凭据头、转发身份头、`Content-Type`、`Content-Length`、`Host`、`Anthropic-Version`、`Anthropic-Beta`、`OpenAI-Organization`、`OpenAI-Project` 等协议专用头，以及逐跳和传输头。请求头名称必须合法且不区分大小写唯一；值不能为空，也不能包含 HTTP transport 拒绝的控制字符。最终合并配置最多 32 个请求头，名称最长 128 字节，单值最长 4 KiB，总大小不超过 16 KiB。违反规则的旧数据会通过 `header_validation_errors` 提示，修正前不会应用到上游请求。

## 模型路由策略

管理页面统一使用相同的策略名称：Jev 智能路由、固定比例、自适应、质量优先、成本优先、主备顺序和综合评分。

管理控制台按整个对外模型配置一次路由策略。打开模型卡片并选择策略 Tab，当前 Tab 会说明适合场景、实际选择行为、参数含义和具体示例。在该策略下调整各 Provider 显示的参数，然后点击「应用策略」。策略及全部 Provider 参数会原子保存，模型不会处于部分更新的中间状态。

使用固定比例时，直接在各 Provider 旁填写相对权重。例如两个 Provider 分别设置 75 和 25，界面会显示目标占比 75% 和 25%。自适应模式把这些值作为基础权重，再动态调整实际配额；质量优先、成本优先和综合评分模式只展示各自相关的评分参数。这些策略都会把符合条件的 Provider 放入同一个流量池。只有「主备顺序」使用 Provider 顺序，可拖动线路设置第一、第二及后续选择。

| 策略 | 行为 |
| --- | --- |
| `priority_weighted` | 将同一优先级下各路由的配置权重作为目标流量比例。例如权重分别为 75 和 25 时，在有代表性的请求量下目标比例为 75:25。 |
| `adaptive` | 以配置权重为基础，使用近 15 分钟内实际发起的调用动态调整有效权重。单条路由积累 5 个样本后开始自适应，近期成功率和成功请求延迟共同影响流量占比；调整范围设有上下限，避免线路饿死或比例剧烈波动。 |
| `quality` | 每次固定先尝试质量分最高的 Provider；只有评分相同时才用权重决定先后。 |
| `cost` | 每次固定先尝试成本效率分最高的 Provider。分数越高表示越省、越优先。 |
| `priority_only` | 严格按 Provider 列表执行主备切换，正常情况下不分流。 |
| `balanced` | 使用 `权重 + 质量分 + 成本分` 作为有效权重进行概率分流，以兼容旧配置；新配置通常应选择固定比例或自适应。 |

Provider 连接信息和项目限制仍按线路配置。编辑单条 Provider 线路时，只调整上游模型、项目作用域、粘性会话和状态；整体策略、权重与评分统一在模型策略区域编辑。`all` 对所有项目开放；`include` 仅对选中的项目开放；`exclude` 对选中项目之外的其他项目开放。系统会先按项目过滤路由，再执行流量分配和故障转移，界面中的目标占比也会基于过滤后的可用 Provider 重新计算。

如果私有项目只能调用内部模型，可为内部 Provider 路由设置 `include`，并选中这些私有项目；再为对应的外部 Provider 路由设置 `exclude`，选择同一批项目。这样私有项目只会命中内部线路，其他项目仍走外部 Provider。

项目作用域也会影响模型发现：除了模型启用状态和 API Key 模型白名单外，只有调用方 API Key 所属项目至少存在一条已启用且符合项目作用域的路由时，对外模型才会出现在 `GET /v1/models` 中。

### Jev 请求兼容性

Jev 在语义选模前检查请求接口、模型输入／输出能力、上下文预算、参数声明及配置的推理条件。Responses 续接请求也使用同一检查。空的 `supported_parameters` 不再代表支持所有参数：可选模型参数须有显式声明或已配置的能力契约。未知参数仍会被拒绝，除非管理员显式声明支持。

已导入的 Provider 模型可在 metadata 中指定 `request_parameter_profile: openai-chat-responses-v1`，同时明确配置 `endpoints`。该协议配置提供 `include`、`truncation`、`service_tier`、`safety_identifier` 等通用控制字段，并根据工具能力识别工具控制字段。Responses 的 `text.format` 请求结构化格式时，仍要求模型支持结构化输出；采样字段仍需模型声明。`reasoning_effort_options` 和 `reasoning_effort_default` 描述推理档位；`sampling_requires_reasoning_effort` 限制采样条件，`chat_tools_requires_reasoning_effort` 指定 Chat 工具调用所需档位或 `unsupported`。可选的 `request_parameter_denied` 是逗号分隔的显式禁用列表，优先于其他允许规则。协议配置不授予上游账号权限，也不替代上游请求格式校验。

`service_tier`、`safety_identifier`、`prompt_cache_options`、`prompt_cache_retention` 和 `store` 这类与端点无关的协议控制字段在适配器原样转发 OpenAI 请求体、且上游提供入站端点时无需声明即可接受，因为网关自己处理它们，而不是把它们当作模型能力。协议桥接（Anthropic、Gemini）和把请求翻译成私有协议的适配器（订阅工作器）仍以声明的字段集为准，被它们丢弃的字段继续被拒绝；`request_parameter_denied` 仍可显式拒绝。`include`、`truncation`、`max_tool_calls`、`text` 和 `stream_options` 只属于 Responses，仍由协议配置门控，因为旧式桥接可能无法理解。`store` 本就属于 Responses 请求信封、在 `/v1/responses` 上已经免声明，现在在 `/v1/chat/completions` 上也同样免声明，不再因端点不同而行为不一致。

GPT-6 Sol／Luna 系列目录条目已携带这些配置，已导入的库存不会自动重写，未启用协议配置的旧线路保留已有协议桥接行为。即使语义评估器关闭、Jev 使用确定性回退，准入检查仍会执行。升级已有 Jev 线路前，应检查其 Provider 模型并测试代表性请求，尤其要检查参数声明为空的库存。更新已有条目时只调整 metadata，保留其他元数据及已配置价格。重新导入会替换 Provider 模型记录，包括价格和状态，不能当作仅更新元数据的操作。其他供应商应使用已核实的自身声明；仅因接口接收 OpenAI 形状的 JSON，不能推断其支持该协议配置。

管理员可在审计中查看 action 为 `routing.jev_admission` 的候选淘汰事件，其中记录候选或绑定路由、固定原因码及已识别的参数名；未知字段名统一替换为 `unknown`。事件不记录提示词、请求参数值、凭据或完整请求体。原因码包括 `parameter_not_declared`、`sampling_reasoning_conflict` 和 `parameter_endpoint_mismatch`。公开错误仍为 `jev_no_eligible_candidates`（503）或 `jev_previous_route_unavailable`（409），不披露候选库存。`jev_no_eligible_candidates` 响应新增 `details`：`stage` 为 `jev_admission`、`upstream_attempted` 为 `false`，`reasons` 按参数对所有被拒候选聚合，每项包含 `candidate_count`，按参数名排序，超过十项时截断并标记 `truncated: true`；审计事件在逐候选明细旁记录同一份汇总。

### 作用域路由策略

可在「作用域策略」中为全局网关、项目或 API Key 绑定独立路由策略。TokenHub 按 API Key、项目、全局的顺序解析且只选择一个有效策略。一旦命中更高优先级的绑定，即使该策略已停用、存在冲突或筛选后无合格候选，也会安全拒绝而不会回退到低优先级作用域。每个作用域对象最多绑定一个策略；未绑定的策略定义可以提前准备，不影响流量。

模型访问权先于路由执行。项目和 API Key 均支持 `inherit`（继承）与 `restricted`（限制）模式。限制列表会与所有上层列表取交集，因此 API Key 不能扩大项目权限；`restricted` 且列表为空表示禁止全部模型。为保持兼容，在访问模式上线前创建、且模式与列表均为空的记录仍按继承处理。`GET /v1/models` 使用同一有效访问范围，并要求至少存在一条被有效路由策略允许的路由。

「Key 管理」默认按 Key 名称搜索。有用户查看权限时，可切换到「归属用户」，输入用户名、姓名或邮箱的一部分，跨页查找发给该用户的 Key。

修改已有 Key 的模型权限时，打开「Key 管理」，点击该 Key 行的「编辑」，设置「模型访问模式」。选择 `restricted` 后，在允许列表中填写以逗号分隔的模型名称；留空表示禁止全部模型。选择 `inherit` 可恢复继承项目的有效模型范围。保存会更新原 Key，不会轮换密钥；列表的「模型」列会显示保存后的访问范围。编辑操作要求当前账号拥有该 Key 的管理权限。

作用域策略可约束模型名、Provider、Provider Resource、必需路由标签、资源地域和资源环境，也可覆盖路由算法。路由标签在模型路由上配置，地域与环境在 Provider Resource 上配置。已有的路由项目作用域会与这些约束取交集。流量分配、会话/缓存亲和、半开恢复和故障转移都在筛选之后运行，不会把已排除路由重新加回候选池。因此内部模型专属策略会安全失败，而不会静默跨界到外部 Provider。

策略预览/模拟面板接收项目、API Key 和模型，展示有效策略、访问判定、最终路由，以及每个候选的安全允许/排除原因。策略失败使用 `routing_policy_unavailable`、`routing_policy_conflict` 和 `routing_policy_no_candidate` 等可诊断错误码，不暴露凭据。请求日志记录 `routing_policy_id`、`routing_policy_scope` 和 `routing_policy_priority`；通用策略创建/更新/删除以及显式绑定/解绑操作也会写入管理员审计事件。

管理 API 通过 `/api/admin/resources/routing-policies` 提供通用资源 CRUD，并提供 `POST /api/admin/routing-policies/{id}/bind`、`POST /api/admin/routing-policies/{id}/unbind` 和 `POST /api/admin/routing-policies/simulate`。同一执行规则适用于 OpenAI 兼容模型请求、Anthropic Messages、图像生成和管理员 Playground。

## Provider 资源自动恢复

同一 API 密钥在同一资源上连续失败达到 `TOKENHUB_RESOURCE_KEY_FAILURE_THRESHOLD` 次（默认 `3`）后，仅该密钥在此资源上进入冷却。网关会尝试其他符合条件的资源，若无可用资源则返回 `429 api_key_resource_cooling_down`。密钥与资源共用冷却和退避设置。

资源连续失败达到 `TOKENHUB_RESOURCE_FAILURE_THRESHOLD` 次且涉及至少 `TOKENHUB_RESOURCE_DISTINCT_KEY_THRESHOLD` 个不同密钥（默认 `2`）时，资源才会对所有密钥进入冷却。一次成功会结束资源的连续失败记录，其他密钥仍保持各自的冷却状态。将不同密钥数阈值设为 `1` 可允许单个密钥触发全局冷却和 `provider_resource_cooling_down` 告警。无密钥探测仅使用资源失败次数阈值。

| 阶段 | 行为 |
| --- | --- |
| 摘除 | 该资源在 `TOKENHUB_RESOURCE_COOLDOWN_SECONDS` 内不参与路由 |
| 半开 | 冷却期满后，只放行一个请求作为试探，其余请求仍被拒绝 |
| 恢复 | 试探请求成功到达上游即关闭熔断、重置失败计数，并产生 `provider_resource_recovered` 告警 |
| 重新摘除 | 试探失败会立即进入下一轮冷却，每次翻倍，上限为 `TOKENHUB_RESOURCE_COOLDOWN_MAX_SECONDS` |

只有试探请求自身成功才能关闭熔断；熔断触发时已经在途的请求无论结果如何都无法关闭它。计不计入失败，取决于这次上游失败说明了资源的什么问题，而不是调用方看到的状态码。客户端中途断连、策略拒绝、模型不支持、上游判定请求本身格式错误，以及其它「问题出在请求而非账号」的情况，既不计入失败、也不清零失败计数，因此「失败、断连、失败」这样的交替模式仍然会触发熔断。凭据被拒、账号无法计费、限流以及上游自身故障则会计入失败。

在控制台对资源执行「测试」时，如果适配器支持主动探测，资源仍会立即恢复，因为该探测会发起一次真实的上游请求。禁用资源仍然是管理员的最高优先级操作：被禁用的资源无论上游是否正常，都不会被自动恢复。

## 上游错误分类

一次上游失败要分别回答三个问题，单个状态码无法同时答对：告诉调用方什么、路由要不要换下一个候选、这次尝试要不要计入 Provider Resource 的失败次数。格式错误的请求换任何 Provider 都是错的，因此直接返回给调用方、不再切换；凭据被拒只属于某一个账号，因此请求继续切换、并由该账号承担失败计数。

| 上游 | 调用方看到 | 错误码 | 是否换候选 | 是否计入资源失败 |
| --- | --- | --- | --- | --- |
| `400`、`422` | 同一状态码 | `provider_invalid_request` | 否 | 否 |
| `401`、`403` | `502` | `provider_auth_error` | 是 | 是 |
| `402` | `502` | `provider_payment_required` | 是 | 是 |
| `404` | `502` | `provider_model_not_found` | 是 | 否 |
| `408` | `504` | `provider_upstream_timeout` | 是 | 是 |
| `413` | `413` | `provider_invalid_request` | 否 | 否 |
| `429` | `429`，并带 `Retry-After` | `provider_rate_limited` | 是 | 是 |
| `502`、`503`、`504` | 同一状态码 | `provider_upstream_unavailable` | 是 | 是 |
| 其它 `5xx` | `502` | `provider_upstream_error` | 是 | 是 |
| 其它 `4xx` | `502` | `provider_error` | 否 | 否 |

上游的 `401` / `403` 不会原样透传：它表示网关自己配置的该 Provider 凭据被拒绝，调用方看到 `401` 会误以为自己的 TokenHub API Key 失效。出于同样原因，这两种情况不会把上游响应体返回给调用方——Provider 常在其中回显被拒绝的密钥。原始状态码会记录在每次路由尝试的 `upstream_status` 上，供运维查看。

每次路由尝试都会同时记录两者：`status_code` 是告诉调用方的状态，`upstream_status` 是 Provider 实际返回的状态。

## 请求用量审计

「请求日志」中的每条记录会显示 Token 总量和对外计费金额。拥有全局运维可见权限的管理员还可以在详情面板查看根据命中 Provider 模型计算的真实成本；其他用户不会收到该成本字段。详情面板会在上游返回数据时保留完整计费明细，包括缓存读、缓存写和音频输入 Token，以及推理、音频、接受预测和拒绝预测输出 Token；Provider 未返回的字段显示为 0。输入和输出总量已经包含对应明细，不能再次相加，否则会重复计算。

## 调用方取消

确认的调用方断开会在请求及其已调用的路由尝试中记录为 `499/request_cancelled`。分类要求原始调用方上下文已取消，并且错误来自取消或可识别的连接断开。内部取消、协调租约丢失、带类型的供应商或护栏失败以及超时仍属于需要处理的错误。成功完成后发生的调用方取消不会改变成功结果。取消不会触发供应商故障转移或推理强度重试，也不会惩罚或恢复供应商熔断器。已提交的 SSE 响应保留原有 HTTP 状态；记录的 499 不会替换该响应，也不会追加成功结束标记。

只有精确的 `499/request_cancelled` 组合会从请求日志的错误视图以及运营用量、API Key 和用量报表的错误总数中排除。**请求日志** 的 **客户端取消** 计数和筛选项会显示这些请求；成功率按成功 /（成功 + 失败）计算，分母为零时显示长破折号（—）。这些请求仍计入总流量、延迟、Token 和费用统计，但不计为成功。搜索 `499` 还会包含其他仍计为错误的 499 结果。历史记录不会被改写。仅保留适配器已报告的用量，不会估算上游用量帧到达之前消耗的 Token。

使用 `sum(tokenhub_gateway_requests_total{status_code="499",error_code="request_cancelled"})` 统计取消数量，或使用 `sum(rate(tokenhub_gateway_requests_total{status_code="499",error_code="request_cancelled"}[5m]))` 查看取消速率。请求和尝试指标保留这些结果，已输出字节的取消流会增加 `tokenhub_gateway_stream_interruptions_total{error_code="request_cancelled"}`。根追踪和尝试追踪保留状态与错误码，但观察级别和 OpenTelemetry 状态不标记为错误。

版本化 Token 费用分析 API 保持现有的 `success`/`error` 契约：取消请求在该导出及其相关指标中仍归为 `error`。这一点与运营失败总数不同，且不会新增导出状态。现有 Responses 作业取消和工作进程丢失的状态转换保持不变；`response_cancelled_worker_lost` 仍属于运营错误。

## 指标

TokenHub 可以在 `GET /metrics` 暴露 Prometheus 指标。该功能默认关闭，需设置 `TOKENHUB_METRICS_ENABLED=true` 才会启用；关闭时不采集任何数据，端点返回 404。该端点始终需要鉴权：指标会泄露模型名、Provider 和资源标识以及花费，因此不允许匿名访问。请使用 `Authorization: Bearer <token>`，令牌取自 `TOKENHUB_METRICS_TOKEN`；该变量为空时回落到管理员令牌。建议配置独立令牌，避免把管理员凭据放进 Prometheus 抓取配置。通过查询参数传令牌会被拒绝，因为它会被记进访问日志。

| 指标 | 类型 | 含义 |
| --- | --- | --- |
| `tokenhub_gateway_requests_total` | counter | 逻辑模型 API 请求数。一次请求即使经过多个候选失败转移也只计一次。 |
| `tokenhub_gateway_request_duration_seconds` | histogram | 端到端耗时，包含失败转移。分桶上限为 300 秒。 |
| `tokenhub_gateway_route_attempts_total` | counter | 物理候选尝试数。`rate(route_attempts_total) / rate(routed_requests_total)` 即为平均失败转移深度；`routed_requests_total` 只统计真正发起过尝试的请求，因此从未到达任何 Provider 的拒绝流量不会稀释该比率。`invoked` 标签可单独区分因容量不足被跳过的候选。`status_code` 为网关映射后的状态（上游 401 会报告为 502）；原始上游状态见 `RouteAttemptLog`。 |
| `tokenhub_gateway_attempt_duration_seconds` | histogram | 单个被调用（invoked）尝试的完整耗时，围绕整个尝试测量：上游传输、流式翻译与写入客户端。流式调用因此包含慢客户端背压时间；网关自身开销单独见 `overhead_seconds`。不包含因容量被跳过的候选。 |
| `tokenhub_gateway_routed_requests_total` | counter | 至少发起过一次候选尝试的逻辑请求数——失败转移深度比率的尝试承载分母。其 `provider_type` 标签为最后一个尝试的候选；跨 Provider 失败转移时，请按 `model` 而非 `provider_type` 聚合深度比率。 |
| `tokenhub_gateway_overhead_seconds` | histogram | 网关自身开销的近似值：端到端耗时减去被调用尝试耗时之和，负值截断为 0。已在路由阶段被接纳、但在任何尝试前失败的请求，其开销计为完整端到端耗时。图像作业的端到端耗时包含队列等待，因此其开销为上限估计。 |
| `tokenhub_gateway_time_to_first_byte_seconds` | histogram | 流式请求的客户端体感首字节延迟，从本地受理参考点开始计算，因此包含失败转移重试时间。空 body 的 200 响应会在流结束时记录首字节。 |
| `tokenhub_gateway_stream_interruptions_total` | counter | 首字节写出后失败的流式请求。`error_code` 为最终分类的错误码：上游 HTTP 级失败保留其错误码，确认的调用方取消使用 `request_cancelled`，其他传输级失败归一为 `internal_error`。 |
| `tokenhub_gateway_requests_in_flight` | gauge | 正在处理的模型 API 请求数，不含管理后台流量和抓取请求。 |
| `tokenhub_gateway_tokens_total` | counter | 按类型统计的 Token：`prompt`、`completion`、`cached`、`cache_write`、`reasoning`。 |
| `tokenhub_gateway_cost_usd_total` | counter | 使用模型目录价格计算的统一对外计费估算；Provider 真实成本只保留在有权限的请求审计中，不进入该指标。 |
| `tokenhub_gateway_rate_limit_hits_total` | counter | 按实际生效的策略作用域和限制类型统计被拒请求；仅 `api_key` 限制使用短哈希 `key_ref`，继承自全局、项目和团队的限制统一使用 `none`，以控制时间序列基数。 |
| `tokenhub_gateway_trace_completions_total` | counter | 已完成调用在链路导出中的去向：`converted` 或 `dropped`。仅在开启追踪时存在。 |
| `tokenhub_gateway_trace_spans_total` | counter | span 在 OTLP 导出中的结果：`exported` 或 `failed`。仅在开启追踪时存在。 |

同时暴露 Go 运行时和进程指标。

**Token 各类型之间不是互斥划分，不能相加。** `prompt` 已经包含 `cached` 和 `cache_write`，`reasoning` 是 `completion` 的子集，相加会重复计算。

在路由之前就被拒绝的请求（API Key 无效、额度耗尽、模型不存在）只增加请求计数。它们没有到达任何 Provider，因此不产生 Token、成本和耗时。对应的尝试承载计数 `routed_requests_total` 只统计到达过至少一个候选的请求，因此拒绝流量突发不会稀释失败转移深度比率。目录中不存在的模型名会被记为 `unknown` 而不是原样上报，避免客户端用随机模型名刷高时间序列数量。

标签为 `model`、`provider_type`、`provider_id`、`resource_id`、`status_code`、`error_code` 和 `stream`。上游失败不再统一上报为 `status_code="502"` 加 `provider_error`，而是使用「上游错误分类」一节列出的状态码与错误码，按旧取值匹配的看板和告警需要相应更新。设置 `TOKENHUB_METRICS_PROJECT_LABEL=true` 会追加 `project_id`，使每个网关指标的时间序列数量按活跃项目数成倍增长；除非确实需要按项目看板，否则建议保持关闭，按 Key 的归因请改用用量报表。

常用 PromQL 示例：

```promql
# 每个模型的平均失败转移深度。
sum by (model) (rate(tokenhub_gateway_route_attempts_total[5m]))
/
sum by (model) (rate(tokenhub_gateway_routed_requests_total[5m]))

# 网关开销的 P99。必须先按 bucket 聚合再调用 histogram_quantile；
# 两个聚合后的分位数相减在数学上是无效的。
histogram_quantile(
  0.99,
  sum by (le, stream) (rate(tokenhub_gateway_overhead_seconds_bucket[5m]))
)
```

多实例部署时，直方图分位数可基于所有实例的 `sum(rate(..._bucket)) by (le)` 计算，因为每个 bucket 都是计数器。`tokenhub_gateway_requests_in_flight` 是 gauge，若需要按实例并发则聚合时需保留 `instance` 标签；跨实例求和得到的是总并发请求数。

如果指标需要 push 而不是被抓取，可以让 OpenTelemetry Collector 的 `prometheus` receiver 抓取该端点再转发。链路追踪是另一路信号，由网关直接推送，见下节。

## 链路追踪导出

TokenHub 可以通过 OTLP/HTTP 为每次网关调用导出一条 OpenTelemetry 链路。每条链路包含一个代表该请求的根 span，以及每个进入调用流程的候选各一个 generation span，因此一次故障转移会同时呈现两个候选，以及各自消耗的 Token 与成本。因容量不足而被跳过的候选从未触达 Provider，改为记录成根 span 上的一个 event。指标只能告诉你延迟升高了，链路能告诉你是哪个账号服务了这次请求、花了多少钱。该功能默认关闭：它会把运行数据发送到另一个系统。

`TOKENHUB_TRACING_ENDPOINT` 需填写 OTLP traces 的完整信号级 URL（含完整路径），网关按原样使用、不追加任何路径——因为猜测出来的路径后缀只会表现为静默的 404，而不是启动报错。不带路径，或带有 query、fragment、userinfo 的 URL 会在启动时被拒绝，而不是被悄悄导出到别处。任何 OTLP/HTTP 后端都可以接入；**不需要 OpenTelemetry Collector**，因为网关直接使用 OTLP over HTTP，而不是 gRPC。

接入 Langfuse：

```bash
TOKENHUB_TRACING_ENABLED=true
TOKENHUB_TRACING_ENDPOINT=https://cloud.langfuse.com/api/public/otel/v1/traces
TOKENHUB_TRACING_HEADERS="Authorization=Basic $(printf '%s' 'pk-lf-...:sk-lf-...' | base64),x-langfuse-ingestion-version=4"
```

属性映射面向 Langfuse v4 的摄入模型；该版本对自建部署已 GA，并且是 2026-04-14 之后创建的 Langfuse Cloud 组织的默认版本。自建 Langfuse v4 除 PostgreSQL、Redis 和对象存储外，还要求 ClickHouse 25.12 或更高版本。TokenHub 不会把 Langfuse 打包进自己的 Compose 文件：那是另一套有独立升级周期的有状态服务，把两者耦合会让一次 Langfuse 迁移变成网关停机。

是否导出提示词和响应，与是否开启追踪是两个独立决策，`TOKENHUB_TRACING_CAPTURE_PAYLOADS` 默认关闭。关闭时链路依然携带状态码、耗时、每次尝试所用的 Provider 与资源、Token、成本、传输方式和上游请求 ID。开启后，请求与响应体会经过与本地 payload 日志相同的脱敏与截断；上游错误文本同样按 payload 对待，因为上游错误里可能夹带响应体、URL 或账号标识。

Token 用量与成本只挂在 generation span 上，绝不挂在根 span 上。Langfuse v4 按 observation 聚合，若在根上重复携带，项目总量中的每个 Token 和每一分钱都会被算两遍。Token 计数在导出时还会被改写为互斥的分桶。TokenHub 的输入与输出总数本身已包含各自的明细类别——输入侧的缓存命中、缓存写入、音频，输出侧的推理、音频、预测——而 Langfuse 会把收到的分桶直接相加，因此每项明细都要从所属总数中扣除，并以剩余额度封顶。导出的成本只有对外计费金额；Provider 自身成本不导出，它被 TokenHub 有意限制在特权请求审计中。

![Langfuse 中的一次故障转移链路：根请求 span、两次失败的不可达账号尝试，以及最终提供服务、带有自身 Token 数与成本的 generation](../assets/screenshots/tracing-langfuse-trace-en.png)

链路 ID 与 span ID 都由请求 ID 推导而来，因此返回给客户端的 `x-request-id` 无需任何对照表即可直接定位到对应链路。但这只是查找便利，**不是**去重保证：Langfuse 对已见过的 span ID 仍可能生成重复 observation。因此导出重试被关闭，投递语义是 at-most-once——因瞬时故障丢失的批次不会重发。对携带 Token 数与花费的链路来说，成本被算多了才是更糟的失败；何况这条管道在饱和时本来就是丢弃而非等待。Playground 流量会带上 `playground` 标签导出，便于从成本分析中排除；在路由之前就被拒绝的请求同样会导出，因为额度或准入失败往往正是你要排查的对象。

![Langfuse 链路列表中并列展示的网关流量、Playground 流量与被拒绝请求，可按标签过滤](../assets/screenshots/tracing-langfuse-list-en.png)

导出永远不会拖慢请求。完成事件先入队，由独立的 goroutine 转换成 span；队列满时直接丢弃该事件，而不是让它排队等待。丢弃数计入 `tokenhub_gateway_trace_completions_total` 的 `outcome="dropped"`，并且每分钟最多记录一条日志，这样 Langfuse 里的空档就能与「网关本来就没有流量」区分开。是否真正送达则单独计入 `tokenhub_gateway_trace_spans_total`——队列打满和后端拒收是两类不同的问题，处理方式也不同。图片生成任务目前尚未纳入追踪：它们在 worker 上异步完成，需要先单独设计幂等方案。

## Prompt Cache 计价

模型目录支持按每百万 Token 配置可选的缓存读取价和缓存写入价。未配置缓存写入价时，TokenHub 会按普通输入价计算缓存写入 Token，以保持历史估算兼容。若 Provider 区分缓存创建时长，还可以配置 `cache_write_5m_price_usd_per_1m` 和 `cache_write_1h_price_usd_per_1m`；剩余缓存写入 Token 使用通用缓存写入价。缓存读取价留空时，DeepSeek V4 Pro 按标准输入价的约 0.83% 估算，其他 DeepSeek 模型按 2% 估算，其余非 Embedding 模型按 10% 估算。模型定价表会标记估算值，并在悬停时说明采用的比例。

用量记录会在总 `estimated_cost_usd` 之外暴露 `input_cost_usd`、`cache_read_cost_usd`、`cache_write_cost_usd` 和 `output_cost_usd`，方便报表审计最终费用如何由 Provider usage 组成。

模型记录和 Provider 模型库存也支持 `pricing_periods`：一个按时间段覆盖价格的 JSON 数组。每个时间段可以包含 IANA `timezone`、`HH:MM` 格式的本地 `start_time` 和 `end_time`、可选的 RFC 3339 `effective_from` 和 `effective_until`，以及输入或输出价格字段。TokenHub 按请求开始时间选择价格，首个匹配的时间段生效；时间窗口可以跨午夜。

## 目录元数据恢复

删除对外模型时，系统会删除其关联路由。如果 `data/model-catalog.yaml` 或 `TOKENHUB_MODEL_CATALOG_FILE` 指定的文件中有完全同名的条目，原始参考模板会立即重新出现在模型选择列表中。目录中没有对应条目的纯自定义模型会直接删除。其他模型的价格和配置保持不变。

要在不重启服务的情况下恢复以前删除的模板，请以管理员身份调用 `POST /api/admin/models/restore-defaults/missing`。该接口仅补齐缺失的目录条目，`restored` 返回本次补齐的数量。它不会恢复路由，也不会将模型发布到 `GET /v1/models`。「系统设置 → 基础设置 → 同步模型参考目录」仍是全量同步，可能覆盖现有价格和配置。

## 外部账单连接器

平台管理员可在「成本账单」中管理外部账单源。TokenHub 支持阿里云 `QueryInstanceBill`、NewAPI 额度数据和 OneAPI 兼容日志源。连接器可以测试连接、立即同步、按分钟设置定时同步、停用并保留历史记录，也可以随后重新启用。连接器需配置对应的 TokenHub Provider ID；若账单只对应一个账号，还可配置 TokenHub 资源账号 ID。对账会使用这一持久化范围，避免其他 Provider 或账号的用量混入结果。

阿里云连接器需要账单 RPC Base URL、AccessKey ID、AccessKey Secret、源时区，可选填写 Product Code。TokenHub 使用 HMAC-SHA1 为每个 RPC 请求签名，并按账期逐月推进。NewAPI 连接器需要 Base URL、访问令牌、`New-Api-User` 用户 ID、币种，以及一个币种单位对应的 Quota 数量；TokenHub 会按照官方文档携带鉴权请求头调用 `GET /api/data/self`，并自动把同步范围切分为最长 30 天的窗口。OneAPI 兼容连接器需要 Base URL、API Token、日志路径、币种和 Quota 换算值。所有连接器都可以设置每秒请求上限；临时网络错误、`429` 和 `5xx` 会使用有上限的指数退避重试。

手动同步可以传入 RFC 3339 格式的 `from` 和 `to`。未指定时间范围时，从上一次成功同步的结束时间继续。每页保存一次上游 Cursor，因此失败重试会从断点继续当前区间，而不是重新开始。规范化账单以 `(connector_id, external_id)` 作为幂等键，并保留币种、源时区、税费、折扣、退款、账期和用量起止时间。最近同步会展示页数、请求尝试数、新增/更新记录数和经过清理的失败代码。

连接器凭证和原始账单快照都使用 `TOKENHUB_SECRET_KEY` 派生的 AES-GCM 密钥加密，不会由管理 API 返回，也不会写入审计 Payload。重启和多副本部署时必须保持该密钥稳定。相关端点包括 `GET/POST /api/admin/billing/connectors`、`PATCH /api/admin/billing/connectors/{id}`、`POST /api/admin/billing/connectors/{id}/test`、`POST /api/admin/billing/connectors/{id}/sync`、`GET /api/admin/billing/records` 和 `GET /api/admin/billing/sync-runs`。

## 成本对账

平台管理员可以在「成本账单 → 成本对账规则」中，将已同步的 Provider 账单与 TokenHub 用量进行比较。规则可选择一个账单连接器、明细/小时/天/月粒度、匹配维度、IANA 时区、一个 ISO 币种、金额与比例容差、明细时间窗口、账单延迟窗口和可选定时周期。币种始终是匹配维度，因此不同币种需要分别建立规则。TokenHub 用量成本以 USD 保存，每条规则记录固定的“1 USD = 目标币种”汇率；USD 规则的汇率必须为 `1`。可选的 Provider 侧映射可将外部 Provider、资源账号、模型和项目值规范化为 TokenHub 标识。明细规则必须包含 `request_id`；聚合规则可按 Provider、资源账号、模型、项目和币种分组。NewAPI 账单没有请求级标识，因此 NewAPI 连接器只支持小时、天和月粒度，不支持明细粒度。手工输入的账期时间会先按规则的 IANA 时区解释，再发送给 API。

选择账期执行规则后，结果会给出已匹配、仅 Provider 存在、仅 TokenHub 存在和金额不一致四类数量，以及两侧总额、差异、可能原因和可下钻的源记录 ID。金额先按亚微美元精度累加，只在保存或展示结果时舍入到最多六位小数。明细匹配会先在时间窗口内最大化一对一匹配数量，再最小化总时间距离；账期边界外的 TokenHub 记录若与账期内 Provider 账单匹配，也会纳入结果。Provider 记录按实际用量时间而非入库时间归属账期，因此迟到的账单仍会归入原始账期。定时任务会在配置的账单延迟后，对最近一个完整的小时、天或月执行对账。

每次结果都保存完整规则快照、规则版本与哈希、输入哈希、执行人、时间和审计事件。重新计算使用该次执行保存的规则快照；若重新计算失败，上一次成功结果及其明细仍会保留，失败尝试会写入审计。源记录不变时，输入哈希和分类金额可复现。成功结果可锁定，锁定后不能再重新计算。明细接口使用服务端 `limit`/`offset` 分页；CSV 默认按有界批次流式导出全部差异行和源记录引用，不做静默行数截断。其中不包含 Provider 凭证或原始快照，资源账号在管理 API 和 CSV 中都会脱敏，资源账号映射也不会写入审计快照。

相关端点包括 `GET/POST /api/admin/billing/reconciliation-rules`、`GET/PATCH /api/admin/billing/reconciliation-rules/{id}`、`POST /api/admin/billing/reconciliation-rules/{id}/run`、`GET /api/admin/billing/reconciliations`、`GET /api/admin/billing/reconciliations/{id}`，以及 `{id}/lock`、`{id}/recalculate` 和 `{id}/export` 操作。这些端点仅允许平台管理员访问。

`audit_retention` 网关设置仅接受 `1d` 至 `3650d` 的 `Nd` 格式。集群每个 UTC 小时分批删除超过保留期的请求和响应正文。请求日志元数据、用量分析数据、后台审计事件和告警事件不受该设置影响。

## 安全检查清单

| 控制项 | 要求 |
| --- | --- |
| API keys | 完整 Secret 只展示一次，之后只保存前缀和后缀 |
| OAuth redirect URI | 在身份源中登记本地和生产回调地址 |
| RBAC | 区分 user、team leader、administrator、finance、security 和 operator 范围 |
| Audit retention | 请求日志和后台事件保留时间要满足合规审查 |
| Cost controls | 尽可能将每个请求归因到 user、project、team 和 cost center |

## 中国企业身份源

在「身份源」中选择钉钉、飞书或企业微信模板。模板会自动填充公网端点和 Claim 映射；只有需要经过企业代理或对接兼容的私有化服务时，才需要在高级配置中覆盖端点。

新增身份源包含三个必填步骤：选择身份源、填写连接方式、配置登录入口与首次登录授权。连接方式步骤会展示所选身份源的官方配置文档，可据此创建应用并获取相应凭据。通用 OIDC/OAuth2 模板则会提示查阅实际身份平台的应用注册文档，并提供相应协议参考。在第三步，已预置完整端点的模板可选择「跳过并完成」；如果模板缺少必要端点，高级设置会变为必填。也可主动进入高级设置，覆盖端点、Scope 和 Claim 默认值。编辑已有身份源时仍会在同一页展示完整表单。

请使用 TokenHub 后端公开地址和回调路径 `/api/admin/auth/oauth/callback`。Callback URL 可留空，让系统按后端请求 Host 自动生成；如果显式填写，完整 URL 必须与身份平台中登记的回调地址完全一致。

管理员 OAuth 登录完成时，重定向 URL 不会携带管理员会话 Token。TokenHub 只向控制台返回短时、单次使用的 code；控制台完成一次交换后，仅在当前浏览器标签页保留得到的会话。刷新该标签页仍会保持登录；关闭标签页后需要重新登录。

OAuth 登录失败时，登录页会保留错误提示，可在同一标签页重新发起登录。已知错误码用于区分身份源授权（`provider_error`）、Token 交换（`token_exchange_failed`）、用户信息读取（`userinfo_failed`）或用户同步（`user_sync_failed`）阶段。对接 Keycloak 等 OIDC 身份源时，请检查登记的公网回调地址、客户端凭据，以及稳定用户标识和邮箱的 Claim 映射。邮箱明确标记为 `email_verified: false` 时会拒绝登录；部分已支持的企业身份源可在未提供邮箱时，根据稳定的用户 Subject 派生内部邮箱。请求支持时只分享错误码和脱敏配置，不要提供 Token、授权码或 Client Secret。

身份源 Client Secret 与通知渠道敏感字段（包括 Webhook URL、SMTP 密码、Bot Token、签名密钥和 Access Token）在管理 API 响应和 CSV 导出中始终以掩码展示，并在审计快照中脱敏。告警投递输出不会暴露包含凭据的完整 URL：URL 目标只保留 scheme 和 host，路径、query 以及错误文本中匹配到的凭据都会被掩码；该规则同样覆盖告警投递 CSV 导出和投递审计快照。

更新身份源或通知渠道时，空字符串、掩码 `********`、`••••••••` 或 `[redacted]` 都表示“保留已存储的 Secret”。只有发送 JSON `null` 才会显式清空 Secret。清空通知渠道 Secret 时，还会一并删除相关别名，例如 `url` / `webhook_url`、`smtp_password` / `password`，以及当前渠道对应的 Token 或 Secret 别名。只有平台管理员可以新增、修改或删除身份源；安全管理员只能读取已掩码的配置。

| 平台 | 应用侧必填配置 | TokenHub 处理方式 |
| --- | --- | --- |
| 钉钉 | 创建网页应用，开启用户授权，登记回调地址，复制 App Key 和 App Secret | 使用钉钉 v1.0 JSON Token API 和专用的用户 Token 请求头。如授权资料不包含邮箱，TokenHub 会基于 `unionId` 生成稳定的内部邮箱。 |
| 飞书 | 创建企业自建应用，开启网页授权，登记回调地址，复制 App ID 和 App Secret；在可用时授予用户资料和企业邮箱权限 | 使用飞书 OAuth v2 Token API，并解析用户信息响应的 `data` 层。如邮箱不可用，TokenHub 会基于 `union_id` 生成稳定的内部邮箱。 |
| 企业微信 | 创建自建应用并配置可信网页授权域，复制 Corp ID、应用 Secret 和 Agent ID，同时授予读取所需通讯录成员的权限 | 使用企微 CorpApp 登录，先获取应用 Token，再将回调 code 解析为 `UserId` 并读取成员资料。优先使用 `biz_mail`；缺失时基于 `userid` 生成稳定的内部邮箱。 |

内部邮箱以 `<provider>.tokenhub.local` 结尾，只用于账号标识，不是可投递邮箱。在新登录链路完整验证前，请保留一个可控的密码管理员账号。

## 测试通知渠道

在**健康与告警 → 通知渠道**中保存渠道后，点击该行的**发送测试通知**。TokenHub 使用已保存的目标与凭据，向 SMTP 收件人或配置的 Webhook／机器人发送一条明确标记的测试消息，不使用表单中尚未保存的修改。已禁用的渠道也可以测试，且不会被启用。

控制台显示投递成功或脱敏后的失败原因。即使 HTTP 状态为 200，钉钉、飞书和企业微信也必须明确返回值为零的成功码；业务错误、结果码缺失或无效、HTTP 响应不完整或读取失败均判定为失败。需要校验业务结果的机器人响应正文超过 4096 字节时会判定失败，普通 Webhook 响应正文不受此校验大小限制。成功仅表示 SMTP 服务器或目标 API 已接受请求；请到目标收件箱／渠道确认接收，邮件还应检查垃圾邮件过滤。每次投递尝试都会写入**告警投递**及审计日志，不会创建正式告警。仅平台管理员和安全管理员可以测试。

通知投递不跟随 HTTP 重定向，请直接配置最终目标 URL。SMTP 服务器在 DATA 结束后接受邮件即视为投递成功，之后 QUIT 失败或超时不会改变结果。这些接收判定规则同时适用于测试和正式通知。

API：`POST /api/admin/resources/notification-channels/{channel_id}/test`，使用管理员认证，无需请求体。返回 `AlertDelivery`，请检查 `status`（`success` 或 `failed`）和 `error`：即使目标拒绝投递，已完成的尝试仍返回 HTTP 200。SMTP 和 HTTP 投递均设有网络超时。响应、记录与审计中的已存储凭据以及 URL 路径／查询参数继续脱敏。密码重置邮件和用户导入中的 SMTP 错误也会先脱敏，再返回或写入审计记录。

## 邮件通知渠道

类型为 `email` 的通知渠道通过 SMTP 投递。默认情况下 TokenHub 使用明文连接，并按服务器通告的能力升级到 STARTTLS（通常为 587 端口）。如果邮件服务器只在隐式 TLS 端口（如 465）上提供 SMTP，请将渠道字段 `smtp_encryption` 设置为 `ssl`、`tls`、`smtps` 或 `implicit`，以便从第一个字节开始即以 TLS 建立连接。渠道的其他标准字段（`smtp_host`、`smtp_port`、`smtp_username`、`smtp_password`、`smtp_from`、`email_to`）保持不变。

在管理控制台的邮件渠道表单中，**SMTP 加密** 下拉框提供 `auto`（机会式 STARTTLS，legacy 默认）、`starttls`（强制 STARTTLS，服务器不支持时拒绝发送，端口 587）与 `ssl`（从第一个字节即隐式 TLS，端口 465）三个选项；新渠道默认 `starttls`。选择 `auto` 时该字段留空以保留 legacy 的机会式 STARTTLS；选择 `starttls` 或 `ssl` 时该值写入 `smtp_encryption` 字段。

## 截图

![Routing policies](../assets/screenshots/admin-management/routes.png)
