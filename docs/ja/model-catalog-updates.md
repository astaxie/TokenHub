# モデルカタログの更新

Language: [English](../model-catalog-updates.md) | [简体中文](../zh-CN/model-catalog-updates.md) | 日本語

カタログ確認では、上流モデルと、アクセス条件、提供終了、呼び出し互換性、料金の適用範囲を記録しました。カタログへの掲載は候補の発見を支援するものであり、呼び出し対応、アカウント権限、稼働状況、本番デプロイを保証しません。

## 2026 年 12 月 25 日 · Claude 5.6 と年末の移行

**既存ルートの確認。** OpenRouter の `google/gemini-2.5-pro-preview`、`google/gemini-3-pro-image-preview`、`google/gemini-3.1-flash-image-preview`、`google/gemini-3.1-flash-lite-preview`は 12 月 28 日までに移行してください。Tencent Hy 個人プランの `hy3`、`hy3-preview`、`hy3-202608` は 12 月 30 日に終了します。12 月 31 日までに OpenRouter の `mistralai/codestral-2508` と `microsoft/phi-4` を確認してください。2027 年 1 月 4 日までに Together Serverless の `Qwen/Qwen3.7-Max` と `Qwen/Qwen3.6-Plus`、1 月 8 日までに SiliconFlow 中国の DeepSeek R1、V3、V3.1 Terminus の通常版と Pro 版を移行してください。StepFun 中国の従量課金の旧音声モデル 2 件は 12 月 24 日が終了予定日です。提供状況を確認してください。

**Claude の直接接続。** `claude-opus-5-6`、`claude-sonnet-5-6`、`claude-fable-5-2` はコンテキスト 1M、出力上限 128K です。思考は常に有効で、`reasoning_effort` で調整します。ツール選択は `auto` または `none` とし、サンプリングパラメーターは省略してください。履歴、システムプロンプト、ツール定義を変更しないでください。Opus 5.6 と Fable 5.2 では、30 日間のデータ保持要件とゼロ保持の適用条件を確認してください。スキーマ検証に失敗した場合は部分出力を破棄してください。

ネイティブの Claude ルートはプロバイダーの枠を確保する前に確認します。プラグインがリクエストを変換または処理できる場合は確認を後に行います。ツールを強制するには空でないツールリストが必要です。事前確認で除外されたルートは共有リソースの毎分リクエスト枠を消費しません。

Claude アダプターが出力上限、思考設定、ツール選択をモデルに適合しないとローカルで判定した場合、ゲートウェイは別の対応ルートを試行できます。この拒否はプロバイダーの失敗回数に含まれません。

**公開前の確認。** Kimi Code の `k3.2-flash`、Ark プランの `kimi-k3.2-flash`、OpenRouter の `moonshotai/kimi-k3.2-flash` は別の項目です。公式の従量課金 API の権限は別途確認してください。新しい制限付きモデル、ホスト型モデル、メディアモデルはエンドポイントと課金条件の検証が必要です。2027 年 1 月 12 日から、Gemini 4 の対象キャッシュ書き込みは各サービスの入力料金の 1.25 倍、読み取りは 0.05 倍です。今回は条件のみを記録します。更新後は取り込み済みの機能、原価と既存ルートを確認してください。設定済み料金は変更されません。 [Claude](https://platform.claude.com/docs/en/release-notes/overview) · [Gemini](https://aistudio.google.com/docs/caching#gemini-4-caching-pricing-changes) · [Tencent](https://cloud.tencent.com/document/product/1823/130060) · [Together](https://docs.together.ai/docs/deprecations) · [SiliconFlow](https://docs.siliconflow.cn/docs/release-notes/overview) · [OpenRouter](https://openrouter.ai/api/v1/models)

## 2026 年 12 月 20 日 · DeepSeek 公式 API

V4.1 Flash 1214 には `deepseek-flash` を使用してください。公式 API は引き続き `deepseek-v4-flash` と `deepseek-v4-flash-vision-exp` を受け付け、現在の Flash 料金を適用します。7 月 24 日に提供を終了した `deepseek-chat` と `deepseek-reasoner` は公式カタログで新規ルートを公開できません。`deepseek` タイプで `https://api.deepseek.com` に直接接続する場合は、カタログ ID を省略しても同じ制限が適用されます。既存のルートは手動で移行してください。Chat の `reasoning_effort` は前者が `none`、後者が `high` です。独立したホストにはそれぞれの規則が適用されます。リソースプールが提供終了済みの公式 API にフォールバックする場合は、ルートを独立したホストのリソースに固定してください。

カタログ更新後に既存の登録内容を確認してください。再取り込みで設定済みの原価が上書きされる場合があるので、料金を事前に記録し、取り込み後に再確認してください。Jev は JSON 出力とツールの自動選択に対応します。Chat は `response_format` を使い、`top_logprobs`（0–20）を指定するときは `logprobs: true` が必要です。特定の関数を強制する場合は思考を無効にします。Responses は `text.format` を使い、`top_logprobs` を単独で指定できます。

Chat と Responses で `tool_choice` を `required` に設定し、`deepseek_web_search` または `deepseek_read_url` を宣言すると、Jev は DeepSeek を候補から除外します。[ウェブツール API](https://api-docs.deepseek.com/guides/web_tools/) がこの指定を `auto` として扱うためです。

Jev で DeepSeek に直接接続する場合、Chat では `max_tokens` を使用します。`max_completion_tokens` は使えません。Responses では `max_output_tokens` を使用します。上流は会話を保存しないため、ルートに紐付いた `previous_response_id` を送ると転送前に HTTP 409 が返ります。この ID を省き、`input` に全履歴を含めて再送してください。

Flash の `top_p` は思考時の下限が 0.95、非思考時は 1.0 固定です。Pro の思考時はツール有効時に 0.95、無効時に 1.0 となります。Pro の非思考時は指定値を使い、既定値は 1.0 です。 [DeepSeek](https://api-docs.deepseek.com/quick_start/pricing/) · [Chat](https://api-docs.deepseek.com/api/create-chat-completion/) · [Responses](https://api-docs.deepseek.com/api/create-response/) · [Changelog](https://api-docs.deepseek.com/updates/)

## 2026 年 12 月 19 日 · Gemini Helium と音声モデルの移行

Google 直接接続のチャットアダプターは `gemini-helium` でテキストとインライン画像に対応しました。`reasoning_effort` は `minimal`、`low`、`medium`、`high`（既定）、`xhigh` から選択できます。入力、推論、出力で 1,048,576 トークンを共有し、1 回の推論と出力は合計 65,536 トークンまでです。より長い生成にはネイティブ API の継続処理が必要です。Vertex には企業認証と地域の制限があります。Google API の新規プロジェクトでは Argon の代わりに Carbon を使用してください。[Google の発表](https://aistudio.google.com/docs/changelog#12-18-2026) · [Vertex の条件](https://docs.cloud.google.com/gemini/platform/models/gemini/helium)

中国国内の Step Plan は北京時間 12 月 22 日 12:00 に `step-router-v1` を終了しました。利用権限とアダプターに応じて `step-5` または `step-3.7-flash` に移行してください。中国国内の Step Plan の `step-5-preview` は 12 月 18 日に終了しました。従量課金 API の提供期間は別に管理されます。StepAudio 3 の Chat、Realtime、Gen、Music は北京時間 12 月 31 日までにモデル ID から `-preview` を外してください。Music は `model_id`、他の 3 件は `model` を変更します。Google は Gemini 2.5 のプレビュー版 TTS 2 件の終了日を 2027 年 1 月 30 日に更新しました。[Step Plan](https://platform.stepfun.com/docs/zh/announcements/step-router-v1-retirement) · [Step 5 プレビュー](https://platform.stepfun.com/docs/zh/announcements/step-5-preview-retirement) · [StepAudio](https://platform.stepfun.ai/docs/en/announcements/stepaudio-3-release) · [Google の終了日](https://aistudio.google.com/docs/deprecations)

DeepSeek の直接接続では `deepseek-flash` が V4.1 Flash 1214 を使用します。Tencent 個人プランの直接提供エイリアスは資料によってバージョン表記が異なります。バージョン指定が必要な場合は 1214 の専用 ID を確認してください。Kimi Code は `k3` と `k3-256k` から `k3.1-pro` への移行を推奨しています。終了日は未確定です。TokenHub の `k3.1-pro`、`k3.1-pro-highspeed` と Step Plan の新しい `step-5` はカタログ掲載のみです。アダプターの検証が完了するまで、新規ルートを公開できません。上流での移行前にプランのコンテキスト上限を確認してください。掲載のみのメディア、判定、ホスト型モデルは公開前に呼び出しと課金単位を確認してください。[DeepSeek](https://api-docs.deepseek.com/quick_start/pricing/) · [Kimi Code](https://www.kimi.com/code/docs/en/kimi-code/models.html)

## 2026 年 12 月 12 日 · GPT-6.3 Astra

OpenAI API のカタログに `gpt-6.3-astra` を追加しました。コンテキストは 1,050,000 トークン、入力は最大 922,000、出力は最大 128,000 です。標準料金の参考値は 100 万トークンあたり、入力／キャッシュヒット／出力の順に、入力 272,000 トークンまでは 8／0.40／40 米ドルです。超過時はリクエスト全体に 16／0.80／60 米ドルが適用されます。実際の精算には設定済みの料金を使用します。Responses は音声入力と `video_read` に対応します。持続推論のベータ版では `clock` と 24 時間の期限を指定し、推論強度を省略します。この API キー用カタログ項目のルート公開には別途検証が必要です。[モデルカード](https://developers.openai.com/api/docs/models/gpt-6.3-astra) · [持続推論の仕様](https://developers.openai.com/api/docs/guides/persistent-reasoning)

Codex の接続済みアカウントでモデル一覧を更新すると、利用可能なモデルを確認できます。TokenHub が使用する Codex クライアントのバージョンは 0.177.3 です。バージョン変更後の初回は一覧全体を取得し、以降は新しい ETag を再利用します。コンテキストと推論レベルはアカウントの応答に従います。自動テストでは利用可能な GPT-5.6 Luna を優先し、利用できない場合はアカウントの一覧で対応する推論レベルを持つ最初のモデルを選びます。手動で指定したモデルはそのまま検証します。アカウントテストでは、テスト機能と選択した全アカウントに共通する固定の推論レベルを選べます。共通のレベルがない場合は、アカウントを 1 つに絞るか別のモデルを選択してください。ChatGPT の直接接続では引き続きアカウント API から一覧を取得します。[Codex リリースと同梱カタログ](https://github.com/openai/codex/releases/tag/rust-v0.177.3)

## 2026-12-07 の更新

Gemini Developer API では、Gemini 2.5 Pro と Flash の ID がそれぞれ Gemini 3.8 Flash と Gemini 3.5 Flash-Lite に転送されます。Argon は 12 月 15 日に Carbon へ転送される予定です。Developer API の転送先の料金が適用され、Vertex のデプロイには Vertex の終了日が適用されます。新規ルートは置き換え先の ID で公開してください。移行前に既存ルート、リクエストパラメーター、設定済みのコストをご確認ください。 [Google](https://aistudio.google.com/docs/changelog#12-01-2026) · [Vertex](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/model-versions)

Tencent Hy4 Preview と DeepSeek 直接提供モデルの移行条件、Claude Sonnet 4.5 の終了、および Alibaba Token Plan の地域別エイリアスを記録しました。管理画面には、提供元が公表した転送日時と適用条件が表示されます。 Gemini Live、MiniMax M4、GLM-5.4、Qwen4 35B A3B、Step 5、Amazon Ergo をカタログ候補に追加しました。有効なルートとして公開する前に、各エンドポイントとアカウントの条件を確認してください。サブスクリプションのクレジットと地域の通貨建て料金は各提供条件に紐づきます。

## 2026-11-19 の更新

Gemini 4 Carbon、Hydrogen、Neon、GPT-6.2 Astra と Sol、Qwen4-Max、および判定、文字起こし、画像、動画の項目を追加しました。地域ごとのアクセス条件、サブスクリプションの Credits、参考料金は各 Provider の項目でご確認ください。`call_support=unsupported` のモデルはカタログで確認でき、有効なルートとしては公開できません。

Gemini の直接接続では、チャットにテキストとインライン画像を使用できます。Carbon と Argon の 1 リクエストあたりの出力上限は非ストリーミングで 32,768 トークン、ストリーミングで 65,536 トークンです。Hydrogen と Neon はどちらのモードでも 65,536 トークンまでで、思考レベル `xhigh` をサポートします。4 モデルとも入力と出力で 1,048,576 トークンのウィンドウを共有します。より長い出力には上流 API の継続処理が必要です。[Gemini の長文出力](https://aistudio.google.com/docs/long-decode)

Gemini で複数ターンのチャットを行う場合、次のリクエストにアシスタントのメッセージと `reasoning_signature` をそのまま含めてください。ストリーミングでは、署名の差分を受け取ってからメッセージ全体を送信してください。[Google の思考署名](https://aistudio.google.com/docs/thought-signatures?generate-content=true)

## Magpie のサブスクリプション・アカウントプリセット（2026-10-24）

Provider カタログは 172 エントリーになりました。[固定版 Magpie のプリセット一覧](https://github.com/yetone/magpie/blob/d7ad3f2a3eea4fadc6f7131bf8b0957024892ba1/internal/provider/presets.go) から 12 個の API キープリセットを追加しました。Qianfan 個人・企業 Token Plan、Huawei Cloud MaaS Token Plan、Volcengine Coding・Agent Plan、Qwen AI Token Plan、Kimi Code Global、Tencent 企業 Token Plan Global、ClinePass、Ollama Cloud アカウントモデル、Command Code API、Nous Portal API です。既存の StepFun Global Step Plan と他の地域プランは維持します。

キーを追加する前に正しいプランと地域を選択してください。Qwen AI と Alibaba Cloud Bailian はホストとキーが異なります。Qianfan、Huawei、Tencent、Volcengine のバージョン付きパスは `/v1` を追加せずに保持します。テキスト要求は OpenAI-compatible アダプターを使用し、画像・動画・埋め込み操作の対応を意味しません。Command Code Go アカウントは Provider API プリセットではなく、サブスクリプションアダプターを使用します。

プランの初期候補は固定ソースのモデル ID であり、アカウント権限、コンテキスト制限、価格の証明ではありません。Kimi Global、Ollama Cloud、Command Code API、Nous API の候補一覧は空から始め、アカウントのモデル検出を使用します。独立した Ollama Cloud エントリーは既存のローカルモデル参考一覧を流用しません。新規候補には価格や未確認の制限を記入せず、公開前に現在のコストを設定します。公開カタログの更新でも、これらのプラン URL とアカウント検出専用エントリーは保持されます。

固定ソースは `tools/magpie-provider-presets.mjs` で管理し、`node tools/sync-magpie-provider-presets.mjs`、`node tools/generate-builtin-provider-plugins.mjs` の順に実行します。ソースコミットと MIT 帰属表示を添付しています。組み込み OAuth・サブスクリプションアダプターは TokenHub が直接実行します。Node の要件は[デプロイ](deployment.md)を参照してください。

## 2026-10-16 の更新

ライフサイクルと条件付き料金の根拠、地域別・プラン別モデルを追加し、`gemini-4-argon` の基本的な Gemini ネイティブ契約を拡張します。中国国内の Kimi/GLM、Alibaba と Tencent のサブスクリプションカタログ、Voyage のテキスト埋め込み、専用操作の候補が対象です。今回の発見が新規リリースとは限らず、資料の更新日とモデルの公開日は区別します。

- **ライフサイクルの日付**：MiniMax M2.5/M2.7 の従量 API は 2026 年 10 月 19 日に新規ユーザーへの提供を停止し、11 月 18 日に提供を終了します。同じ旧 ID のサブスクリプションは、10 月 19 日から `MiniMax-M3.1-Flash-Preview` にリダイレクトされ、引き続き受け付けられます。Perplexity Agent の終了は、告知で指定された Agent サービスだけに適用します。新しい GPT-4 スナップショットの告知も、正確な OpenAI 公式サービスだけが対象で、第三者のデプロイや似た名前の全エイリアスを終了扱いにしません。[MiniMax 告知](https://platform.minimax.io/docs/guides/models-intro)、[Perplexity 変更履歴](https://docs.perplexity.ai/docs/resources/changelog)、[OpenAI 非推奨情報](https://developers.openai.com/api/docs/deprecations)を参照してください。
- **日付の精度**：公式情報が日付のみの場合は `shutdown_date` を保存し、`shutdown_at` や公式タイムゾーンを補いません。バックエンドと UI は、指定日の UTC 00:00 から 36 時間後という同じ保守的な境界を使います。その時点で、すべての民用タイムゾーンで当日が終了しています。これは新規ルートの確認と状態表示に用いる TokenHub の境界であり、公式の停止時刻でも、それまでの利用を保証する期限でもありません。日付の通知は公表された暦日を維持し、タイムゾーン未公表と表示します。将来の `redirect_date` は予定として表示し、エイリアスを無効化しません。
- **地域別ライフサイクル**：Bedrock の Legacy/EOL は、対象地域と日付を通知用 metadata に記録します。基礎モデル、クロスリージョン inference profile、元の提供元の API に対する一律の提供終了規則ではありません。[AWS ライフサイクル表](https://docs.aws.amazon.com/bedrock/latest/userguide/model-lifecycle-legacy.html)で実際のデプロイ地域とアカウント権限を確認してください。
- **Gemini ネイティブ対応の範囲**：`gemini-4-argon` の共有コンテキストは 1,048,576 トークンで、思考レベル `low`、`medium`、`high` を追加しました。現在のリクエストごとの上限は、上の 11 月 19 日の更新を参照してください。
- **コストとプラン**：MiniMax M3 は入力長と Standard/Priority の料金段階を保持し、中国の CNY とグローバルの USD 見積を分けます。Alibaba/Tencent の Credits・ポイントと個人プランの利用制限も、該当サービスに保持します。OpenAI Ultrafast と Gemini の初期・将来価格は条件付き参考値です。今回、料金段階の自動選択、キャンペーン時計、通貨換算、これらの参考単価による自動計量は追加しません。不明、ゼロ、試用、サブスクリプションの参考値は無料の根拠になりません。新規ルートの公開前に実際のアカウントコストを確認してください。設定済みコストと過去のリクエストスナップショットは保持します。[MiniMax 料金](https://platform.minimax.io/docs/pricing/overview)、[Alibaba 個人プラン](https://www.alibabacloud.com/help/en/model-studio/token-plan-personal-overview)、[Tencent プラン](https://cloud.tencent.com/document/product/1823/130659)、[Ultrafast](https://developers.openai.com/api/docs/guides/ultrafast-mode)が出典です。
- **カタログ掲載のみの操作**：専用 Agent/Decisions API、リアルタイム音声、OCR/Parse、Contextualized・マルチモーダル埋め込みなど、`call_support=unsupported` の項目は発見可能な候補ですが、新しい有効ルートとして公開できません。通常の Chat やテキスト埋め込みへの対応は、これらの要求契約や固有の課金単位への対応を証明しません。中国 MiniMax のプレビューモデルも、設定済みエンドポイントとの互換性が未確認のため掲載のみです。実アカウントの権限、実際の上流推論の成功、請求内容、本番利用の準備完了を確認したものではありません。

## 2026-10-10 の確認範囲

標準モデルテンプレート、公式 Provider カタログ、生成される組み込み Provider プラグインカタログを更新します。OpenAI GPT-6 Sol/Luna と新しいメディアモデル、Claude 5.5 と Fable 5.1、Gemini 3.8 と Embedding 2、Qwen 3.8 とテキスト検索・画像・リアルタイムモデル、DeepSeek V4.1 Flash、Grok 4.7 と Imagine、MiMo V2.6、Doubao Seed 2.1、Mistral Large 4、Cohere Embed 5/Rerank 4、Voyage Rerank 3、および確認した Kimi、GLM、MiniMax、StepFun モデルが対象です。同じモデルが地域別やサブスクリプション別の Provider に載るため、Provider エントリー数と一意のテンプレート数は異なります。

標準候補テンプレートには OpenAI `text-embedding-3-small` と `text-embedding-3-large` も追加します。Amazon Nova 2 Sonic と Nova Multimodal Embeddings はカタログ掲載のみ（`call_support=unsupported`）で、Bedrock 固有の推論と課金契約は別途検証が必要です。

旧モデルの非推奨、提供終了、リダイレクトの根拠も保持します。モデル名の変更、ルート移行、保存済みコストの変更、本番リリースは自動実行しません。

新たに掲載された画像・音声・動画・ライブセッションのうち、`call_support=unsupported` のモデルはカタログ掲載のみです。この更新ではメディアやリアルタイムの新しいプロトコルアダプターを追加しません。既存のメディア連携はそれぞれの対応範囲に従います。[メディア API](media-apis.md)を参照してください。埋め込みと再ランキングの対応は、[テキスト埋め込み](embeddings.md)と[テキスト再ランキング](rerank.md)に記載された検証済みのテキスト契約に限られます。

## 管理画面での表示と動作

Provider の選択、モデル作成、Provider のモデル在庫で、プレビュー、サブスクリプションや追加権限、終了日時、代替 ID、リダイレクト、未対応の操作、確認が必要なコストを表示します。タイムスタンプは選択した UI 言語とローカルタイムゾーンで表示し、日付のみの通知はタイムゾーン変換せず公表された暦日を保持します。

- `active` は上流の提供状態であり、個別アカウントの利用権限を保証しません。
- `preview` は上流のプレビュー状態を保持します。`restricted` またはアクセス条件は、必要なプラン、承認、特別な権限を示します。
- `deprecated` は移行計画が必要な状態です。有効な `shutdown_at`、または `shutdown_date` の保守的な境界に達すると、新規ルートの公開を制限します。
- `retired` は、その公式モデルへの新しい有効ルートの公開を拒否します。
- `redirected` は、上流が旧名を受け付けて別モデルで処理する状態です。利用不能とは自動判定しません。
- `call_support=unsupported` は、カタログに表示しつつ、新しい有効ルートの公開を拒否します。

ポリシーは Provider の `catalog_id` と正確な上流モデル ID で照合します。公式 API の終了情報を、同名の第三者ホスティングや自前ホスティングへ一律適用しません。公開済みルートは自動で無効化・移行されません。既存ルートの対象と状態を変えない編集は保存できますが、対象の変更や再有効化では公開チェックを再実行します。従来の実行時の機能チェックは引き続き適用されます。

標準テンプレートは出典の `provider_catalog_id` と `provider_model_id` を保持します。選択した Provider カタログまたは上流 ID と異なる場合、継承したライフサイクル情報でそのデプロイを制限しません。選択したカタログの正確な一致には、そのカタログ自身のポリシーを適用します。DeepSeek の温度パラメーターは引き続き受け付けます。思考モードで効果がないという注記は metadata として保持し、パラメーターの受付制限には使いません。

通常のカタログ取り込みも出典のカタログ ID とモデル ID を保持します。出典のない過去のカタログ在庫には、現在のカタログとの正確な一致から得られるライフサイクル規則だけを適用するため、独立ホスティングへ変更しても旧公式モデルの終了制限を引き継ぎません。正確な一致では、撤回された制限も含め、現在のライフサイクル・対応情報で以前の通知フィールドを置き換えます。この応答上の処理は保存済みの情報、設定済みコスト、既存ルートを変更しません。

明示された `reasoning_effort_options` は過去の取り込み在庫も含めて Chat リクエストの受付判定に使用します。Jev は Chat と Responses の両方で要求された強度の値を確認し、互換性のない Claude 候補で、別の候補が処理できる要求を中断しません。明示された互換エイリアスは引き続き受け付け、強度の宣言がない在庫は従来の動作を保持します。

Jev は Chat と Responses の候補について、明示された正の `max_output_tokens` も確認します。総コンテキストが十分でも、単一応答の出力上限を超える候補は除外します。上限が未指定または無効な場合は従来の受付動作を保持します。

## 公開前に上流コストを確認する

カタログの価格は参考値であり、仕入先の請求書ではありません。保存済み Provider コストの自動更新にも使いません。参考価格が欠落またはゼロでも、無料とは限りません。地域、プラン、コンテキスト段階、時間帯、キャッシュ、画像品質、解像度、秒数、文字数、検索単位などで料金が変わります。

Provider 在庫のモデルが `pricing_status=unverified` で、正の入力・出力コストも明示的な確認も設定されていない場合、新しい有効ルートの公開を拒否します。その Provider のモデル在庫で、実際のアカウントの料金と課金単位を確認し、上流コストを入力して保存してください。確認済みコストの保存により、設定済みと記録されます。実際に無料なら、確認後にゼロを明示入力して保存してください。未確認のカタログのゼロを放置するだけでは確認になりません。検索モデルには従来の Token または検索単位料金と確認の要件も適用されます。

正の価格でも、カタログの参考値にすぎない場合があります。`pricing_status=unverified` と `catalog_price_reference=true` が設定されていると、正の数値だけでは新規ルートのコスト確認を満たしません。確認済みの GPT-6 項目は短コンテキストの参考単価を保持しますが、入力が 272,000 Token を超える場合は別の料金段階になります。適用コストを確認し、明示的に `pricing_status=configured` として保存すると、この公開制限が解除されます。通知情報の適用は既存在庫の設定済みの正のコストを上書きせず、この料金フラグもコピーしません。

現在の未確認カタログ項目と正確に一致し、過去の在庫の入力・出力コストがともにゼロで、料金状態や明示確認もない場合は、一覧表示と新規ルート確認時に未確認の通知を適用します。この情報は永続化せず、既存ルートの課金を変更しません。保存済みの正のコストと明示的に設定したコストは保持します。正確なカタログ一致がない在庫は遡及チェックの対象外です。テナント料金と上流コストは分けて管理してください。CNY から USD への自動換算、ピーク/オフピークや長コンテキスト料金の平坦化、従量料金のサブスクリプションへの転用、画像・秒・文字料金の Token 料金への変換は行いません。構造化された料金メモは上流条件の記録であり、新しい課金式を実装しません。公開前に必要な課金単位への対応も確認してください。

Token コストの全項目フォームを保存すると、表示された入力・出力・キャッシュ読み取りの Token 単価を、ゼロを含めて明示確認したことを `pricing_status=configured` として保存します。ルート公開検証と上流課金スナップショットは同じ確認状態を使用します。キャッシュ書き込みは個別の設定フラグと継承規則を維持し、ネイティブ課金単位には別途価格が必要です。未確認の過去のゼロ値は不明のままとし、確認前のリクエストスナップショットを再計算しません。

検索モデルの簡易エディターは従来どおり入力またはネイティブ単位の価格のみを確認し、非表示の出力・キャッシュ読み取り単価は確認済みとみなしません。

## 保守者向け metadata の規約

カタログモデルの `metadata` は文字列値として渡されます。構造化された根拠は JSON 文字列に変換してください。コードが明示的に利用する項目以外は説明情報です。

| フィールド | 意味と保守ルール |
| --- | --- |
| `upstream_source`, `verified_at` | 一次資料の URL と確認日（`YYYY-MM-DD`）。ID とパラメーターを定義する提供元を記録します。 |
| `catalog_reviewed_at` | 確認済みの印。後の公開カタログが古い場合でも、この正確なモデル項目を保持します。上流が変わったら再確認します。 |
| `availability`, `access_requirement` | `active`、`preview`、`restricted` と、必要なプランや承認。従量 API の提供からサブスクリプション対応を推測しません。 |
| `lifecycle_status`, `lifecycle_source` | `active`、`deprecated`、`retired`、`redirected`。該当 Provider の公式告知を根拠にします。 |
| `shutdown_at`, `shutdown_date`, `replacement_model` | 公式に時刻が公表されている場合のみ、オフセット付き RFC 3339 を使用します。それ以外は `shutdown_date`（`YYYY-MM-DD`）と不明なタイムゾーンを保持し、バックエンド/UI は上記の 36 時間規則を使用します。正確な代替 ID を記録します。 |
| `redirect_at`, `redirect_date`, `replacement_note` | 上流のリダイレクト予定と条件。タイムスタンプまたは日付のみの精度を保持します。将来の日付は予定であり、完了済みのリダイレクトや呼び出し失敗とは扱いません。 |
| `new_user_restriction_date`, `regional_lifecycle_status`, `regional_legacy_date`, `regional_eol_date`, `lifecycle_regions` | 新規ユーザー制限と地域別 Legacy/EOL を全体の提供終了から分離します。地域別フィールドは通知用で、無条件の公開拒否には使いません。 |
| `call_support`, `support_note`, `call_support_scope` | 掲載のみの操作には `unsupported` を使用し、不足する契約や `text-only` などの範囲を説明します。省略はアカウント・結合テスト済みを意味しません。 |
| `pricing_status`, `pricing_source`, `pricing_note` | 使用可能な参考価格は `reference`、管理者の設定が必要なら `unverified`、明示確認後は `configured`。出典と条件を保持します。 |
| `catalog_price_reference` | `true` は入力済み価格が参考値であることを示します。`pricing_status=unverified` と併用すると、入力・出力価格が正でも新しい有効ルートの公開前に明示的なコスト確認が必要です。`configured` として保存すると、この制限が解除されます。 |
| `original_currency`, `original_unit`, `original_prices` | 元の通貨、課金単位、構造化価格。暗黙の為替換算には使いません。 |
| `pricing_tiers`, `pricing_schedule`, `reference_token_prices` | 条件付き・キャンペーン価格。条件と期間を保持し、最安値を一律のコストにしません。 |
| `billing_unit` と単位別価格フィールド | Token、検索単位、画像、秒、文字を区別します。検索単位料金は百万 Token 当たりの料金ではありません。 |
| `max_input_tokens`, `max_output_tokens`, 推論・埋め込み項目 | 入力、出力、コンテキスト、推論予算、次元、ベクトル空間 ID を区別します。未確認の上限は省略して理由を記録します。 |

カタログ更新は確認済みモデルを保持し、未確認モデルと新しい上流 ID の更新を許可します。通知情報の適用はライフサイクルと対応範囲を更新し、管理者が保存したコストやカスタムメタデータを上書きしません。

## 確認と更新の手順

1. 3 層のカタログを調べ、正確な Provider ID、上流モデル ID、地域、プランを照合します。無関係なローカル変更を保持します。
2. 公式モデルカード、API 契約、料金表、終了告知を読みます。発表、プレビュー、ホスト API、ダウンロード可能な重みを区別します。上限の矛盾は現在の API/モデルページで再確認し、残る不確実性を記録します。
3. 入出力モダリティ、エンドポイント、推論制御、ツール履歴、コンテキスト・出力上限、課金単位を確認します。未対応操作を明示し、新しいアダプターがあるとは主張しません。埋め込みモデル変更時はインデックス再構築が必要な場合があります。同じ次元だけでは互換性を証明できません。
4. 標準テンプレートと適切な公式 Provider 項目を更新し、出典と確認 metadata を保持します。`node tools/generate-builtin-provider-plugins.mjs` で組み込みプラグインを再生成します。公式の終了情報や価格を集約サービスへ自動転用しません。
5. 変更に関係するカタログ、公開ポリシー、プロトコル契約、翻訳のチェックを実行します。ゼロコストの明示保存、未対応操作、終了モデルを含め、新規と既存のルートを別々に確認します。
6. 顧客トラフィックを有効にする前に、実際のアカウントで地域、権限、パラメーター、ストリーミング・ツール利用、計量、料金を確認します。ローカルテストや PR は、アカウント確認や本番稼働を意味しません。ルート移行は別途計画します。

## 一次資料

以下は 2026-10-10 の確認に使用した公式情報の入口です。モデル別の詳細な出典は metadata に保持します。後の更新時には再確認してください。

| 提供元 | 公式資料 |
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
