# 媒体协议运维与供应商兼容说明

语言：[English](../media-api-operations.md) | 简体中文 | [日本語](../ja/media-api-operations.md)

本文是[文本与多模态 API 指南](media-apis.md)的补充，说明供应商特定工作流、钩子、计量和校验。Chat/Responses 辅助工作流原样传递供应商 ID；兼容的 Images/Videos 提交则将返回任务 ID 绑定到提交密钥和原供应商账户，用于 `/v1/tasks/{task_id}` 查询。

TokenHub 通过兼容的媒体协议接入上游模型。调用前需配置上游供应商，并分别发布生成、上传、查询和下载模型。这里的支持指协议兼容；模型可用性和参数取值由上游决定，不内置供应商凭证或价格。

## 接口范围

| 接口 | 用途与示例 |
| --- | --- |
| `POST /v1/images/generations` | GPT Image、Seedream/即梦、Qwen Image；保留供应商参数、参考图、多张结果、URL 和 base64 |
| `POST /v1/images/edits` | JSON 或 multipart 图片编辑，保留蒙版和上传文件 |
| `POST /v1/images/variations` | 兼容供应商的图片变体 |
| `POST /v1/audio/speech` | 包括 MiniMax speech-2.6 的语音合成，返回上游音频字节 |
| `POST /v1/audio/transcriptions` | 包括 gpt-4o-transcribe 的 multipart 语音识别，支持 JSON、文本、SRT、VTT 结果 |
| `POST /v1/audio/translations` | 兼容供应商的音频翻译 |
| `POST /v1/responses` | Seedance、海螺、可灵、Vidu、PixVerse/拍我、万相、HappyHorse 视频；Seedream、万相、Qwen、Agnes、SciDraw 绘图；MiniMax 声音上传/克隆、高级语音、音乐/歌词以及 Mureka |
| `POST /v1/chat/completions` | MiMo 语音合成/音色设计/克隆、Qwen Omni 音频描述与多模态音频、Recraft 绘图 |
| `POST /v1beta/models/{model}:generateContent` 和 `:streamGenerateContent` | Gemini 原生绘图、图片编辑和多模态输出 |

以具体模型的上游文档为准。本页视频示例通过 `/v1/responses` 提交和查询；支持 `/v1/videos/generations` 的供应商使用独立的[视频任务流程](media-apis.md#提交与查询异步任务)。现有 Chat、Responses 和 Gemini 接口保留流式能力与供应商扩展字段。OpenAPI 契约包含 Chat 的 `input_audio` 内容，以及 Wan 消息、MiniMax 语音上传等供应商自定义 Responses 输入/输出对象；媒体字段由供应商按自身规则校验。

## 配置供应商和模型

1. 添加 **OpenAI-compatible** 供应商，填入供应商凭证，将示例基础地址 `https://provider.example/v1` 替换为实际供应商地址。原生 Gemini 示例使用 **Gemini** 类型，将 `https://provider.example/v1beta` 替换为该账户支持的原生协议地址。
2. 发布公开模型，将路由映射到准确的上游模型 ID。模态选择 `image`、`video` 或 `audio`（音乐使用 `audio`），多模态对话模型也可配置这些输出模态。这些 Chat/Responses 请求跳过响应缓存，避免复用生成结果或读到过期任务状态。
3. 同时发布辅助模型，例如 `seedance-2-0-get`、`MiniMax-Hailuo-query`、`MiniMax-Hailuo-get` 和声音/素材上传模型。项目密钥必须获准访问整个流程所需的模型。
4. Chat/Responses 辅助工作流应将生成和辅助模型路由固定到同一个供应商账户/资源。该工作流的任务 ID、文件 ID 和大整数原样传递，不自动绑定供应商任务归属；需要隔离任务命名空间的租户应使用独立上游账户。Images/Videos 任务回执使用独立的[任务绑定流程](media-apis.md#提交与查询异步任务)。

调用 Gemini 原生媒体接口时，为公开模型配置媒体模态或输出模态，然后调用 `/v1beta/models/{model}:generateContent` 或 `:streamGenerateContent?alt=sse`。这些请求跳过缓存，保留原生 `generationConfig`（包括 `responseModalities` 和 `imageConfig`）、内嵌媒体及思考签名；上游模型由路由选择。原生 JSON/SSE 响应保留生成的媒体，并按 `usageMetadata` 统计 Token。两种响应均在 128 MiB 媒体上限内缓冲交付，执行鉴权、文本策略、作用域钩子和受保护的出站传输。

Gemini 原生媒体流会拒绝终止错误事件名、`type:"error"` 或 `*.failed` 数据，以及非 null 的嵌套 `response.error`，供应商钩子输出同样适用。即使候选结果已报告结束原因，这些错误仍会记为失败；保留已知 Token 用量和插件显式用量覆盖，且不返回错误中的供应商凭证。嵌套 `response.error:null` 仍允许作为成功事件返回。

托管的 `gpt-image-2`、Codex 订阅及插件图片配置继续使用原有校验、单图任务、素材存储和 `Prefer: respond-async`。如果上游模型与托管公开模型同名，又需要完整供应商 Images 参数，请发布另一个公开别名（如 `vendor-gpt-image`），映射到该上游 ID。普通图片路由保留供应商结果，但识别到的任务 ID 会被替换为已绑定的 TokenHub ID，用于 `/v1/tasks` 查询。本地图片任务执行与 TokenHub 签名图片链接仅适用于托管任务。直通图片请求接受供应商自定义的 `response_format` 字符串，例如 Qwen Image 的 `base64`；内置托管图片仍仅接受 `url` 或 `b64_json`，托管插件模型按其配置校验格式。

对 `/v1/responses` 设置 `background:true` 时，响应正文的 `id` 标识 TokenHub 本地请求任务。媒体任务完成后的查询响应通过 `x-tokenhub-upstream-response-id` 返回供应商原始根 ID，可将其用于供应商的辅助查询模型。本地任务完成表示上游 API 调用结束，供应商的生成任务可能仍需继续轮询。字符串和数字 ID 保持精确；非标量 ID、含控制字符或首尾空白、超过 2048 字节的值不会写入该响应头。

## 调用示例

在环境变量 `TOKENHUB_API_KEY` 中设置项目密钥。以下模型名称需要已发布且获准访问。

```bash
curl https://tokenhub.example/v1/audio/speech \
  -H "Authorization: Bearer $TOKENHUB_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"speech-2.6-hd","input":"Hello from TokenHub","voice":"male-qn-qingse","response_format":"mp3"}' \
  --output speech.mp3

curl https://tokenhub.example/v1/audio/transcriptions \
  -H "Authorization: Bearer $TOKENHUB_API_KEY" \
  -F model=gpt-4o-transcribe -F file=@sample.wav

curl https://tokenhub.example/v1/responses \
  -H "Authorization: Bearer $TOKENHUB_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"doubao-seedance-2-0-260128","input":[{"type":"text","text":"A calm ocean at sunrise"}],"duration":4,"resolution":"720p","generate_audio":true}'

# 保存返回的 id，持续查询直到上游任务完成。
curl https://tokenhub.example/v1/responses \
  -H "Authorization: Bearer $TOKENHUB_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"seedance-2-0-get","input":"TASK_ID_FROM_SUBMISSION"}'
```

## 限制、计量和验证

新增直通媒体接口使用 `TOKENHUB_MAX_MULTIMODAL_REQUEST_BYTES`（默认 32 MiB）。multipart 最多 128 个部分，每个文本字段最多 1 MiB。响应最多缓存 128 MiB 后交付，保留供应商内容类型；这条路径不提供低延迟逐块交付。托管图片原有限制保持不变，TokenHub 不主动下载响应中的 URL。

multipart 的 `model` 和 `stream` 必须是单个文本字段。`/v1/audio/speech` 的 `stream_format:"sse"` 同样会选择流式准入和供应商钩子；`stream_format` 必须是单个非空文本值，请求钩子不能改变实际流式模式。JSON 的 `stream` 必须是布尔值，multipart 的 `stream` 必须是布尔值文本。有歧义的控制字段会在路由前被拒绝，请求钩子的修改也接受同样的校验。文本策略检查 `input`、`instructions`、`prompt`、`negative_prompt` 和 `text` 的每个值，包括重复的 multipart 字段，同时保留 `timestamp_granularities[]` 等重复选项。

接口执行鉴权、模型白名单、配额、作用域路由、供应商资源容量限制、文本前置策略、响应钩子和用量归属。请求钩子接收 JSON/文本字段，multipart 文件字节保持不透明。请求头钩子数据会脱敏客户端鉴权值，包括 Gemini 的 `X-Goog-Api-Key`；上游调用使用配置的供应商凭证。媒体 Responses 的文本策略也检查供应商提示词、Kling `multi_prompt[].prompt` 分镜描述、歌词和 Wan 嵌套消息或 `input.input.prompt` 封装及 `parameters.negative_prompt`，同时保留不透明的素材/任务 ID。直通媒体审计记录模型、脱敏后的策略决定、内容类型和字节数，不保存上传或生成的媒体。客户端 Cookie 和鉴权头不转发，使用已配置供应商凭证及受保护的出站传输。结果不确定的媒体提交失败不会自动换路由再次生成，包括通过 Chat/Responses 调用的媒体模型；明确的鉴权或限流拒绝仍可触发故障切换。

匹配的 `provider_call` 钩子会在直通媒体适配器之前执行，可以拒绝、跳过或接管路由。直通图片钩子按实际接口协议（`images/generations`、`images/edits` 或 `images/variations`）匹配作用域；托管图片任务仍使用 `images/generations`。非流式钩子返回供应商 JSON 响应，或包含字符串 `data_base64` 和 `content_type` 的二进制封装。流式钩子返回 `stream_events`，交付仍采用缓冲方式。处理二进制或文本响应的响应/护栏钩子必须保留有效的 `data_base64`；格式错误的修改会报错，不会返回空的成功响应。供应商钩子和响应钩子均允许 Base64 中的 CR/LF 换行，但填充符之后不能追加编码数据。128 MiB 响应上限适用于两类钩子的输出，按序列化 JSON 或解码后的二进制字节计算，不计入 Base64 换行；超限的替换结果会报错，但保留已报告的用量。

非流式供应商钩子的 JSON 超过响应大小上限时，请求和路由尝试记录仍会保留已报告的 Token 用量，包括 Gemini 原生 `usageMetadata`。插件显式用量（包括零）优先。响应仍记为失败，不重试，也不扣减供应商健康状态。

Responses 的 OpenAPI 定义要求提供 `model`；`input` 是否必填取决于所选供应商模型。例如部分上游的歌词/音乐生成可以省略 `input`，在没有用户提示词的情况下生成。省略的输入会原样转发，不自动补空值。`input` 数组还接受图片 URL 或 data URI 字符串，用于 Vidu Q3 首尾帧视频生成等场景。Responses 的 `output` 支持标准条目数组或供应商自定义对象，例如 Qwen Image 3.0 的图片结果位于 `output.choices[].message.content[].image`；已完成的后台任务响应也支持这些结构。输出数组还接受 Seedream 的 `{"type":"image_url","image_url":{"url":"..."}}` 图片结果条目。

JSON 响应处理识别 `application/json` 和带 `+json` 后缀的 MIME 类型，并支持参数及大小写差异。这些响应使用相同的校验、Token 用量提取和 JSON 钩子数据格式，同时保留原始内容类型。已识别的 JSON 基础类型即使参数格式错误或重复，也仍会接受校验。参数中出现 `application/json` 字样不会把文本或二进制响应误判为 JSON。

直通媒体 JSON 的顶层 `error` 非 null 时，即使上游返回 HTTP 200，也会记为失败。供应商钩子输出和响应/护栏钩子修改后的最终结果同样适用。失败返回不含上游凭证的通用消息，保留已报告的 Token 用量，且不重新提交生成；`error:null` 仍允许作为成功响应返回。

SSE 响应按 `text/event-stream` MIME 基础类型识别，即使参数格式错误或重复也会执行事件校验、Token 计量和事件钩子，避免这些处理被绕过。参数中出现 `text/event-stream` 字样不会把文本或二进制响应误判为 SSE。

直通媒体 SSE 中，除 `[DONE]` 外的非空事件数据必须是一个完整 JSON 对象。上游或供应商钩子产生的畸形事件会在缓冲交付前报错，并保留已知用量，包括尾随无效数据之前完整对象中的用量。响应和流式钩子不能把合法事件改成畸形数据或被记为成功的错误流；最终校验保留原始上游用量。

SSE 响应在缓冲交付前逐事件执行 `stream_transform`、`response_post` 和 `guardrail_post`。即使后续流式错误或策略阻止结果交付，上游已报告的 Token 用量仍被保留。终止流的错误会记为失败且不会触发再次生成，错误消息中的供应商凭证会被脱敏。客户端取消请求和已识别的出站代理故障不会计入供应商健康故障；代理故障也不会触发故障切换。供应商钩子流超出响应缓冲上限时，仍保留此前完整事件报告的用量，除非插件显式提供了覆盖用量；超限仍记为失败且不重试。插件生成的 SSE 同样接受错误和用量检查；插件显式提供的用量（包括零值）优先于事件用量。插件生成的 JSON 未显式提供用量时，同样使用响应体中的 Token 用量；显式零值仍优先。JSON 响应必须包含一个完整对象，不能尾随其他值或垃圾数据。响应/护栏钩子处理后的最终 JSON 也必须保持对象结构，拒绝 null、数组或标量替换。无效响应会报错且不重新提交，并保留首个完整对象报告的用量，即使随后读取响应失败或超出大小限制。不完整的 JSON 对象不会被虚构用量。用量归因钩子失败时保留原始上游用量。归因成功后若最终响应校验失败，请求和路由尝试仍保留一致的归因用量。直通媒体接口收到 HTTP 408 时不会自动再次提交。审计记录保留脱敏后的策略决定，不保存替换文本或媒体内容。

媒体模型的流式 Responses API 识别标准 Responses 完成事件、Wan 的 `[DONE]` 标记和 MiniMax 的 `data.status=2` 完成帧。顶层和嵌套的 Token 用量均被保留；未收到完成标记就结束的流记为失败。MiniMax 音乐事件的顶层 `status:"failed"` 表示供应商终止失败：错误消息在交付前脱敏，已知用量继续保留，后续完成标记不能将失败改为成功。除 `[DONE]` 外，非空事件数据必须是一个完整 JSON 对象。格式损坏的事件在转发前被拒绝，已知用量仍会保留，且不会被误判为成功完成；心跳和合法供应商事件保持原样。单个媒体事件上限为 128 MiB。文本模型 Responses 保留原有完成判定规则。

配置了媒体输出的模型通过 OpenAI 兼容 Chat 接口返回流时，单事件同样支持最多 128 MiB，可接收供应商一次性返回的完整生成音频。文本模型的 Chat 流仍限制单事件 8 MiB，客户端仅添加音频字段不会提高上限。

Token 计费使用上游返回的用量。直通 Images/Audio 和流式媒体 Responses 的计量会保留非零 `output_tokens`，即使 `completion_tokens` 为零占位值，例如 Seedream 的响应。这两个别名不会相加；插件显式用量（包括零）仍优先。语音转录的 JSON 和 SSE 用量保留 `input_token_details.audio_tokens` 中报告的音频 Token 明细。SSE 即使只报告明细而没有主 Token 总量，也会保留明细用于配额计量；后续事件只更新实际报告的明细，包括显式零值，不会清除独立计数。不会据此虚构 Token 总量，显式报告的原生时长仍按秒计费。转录和翻译接口的 API Key 日/月 Token 配额与 TPM 使用相同的取值顺序：上游总量、输入与输出之和、最后才是明细回退；不会改写上游报告的总量，也不会重复累计明细。流式输入和输出计数也独立更新：省略或 null 字段保留先前值，显式正总量优先于主计数之和。即使没有时长或费用，仅报告的非零音频、推理和预测 Token 明细也会保存到用量记录，并显示在请求日志中。二进制音频、字幕文本或未返回 Token 的供应商不会被虚构 Token 成本；请求数/并发限制和请求日志仍生效。按秒、按图、按字符的费用不转换成 Token 单价。为返回 Token 的模型配置 Token 单价，为按时长计量的转录配置下文的音频秒单价；尚未支持的按图/按字符费用与供应商账单核对。

回归测试使用本地 HTTP 模拟供应商及合成请求，覆盖文件上传、二进制/文本响应、绘图扩展参数、视频异步请求结构、声音素材、大整数、权限拒绝、钩子和缓存跳过。测试不消耗付费生成额度；具体供应商和模型的可用性需使用实际账户验证。

## 转录上传与计量契约

发布时检查公共模型、已导入上游模型与适配器端点的交集。每次音频请求也会依据最新上游库存检查所请求的端点，避免库存更新后继续选择不兼容路由。没有库存或端点元数据的手动配置路由保持兼容，也保留从旧模型分类回填库存的兼容性。

音频模型发布和供应商库存可调用状态依据适配器实际的媒体/转录能力及模型声明的端点判断。可以在创建转录模型时附带路由，也可以之后单独添加；只有通用媒体能力的适配器不能发布仅声明转录端点的模型。

`/v1/audio/transcriptions` 和 `/v1/audio/translations` 要求适配器显式声明 `transcription` 能力，匹配的 provider-call 钩子处理 JSON 转录扩展时除外。multipart 音频文件对钩子保持不透明，必须使用原生适配器。策略钩子仍可观察文本字段或拒绝 multipart 请求，但返回 multipart 转录响应的钩子会收到 `501 multipart_transcription_hook_unsupported`；独立报告的用量仍会保留用于失败请求计量。OpenAI 及配置的 OpenAI 兼容/本地适配器声明此能力；仅有通用 `media` 能力不够。既有 JSON 厂商扩展保持支持。multipart 必须包含且仅包含一个非空 `file`，最多 25 MiB，扩展名、媒体类型和容器签名须匹配受支持的 FLAC、MP3、MP4、MPEG、MPGA、M4A、OGG、WAV 或 WebM。容器检查不解码音频，能否正常解码由上游验证。MP4/M4A 检查允许 `ftyp` 前存在合法的 `free` 和 `skip` 块，并限制块头遍历量。总请求大小（默认 32 MiB）、128 个 part 和每个文本字段 1 MiB 的限制同时生效。总大小覆盖完整 HTTP 正文，包括最后一个 multipart 边界之后的所有字节，已知长度和分块上传都遵守该限制。上传只在受限内存中处理，网关不创建临时文件。请求钩子的修改也必须保持文件、单字段长度、part 数量和配置的总大小限制；文件字段冲突或修改后超限会在调用上游前返回 `502 gateway_hook_patch_invalid`。原生内容安全脱敏后也会重新检查相同的 multipart 限制；超限请求在调用供应商或供应商钩子前返回 `413 request_too_large`。调用前的大小校验失败不触发故障切换，也不计入供应商资源健康故障。

缺失或空文件返回 `400 missing_audio_file`；重复或非法 file 字段返回 `400 invalid_audio_file`；不支持或签名不匹配返回 `415 unsupported_audio_format`；文件超过 25 MiB 返回 `413 audio_file_too_large`；总请求超限返回 `413 request_too_large`。内容安全拒绝保留 `guardrail_blocked`，策略加载或执行失败也保留各自的错误代码。供应商鉴权、限流、模型错误保留分类但使用通用消息，防止上游回显音频或私有 URL 进入错误正文和尝试日志。整体截止时间和空闲超时仍可区分；取消和断流终止上游工作，不重复提交结果未知的转录。

供应商报告的音频秒数保存到持久化计量证据中，不依赖载荷保留开关。原生 `usage:{"type":"duration","seconds":30.5}` 使用公共模型与渠道模型库存上各自的 `metadata.audio_price_usd_per_second` 计价。值为非负十进制字符串，明确免费使用 `"0"`。缺失单价保持待定/未知证据，不回退到 Token 单价。插件声明 `audio_duration_unit:"audio_second"` 但未报告秒数时，同样保留未报告状态，不使用辅助 Token 数量计费。保留小数秒，租户收费与上游成本独立，已计费费用更新正常预算计数器。账单按秒展示原生音频用量和每秒单价，保留小数秒。调用前检查预算，实际时长仅在响应后可知。详细转录顶层 `duration` 也会记录，报告 Token 的响应仍按 Token 计费。仅有 null Token 字段不会把时长计费切换为 Token 计费；显式数值零或 `usage.type:tokens` 仍选择 Token 计费。SSE 的 Token 计数与时长跨事件独立保留，同一事件外层和嵌套 `response` 中的证据也会合并；仅含时长的事件不会清除已报告的 Token，显式声明按时长计量的用量仍按秒计费。供应商钩子的响应超过交付大小限制时，仍保留已知时长证据。非法或负时长返回 `502 invalid_provider_usage`。插件提供的非法时长来源或单位会被拒绝，计量证据只保存固定的非法标记，不保存其中的任意文本。完成追踪和 trace-export 钩子也只接收脱敏后的时长字段；非数值的原始时长文本会被省略，关闭载荷捕获时同样如此。直通媒体审计不保存上传音频、转录文本或任意上游元数据。

使用有权限的项目密钥和已发布模型，在 `sdk/` 运行 `TOKENHUB_TRANSCRIPTION_MODEL=gpt-4o-transcribe npm run test:transcriptions`。Node 客户端上传合成静音 WAV 并检查 JSON 交付、鉴权和文件校验；后端假 HTTP 测试通过 OpenAI、兼容与本地渠道运行同一客户端，无需真实凭证或付费推理。

语音合成也可以按输入文本计费：MiniMax 等供应商按每 1 万字符计价，且不会返回 Token 数或时长。在公共模型和渠道库存模型上分别设置 `metadata.text_price_unit: "character"` 与 `metadata.text_price_usd`，再用 `metadata.text_price_metric` 选择计数规则：`codepoint`（默认）按 Unicode 码点计数，`cjk_double` 把 1 个中日韩字符记为 2 个以匹配 MiniMax 规则，`utf8_bytes` 按 UTF-8 字节计数。`metadata.text_price_quantum` 是供应商的计价单位，默认 `1`；例如 `text_price_usd: "3.5"` 配 `text_price_quantum: "10000"` 表示每 1 万计费字符 3.50。网关在调用上游前测量 `/v1/audio/speech` 的 `input` 字段，计量证据只保存字符数、计数规则和单位，不保存文本本身。无法测量 `input` 的请求保留 `usage_presence_unknown` 待定状态，不会按零计费；未设置 `text_price_unit` 的模型仍走原有 Token 或时长路径，租户收费与上游成本保持独立。
