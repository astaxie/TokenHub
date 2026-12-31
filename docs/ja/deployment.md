# デプロイ

Language: [English](../deployment.md) | [简体中文](../zh-CN/deployment.md) | 日本語

TokenHub は、Go バックエンド、Next.js 管理コンソール、SQLite 永続化で構成されるプライベートデプロイ向けのサービスです。

サブスクリプションアカウントでは、[サブスクリプションとアカウント Provider](subscription-providers.md)で Node と Claude CLI の依存関係、リモート OAuth コールバック、同一インスタンスのセッション要件を確認してください。

## データベースの選択

TokenHub は 2 種類のデータベースバックエンドをサポートしています。

以下のコマンドは Docker Compose を使用します。どちらのバックエンドも Docker なしで同様にサポートされます。[ネイティブ Release + systemd](#ネイティブ-release--systemd)を参照してください。

### SQLite（デフォルト）

**利点：**
- 設定不要で、別途データベースサービスが不要
- 中小規模のデプロイに適する
- バックアップが簡単（ファイルを直接コピー）

**ユースケース：**
- 開発およびテスト環境
- 1000 ユーザー未満のデプロイ
- 単一サーバーのデプロイ

**デプロイ：**

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml up -d --remove-orphans
```

### PostgreSQL（本番環境推奨）

**利点：**
- 高並行シナリオに適したエンタープライズ級データベース
- より優れたトランザクションサポートとデータ整合性
- レプリケーションと高可用性をサポート

**ユースケース：**
- 本番環境
- 1000 ユーザーを超えるデプロイ
- 高可用性要件

**デプロイ：**

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.postgres.yml up -d --remove-orphans
```

PostgreSQL の詳細な設定については、[PostgreSQL セットアップガイド](../postgresql-setup.md)を参照してください。

### リモート PostgreSQL を使用するマルチインスタンス構成

デフォルトのインストールでは、SQLite を使用するフロントエンド 1 台とバックエンド 1 台を起動します。水平スケールが必要で、データベースを Compose プロジェクト外で管理する場合は `deploy/docker-compose.remote-postgres.yml` を使用します。この構成はスケール可能なバックエンドとフロントエンドの前に Nginx ゲートウェイを配置し、ローカルデータベースを起動しません。

```mermaid
flowchart TB
    clients["クライアント<br/>管理コンソール · OpenAI SDK"] --> nginx["Nginx ゲートウェイ<br/>負荷分散 · ヘルスチェック"]
    nginx --> frontend["フロントエンドレプリカ × N"]
    frontend --> backend["バックエンドレプリカ × N"]
    backend <--> providers["モデル Provider"]

    local["data/model-catalog.yaml<br/>候補モデルのメタデータ"] -->|"起動時に解析して候補テンプレートを upsert<br/>クラスタリースでレプリカを直列化"| backend
    providerCatalog["data/provider-catalog.json<br/>バージョン管理された Provider テンプレートと候補モデル"] -->|"管理者による Provider の作成・更新"| backend
    backend <-->|"モデル · ルート · Provider カタログスナップショット<br/>共有状態 · データベースロック"| postgres[("共有 PostgreSQL")]

    backend -->|"Provider を作成"| rule["ルート作成ルール<br/>明示的に有効化した候補 → Model に追加 → Route<br/>自動候補 ∩ ローカル Model → Route"]
    local -.-> rule
    providerCatalog -.-> rule
    rule -->|"一致する Route を作成"| postgres
```

マルチインスタンスモードでは：

- Nginx が管理コンソール、API、ヘルスチェックのトラフィックを正常なレプリカへ分散します。
- Nginx は `/docs`、`/openapi.json`、`/openapi.yaml` をバックエンドへ転送するため、セルフホストの公開ゲートウェイ API リファレンスはモデル API と同じ公開 origin を使用します。
- バックエンドレプリカは、永続設定、OAuth セッション、クォータカウンター、監査データ、クラスターロック、実行中リクエストの並行数リースを PostgreSQL で共有します。
- リースの期限と所有権は PostgreSQL のクロックで判定し、ホスト間の時刻ずれによる早期引き継ぎを防ぎます。所有権を失った処理はハートビートによってキャンセルされます。
- 設定されたモデルカタログの候補モデルメタデータはバックエンドの起動ごとに同期され、冪等な同期処理はクラスターロックによって直列化されます。
- Provider テンプレートと候補モデルは、リポジトリでバージョン管理されたローカルカタログから読み込まれ、実行時にリモートカタログサービスへ依存しません。
- バックエンドはローカル Provider カタログのスナップショットを PostgreSQL に永続化するため、全レプリカで同じカタログを使用できます。ローカルファイルがない場合は、データベースへ保存された組み込みテンプレートにフォールバックします。
- データベースの調整障害では Provider の容量だけを解放し、正常なモデル Provider を誤って失敗扱いにしません。

`deploy/.env` にリモート `TOKENHUB_DATABASE_URL`、公開ゲートウェイ URL、本番用シークレット、信頼するプロキシ CIDR、および必要な `TOKENHUB_BACKEND_REPLICAS` と `TOKENHUB_FRONTEND_REPLICAS` を設定して実行します。

```bash
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.remote-postgres.yml up -d
```

すべてのレプリカで同じ `TOKENHUB_SECRET_KEY` を使用してください。`TOKENHUB_DB_MAX_OPEN_CONNS` はレプリカ単位なので、合計接続数が PostgreSQL の上限を下回るように設定します。SQLite ファイルを複数のバックエンドで共有してはいけません。

`./deploy/test-multi-instance.sh` で実際の 2 インスタンス PostgreSQL E2E テストを実行できます。

### Kubernetes（Helm）

Kubernetes クラスターでは `deploy/helm/tokenhub` の Helm チャートを使用します。各 Pod は 1 つのコンテナで両プロセスを実行し、本番ではマネージド PostgreSQL と組み合わせ(クイックテストには組み込みサブチャートを利用可能)、デフォルトでステートレスです。実行時にインストールしたプラグインパッケージは、イメージに焼き込まない限り Pod の入れ替えで失われます。オプションの PodMonitor と ExternalSecret 対応には、対応する Operator CRD が必要です。インストール手順、ルーティング、アップグレードの動作は [Kubernetes デプロイ](kubernetes.md) を参照してください。

## ネイティブ Release + systemd

systemd を使用する単一 Linux ホストでは、ネイティブ Release インストールを利用できます。ネイティブパッケージは `linux/amd64` と `linux/arm64` に対応し、Go バックエンド、スタンドアロン Next.js コンソール、対応する Node.js ランタイムを含みます。

インストーラーをダウンロードして内容を確認し、最新の安定版 Release をインストールします。

```bash
curl -fsSL https://raw.githubusercontent.com/astaxie/TokenHub/main/deploy/native/install.sh \
  -o /tmp/tokenhub-install.sh
sudo bash /tmp/tokenhub-install.sh install
```

`TOKENHUB_PUBLIC_HOST` が未設定の場合、インストーラーは `https://ipinfo.io/json` に問い合わせ、検証済みの IP を使用します。取得できない場合は、`hostname -I` の最初のアドレス、次に `127.0.0.1` へフォールバックします。NAT、プロキシ、ロードバランサーの背後では、検出した送信元 IP とユーザーがアクセスする受信先アドレスが異なることがあるため、その場合は `TOKENHUB_PUBLIC_HOST` を明示的に設定してください。IPv6 リテラルを使用すると、URL の生成時に角括弧が自動的に追加されます。

```bash
sudo env TOKENHUB_PUBLIC_HOST=tokenhub.example.com \
  bash /tmp/tokenhub-install.sh install
```

解決したホストは `/etc/tokenhub/tokenhub.env` に保存され、その後のインストーラー実行でも再利用されます。これにより、自動 IP 検出の結果が変化してもアップグレード時の表示 URL は変わりません。

デフォルトの SQLite ではなく、初回起動から PostgreSQL を使用する場合は、最初のインストール時にデータベース URL を渡します。

```bash
sudo env \
  TOKENHUB_DATABASE_URL='postgres://user:password@db.example.com:5432/tokenhub?sslmode=require' \
  bash /tmp/tokenhub-install.sh install
```

インストーラーがこの値を `/etc/tokenhub/tokenhub.env` に書き込むのは、設定を初めて作成するときだけです。その後の install、upgrade、rollback では既存の設定を保持します。データベースを意図的に変更する場合は、このファイルを編集して TokenHub を再起動してください。

初回インストールでは、本番用シークレットと初期管理者パスワードが生成されます。パスワードは一度だけ表示されます。実行ファイルは次の場所に分けて保存されます。

- Release と `current` シンボリックリンク: `/opt/tokenhub`
- 設定とシークレット: `/etc/tokenhub/tokenhub.env`
- SQLite データベースとバックアップ: `/var/lib/tokenhub`
- 生成画像: `/var/lib/tokenhub/images`
- Linux systemd ユニット: `/etc/systemd/system/tokenhub.service`

公開 URL、CORS Origin、ポート、データベース、シークレットを変更する場合は `/etc/tokenhub/tokenhub.env` を編集して、サービスを再起動します。

```bash
sudo systemctl restart tokenhub
sudo systemctl status tokenhub
sudo journalctl -u tokenhub -f
```

インストーラーは、Release アーカイブを `checksums.txt` で検証してから有効化し、アップグレード時も設定とデータを保持します。

```bash
sudo bash /tmp/tokenhub-install.sh upgrade
sudo bash /tmp/tokenhub-install.sh upgrade --version 0.3.3
sudo bash /tmp/tokenhub-install.sh rollback --version 0.3.2
sudo bash /tmp/tokenhub-install.sh uninstall
```

`upgrade` は、インストール済みバージョンより古い対象を拒否します。ダウングレードする場合は、明示的に `rollback` を使用してください。古いインストーラーで作成した環境をアップグレードすると、`TOKENHUB_IMAGE_STORAGE_DIR` が未設定の場合に限り、永続画像ディレクトリとして `/var/lib/tokenhub/images` が自動的に追加されます。

`uninstall` は `/etc/tokenhub` と `/var/lib/tokenhub` を保持します。設定とアプリケーションデータも削除する場合に限り、`uninstall --purge` を使用してください。
インストーラーは、アプリケーション、設定、状態の各ディレクトリに所有権マーカーを記録します。マーカーがない、または現在の設定と一致しないディレクトリは再帰削除されず、`/opt`、`/etc`、`/var/lib` などのシステムレベルのパスを管理対象ディレクトリとして指定することもできません。初回インストールでは、バックエンドとフロントエンドに同じポートを指定できません。`ss` または `lsof` が利用できる場合は、Release のダウンロード前に使用中のポートも拒否します。インストールまたはアップグレードは、systemd ユニットが active になり、バックエンドのヘルスチェックと管理コンソールの両方が応答した後にのみ成功と報告されます。Readiness に失敗した場合は、直近のサービスログも出力します。

fork をテストする場合は、その fork のインストーラーをダウンロードし、公開 Release リポジトリを指定します。

```bash
sudo env TOKENHUB_RELEASE_REPOSITORY=your-account/TokenHub \
  bash /tmp/tokenhub-install.sh install --version 0.3.3
```

ネイティブ Release インストールは、バージョンパネルに「ネイティブ Release」と表示されます。管理者はパネルから更新またはロールバックを直接ダウンロードして検証し、「今すぐ再起動」を選択して systemd で対象バージョンを有効化できます。各 GitHub Release タグは `v` で始まる厳密なセマンティックバージョンで、Linux アーカイブと `checksums.txt` を含む必要があります。Release の公開時に `.github/workflows/native-release.yml` が `linux/amd64` と `linux/arm64` のファイルをビルドして添付します。
ダウンロードおよび検証済みの Release はローカルに保持されるため、GitHub Releases API に接続できない場合でもロールバックできます。

## Docker Compose

デプロイ用の環境変数ファイルを作成します。

```bash
cp deploy/.env.example deploy/.env
```

起動前に `deploy/.env` を確認してください。

- `TOKENHUB_ADMIN_TOKEN`: 任意の Admin API 静的 Token。運用自動化で必要な場合は 32 バイト以上のランダム値を設定し、不要な場合はプレースホルダーのままにして無効化します。
- `TOKENHUB_BOOTSTRAP_ADMIN_PASSWORD`: 任意の初期 `admin` パスワード。12 バイト以上の値を設定するか、プレースホルダーのままにして TokenHub に生成させます。
- `TOKENHUB_SECRET_KEY`: バックエンド暗号化ルートキー。PostgreSQL と既存の SQLite データベースでは、32 バイト以上の安定した値が必須です。新規のファイル型 SQLite デプロイでは、プレースホルダーのままにするとデータベースの隣に権限 `0600` のキーファイルを生成します。
- `TOKENHUB_IMAGE_TAG`: 管理対象 TokenHub イメージのタグ。デフォルトは `latest`。
- `TOKENHUB_PUBLIC_BASE_URL`: ユーザーに表示するバックエンド URL。
- `TOKENHUB_FRONTEND_BASE_PATH`: コンソールのビルド時 URL プレフィックス。Next.js に組み込まれるため、変更後はフロントエンドイメージを再ビルドしてください。
- `TOKENHUB_API_BASE_URL`: ブラウザの管理コンソールが使用するバックエンド URL。フロントエンドサーバーが実行時に読み取ります。非推奨の `NEXT_PUBLIC_API_BASE_URL` は、1 回の互換期間に限りフォールバックとして残します。
- `TOKENHUB_BACKEND_PORT`: バックエンドのホスト側ポート。デフォルトは `8080`。
- `TOKENHUB_FRONTEND_PORT`: 管理コンソールのホスト側ポート。デフォルトは `3000`。
- `TOKENHUB_BACKEND_REPLICAS`: リモート PostgreSQL Compose のバックエンドレプリカ数。デフォルトは `2`。
- `TOKENHUB_FRONTEND_REPLICAS`: リモート PostgreSQL Compose のフロントエンドレプリカ数。デフォルトは `2`。

### 同一オリジンのサブパスでのコンソール

リバースプロキシは、1 つのホスト名の別々のプレフィックスでコンソールとバックエンド API を公開できます。その場合、`TOKENHUB_PUBLIC_BASE_URL`、`TOKENHUB_API_BASE_URL`、`TOKENHUB_CORS_ALLOWED_ORIGINS` を同じ構成に揃えてください:

- フロントエンドイメージを `TOKENHUB_FRONTEND_BASE_PATH=/gateway/tokenhub` でビルドします。
- フロントエンド実行時の `TOKENHUB_API_BASE_URL=/gateway/tokenhub-api` を設定します。相対値にすると、ブラウザーのリクエストは現在のオリジンに留まります。
- バックエンドの `TOKENHUB_PUBLIC_BASE_URL=https://console.example.com/gateway/tokenhub-api` と `TOKENHUB_CORS_ALLOWED_ORIGINS=https://console.example.com` を設定します。CORS はパスを含まないオリジンと照合します。
- ID プロバイダーに `https://console.example.com/gateway/tokenhub-api/api/admin/auth/oauth/callback` を登録します。
- 両方のプレフィックスをそれぞれのサービスへルーティングしますが、2 つのルールは扱いが異なります。バックエンドへ転送する前に `/gateway/tokenhub-api` を取り除きます。Next.js へ転送するときは `/gateway/tokenhub` を残してください。バンドルはこのプレフィックスでビルドされているため、取り除くとコンソールのルートが `/` になり、そのプレフィックスへ戻すリダイレクトがループします。プレフィックス付きのアセットも一致しなくなります。たとえば末尾にスラッシュを付けない `proxy_pass http://frontend:3000;` なら、上流 URI は `/gateway/tokenhub/` のままです。OAuth コールバックの cookie パスは書き換えないでください。バックエンドが設定されたリダイレクト URI から導出します。

この構成では、同じオリジン上の他のアプリケーションがブラウザーのセキュリティ境界を共有します。同じタブ内の同オリジンのスクリプトは同一オリジンのストレージを読み取れます。この信頼が許容できない場合は、別のホスト名で分離してください。Compose のビルド引数はローカルビルドにのみ影響するため、実行時に変数を変えてもビルド済みイメージは変わりません。`./start.sh` を使う場合は、Next.js の起動前に変数をエクスポートするか、フロントエンドの環境ファイルへ記述してください。

バックエンドは `/docs` で公開ゲートウェイ API リファレンスを提供し、`/openapi.json` と `/openapi.yaml` で機械可読の OpenAPI 3.1 契約を提供します。ドキュメント内の server URL は `TOKENHUB_PUBLIC_BASE_URL` が設定されていればそれを使用し、未設定の場合は現在のリクエスト origin を使用します。リバースプロキシ配下では、`TOKENHUB_PUBLIC_BASE_URL` をブラウザから到達できるバックエンド origin と一致させてください。

ブラウザクライアント（`/docs` の **Try it out** フローを含む）は、ドキュメントページとバックエンドゲートウェイが同一 origin の場合だけ追加の CORS 設定なしで呼び出せます。管理コンソールまたはドキュメントが `TOKENHUB_PUBLIC_BASE_URL` と異なる origin で提供される場合は、その正確なブラウザ origin を `TOKENHUB_CORS_ALLOWED_ORIGINS` に追加してください。ブラウザ呼び出しを動かすためだけに、本番環境の CORS をワイルドカードで緩めないでください。

リポジトリルートから起動します。

```bash
./deploy/install.sh
```

スクリプトは Compose の環境変数を検証し、公開済みイメージを取得して、ローカルではビルドせずに管理対象アプリケーションコンテナを起動します。Compose のヘルスチェックが成功するまで最大 180 秒待ってから成功を報告します。以前の 2 コンテナ構成から更新する場合、廃止された個別フロントエンドコンテナを削除しますが、`tokenhub-data` ボリュームは保持します。GHCR イメージの初回公開中に取得できない場合は、現在のチェックアウトからのビルドへ自動的に切り替えます。秘密値を表示せずに安全でない変数を個別に報告します。新しいバックエンドが起動に失敗するか healthy にならない場合、その試行のログを最大 100 行表示します。

インストーラーは現在の `docker compose` CLI プラグインを優先し、それがなく旧式コマンドだけが利用可能な場合に `docker-compose` へフォールバックします。`config --format` は利用できるものの `config --environment` を持たない Compose リリースにも対応し、この互換経路では `python3` が必要です。

イメージを取得したりコンテナを起動したりせず、設定だけを検証するには次を実行します。

```bash
./deploy/install.sh --check-only
```

別の環境ファイルを使用する場合は、`./deploy/install.sh --env-file /path/to/deploy.env` を実行します。

### 公開イメージのバージョンルール

GitHub Actions は `linux/amd64` と `linux/arm64` 向けに完全な `ghcr.io/astaxie/tokenhub-backend` イメージを公開します。互換性のためイメージ名は維持しますが、バックエンド、スタンドアロン Next.js コンソール、Node.js ランタイム、コンテナスーパーバイザーを含みます。

- 厳密な `v` プレフィックス付きセマンティックタグで GitHub Release を公開すると、対応する数値イメージタグを自動生成します。プレリリースでない場合は、メジャー・マイナータグと `latest` も更新します。
- `workflow_dispatch` では `edge` または分離された `manual-*` タグのみを公開でき、正式なリリースタグや `latest` は上書きできません。
- PR ではコンテナイメージをビルドまたは push しません。
- `main` へのマージではイメージを公開しません。

ワークフローは、まず実行ごとのステージングタグでマルチプラットフォームイメージを push して検証し、その後に最終タグを公開します。本番環境では `latest` ではなく、完全なリリースタグを固定することを推奨します。

GHCR で初めて公開した Package はデフォルトで非公開です。匿名デプロイを有効にする前に、リポジトリ所有者がその Package を Public に変更する必要があります。それまでは、デフォルトの `latest` タグを使用するデプロイに限り、取得に失敗するとローカルのソースビルドへ自動的に切り替えます。明示した `TOKENHUB_IMAGE_TAG` を取得できない場合、現在のソースをそのバージョンとして扱わず、インストールスクリプトは終了します。

### Docker のバージョン状態とロールバック

プラットフォーム管理者は TokenHub ロゴの下にあるバージョンバッジを選択すると、実行中のバージョン、最新の安定版 GitHub Release、最大 3 件の過去の安定版を確認できます。正式なイメージビルドには公開ワークフローから正確なバージョンが設定され、ローカルのソースビルドにはパッケージバージョンとソースビルドの表示が使用されます。管理対象の更新、ロールバック、再起動リクエストは管理者監査ログに記録されます。

バージョン確認は、タイムアウト付きの送信 HTTPS リクエストで公開 GitHub Releases API にアクセスし、成功結果を 20 分間キャッシュします。デフォルトでは `astaxie/TokenHub` を確認します。fork の Release を検証する場合、管理者は `TOKENHUB_RELEASE_REPOSITORY` に信頼できる公開 `owner/repository` を設定できます。GitHub の障害や Release がまだない状態でもゲートウェイトラフィックには影響せず、パネルは現在のバージョンを保ったまま利用不可の状態を表示します。

たとえば、ソース実行中に fork の Release を確認するには次を実行します。

```bash
TOKENHUB_RELEASE_REPOSITORY=your-account/TokenHub ./start.sh
```

デフォルトの SQLite およびローカル PostgreSQL Compose は、1 つの管理対象アプリケーションコンテナを使用します。管理者は「今すぐ更新」を選択し、チェックサム検証済みのプラットフォーム Release バンドルが `tokenhub-releases` ボリュームへインストールされた後に「今すぐ再起動」を選択できます。応答後にプロセスが終了し、Docker の `restart: unless-stopped` が対象バージョンのバックエンドとフロントエンドを同時に起動します。Docker Socket のマウントやホスト daemon の操作は行いません。

新しく取得したイメージがこのボリュームを初めて使用すると、そのイメージバージョンとコンテンツフィンガープリントが基準になります。画面から適用したバージョン、`current` リンク、履歴 Release は `tokenhub-releases` に保存されるため、同じイメージでの通常の再起動やコンテナ再作成でも更新結果は保持されます。別のイメージを取得した場合や、同じバージョンで異なるソースを再ビルドした場合は、新しいイメージ内容が有効化されます。リモート PostgreSQL のマルチインスタンス Compose では、管理リクエストを受けた 1 レプリカだけが変わることによるバージョン分裂を防ぐため、インプレース更新を無効化します。このモードのパネルでは、設定済みのレプリカ数を保持するため、元の Compose ファイルと環境設定を使用した手動更新を案内します。ソースデプロイでも手動更新の案内を維持します。ロールバック前にはデータベースをバックアップし、対象リリースが現在のスキーマをサポートすることを確認してください。

### 任意: ローカルビルド

現在のチェックアウトからイメージをビルドする場合は、次を実行します。

```bash
./deploy/install.sh --build
```

以下の高速化設定は、ローカルのソースビルドにのみ適用されます。

このプロジェクトの Dockerfile には、地域依存のパッケージミラーをハードコードしません。サーバーから Docker Hub、npm、Go Module ソースへのアクセスが遅い場合は、Dockerfile を編集せず、デプロイ先サーバー側で高速化を設定してください。

ベースイメージの取得には、サーバーの Docker daemon にレジストリミラーを設定できます。例として `/etc/docker/daemon.json` を編集し、Docker を再起動します。

```json
{
	"registry-mirrors": [
		"https://<your-docker-registry-mirror>"
	]
}
```

イメージビルド中の依存関係ダウンロードについては、サーバーで Docker または BuildKit 向けの HTTP/HTTPS アウトバウンドプロキシを設定することを推奨します。これによりビルドの移植性を保ち、環境固有の npm や Go proxy 設定をリポジトリにコミットせずに済みます。

デプロイ環境から上流レジストリへの直接アクセスが遅い場合は、次のサーバー側設定例を参考にできます。

```bash
# Go Module のダウンロード
go env -w GOPROXY=https://goproxy.cn,direct

# npm パッケージのダウンロード
npm config set registry https://registry.npmmirror.com
```

これらのコマンドはサーバーまたはビルド環境を設定するためのものです。環境固有の fork を意図的に保守する場合を除き、プロジェクトの Dockerfile には直接追加しないでください。

Compose は次を起動します。

- バックエンド: `http://localhost:8080`
- フロントエンド: `http://localhost:3000`
- SQLite データ: Docker named volume `tokenhub-data`
- モデルカタログ: 選択したバックエンドイメージに含まれるバージョン

状態を確認します。

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml ps
```

初回管理者ログイン:

- ユーザー名: `admin`
- パスワード: 設定した `TOKENHUB_BOOTSTRAP_ADMIN_PASSWORD`、または次のコマンドで取得する自動生成値:

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml \
  exec tokenhub-backend /opt/tokenhub/current/bin/tokenhub initial-admin-password
```

自動生成パスワードは暗号文としてのみ保存され、初回ログイン成功後またはパスワードリセット後は取得できません。ログイン後に変更してください。Kubernetes では `kubectl exec <pod> -- ...` から同じコマンドを実行できます。

`prod`、`production`、ステージングなどの非開発環境では、既知の Admin Token と初期パスワードのプレースホルダーを未設定として扱い、それ以外の空でない弱い値は拒否します。暗号化ルートキーは、新規のファイル型 SQLite データベースで一度だけ生成する場合を除いて必須です。既存データベースに対して代替キーを自動生成することはありません。

安全に起動できない構成では、プロセスは `/livez` に応答し続けますが、`/readyz`、`/healthz`、アプリケーションルートは `503` を返します。これによりオーケストレーターの liveness 再起動ループを防ぎながら、Pod をサービス対象から外します。構成を修正して TokenHub を再起動してください。liveness probe には `/livez`、readiness probe には `/readyz` を使用します。

ログを手動で確認または追跡します。

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml logs -f
```

停止します。

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml down
```

停止して SQLite データボリュームも削除します。

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml down -v
```

`down -v` は、ローカルデータを削除したい場合にのみ使用してください。

### 統合アプリケーションコンテナのメモリ予算

デフォルトの SQLite とローカル PostgreSQL Compose は、バックエンドとフロントエンドを含むアプリケーションコンテナのメモリを 4 GiB に制限します。`TOKENHUB_CONTAINER_MEMORY_LIMIT=4g` は `mem_limit` と `memswap_limit` の両方を設定し、コンテナの swap を無効にします。`GOMEMLIMIT=2GiB` は Go ランタイムに低いソフト目標を設定し、SQLite/cgo の割り当て、Next.js、コンテナに計上されるページキャッシュの余裕を残します。Go はこの目標を超える場合があり、RSS の上限ではありません。コンテナ上限に達するとアプリケーションが終了し、リクエストが中断される可能性があります。これらの制限はリソース増大の影響を抑えますが、過去の障害原因の確定や過負荷時の可用性の保証にはなりません。

ホストと負荷に合わせて `deploy/.env` の両方の値を調整し、OS と他のサービス（ローカル PostgreSQL を含む）にメモリを残してください。Go の目標はコンテナ上限より低く保ちます。コンテナ上限だけを下げると、回避できる再起動が発生する場合があります。元の Compose ファイルでアプリケーションコンテナを再作成して適用します。例：

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml up -d tokenhub-backend
docker inspect --format 'memory={{.HostConfig.Memory}} memory_swap={{.HostConfig.MemorySwap}} oom_killed={{.State.OOMKilled}} restarts={{.RestartCount}}' tokenhub-backend
```

`./start.sh` もバックエンドに `GOMEMLIMIT=2GiB` を設定します。起動シェルで `GOMEMLIMIT=1GiB ./start.sh` のように上書きできます。Go はアプリケーションの `.env` 読み込み前にこの設定を読むため、`backend/.env` だけに書いてもランタイムは設定されません。直接起動やネイティブ構成では、エクスポートした `GOMEMLIMIT` またはサービス環境変数と、別途 OS のメモリ制限が必要です。リモート PostgreSQL のマルチインスタンス Compose と Helm は、サービスごとのリソース予算を設定してください。統合コンテナ向けのデフォルトは適用されません。

## ローカルで本番ビルドを実行する（Docker なし）

`deploy/local/run-local.sh` は、Docker も root も systemd も使わずに、自分のマシンで本番ビルドからバックエンドとコンソールを実行します。これは開発用の補助手段であり、デプロイ手段ではありません。サーバーに TokenHub をインストールする場合は[ネイティブ Release + systemd](#ネイティブ-release--systemd) または [Docker Compose](#docker-compose) を使用してください。

```bash
./deploy/local/run-local.sh          # フォアグラウンド。Ctrl-C で両方停止
./deploy/local/run-local.sh -d       # バックグラウンド。すぐに戻る
./deploy/local/run-local.sh status
./deploy/local/run-local.sh logs -f
./deploy/local/run-local.sh stop
```

必要に応じて両コンポーネントをビルドし、ループバック上で実行します。バイナリ、コンソールバンドル、データベース、ログ、pid ファイルはすべてリポジトリ内の `.tokenhub/`（gitignore 済み）に置かれ、そのディレクトリを削除すればインスタンスをリセットできます。ビルド時にはフロントエンドの通常の無視対象成果物（`frontend/node_modules`、`frontend/.next`）も更新されることがあります。システム全体へのインストールもサービスアカウントの作成も行いません。

実行されるのは dev サーバーではなく**本番ビルド**（デプロイ時と同じ standalone バンドル）なので、本番ビルドでのみ現れる問題を検出できます。開発用の資格情報（`admin` / `admin123456`）を使用し、ループバックのみにバインドし、データは `.tokenhub/tokenhub.db` の SQLite に保存されます。

`-d` を付けるとサービスは起動元のシェルから切り離され、シェルの終了後もターミナルを閉じた後も動き続けます。ただし再起動後は自動で復帰しません。それが必要な場合は正式なインストール方法を使用してください。どちらのモードでも pid ファイルを記録するため、`status` と `stop` はフォアグラウンドのインスタンスにも有効です。`stop` はシグナルを送る前に記録された pid が本当にこのインスタンスのものかを検証するので、再利用された pid を誤って kill することはありません。また起動前に両方のポートを確保するため、既に他のサービスが応答しているポートを「起動成功」と誤認することもありません。

バックエンドは cgo 経由で SQLite をリンクするため、Go（バージョンは `backend/go.mod` を参照）、Node 22.23.1 以上（`.nvmrc` に固定）、npm、C コンパイラが必要です。組み込みサブスクリプションアダプターも Node を使用します。Docker イメージとネイティブ Release パッケージには既に含まれ、ネイティブサービスは同梱 Node をバックエンドの PATH に追加します。バックエンド単体を実行する場合は互換性のある `node` が PATH に必要です。Magpie サービスや実行時の npm インストールは不要です。

以上は Linux で検証済みです。macOS には `setsid` がないため、停止時はプロセスツリーをたどる方式にフォールバックします。この経路は実装済みですが macOS 上では未検証です。

オプション: `--rebuild`、`--reset`（ローカルデータベースを破棄）、`--backend-port N`、`--console-port N`、`restart`。

## バックエンド環境変数

| 変数 | デフォルト | 説明 |
| --- | --- | --- |
| `TOKENHUB_ENV` | `prod` | ランタイム環境名 |
| `TOKENHUB_HTTP_ADDR` | `:8080` | バックエンド待受アドレス |
| `TOKENHUB_PUBLIC_BASE_URL` | `http://localhost:8080` | ユーザーに表示するバックエンド URL |
| `TOKENHUB_RELEASE_REPOSITORY` | `astaxie/TokenHub` | バージョン確認に使用する信頼済み公開 GitHub リポジトリ。形式は `owner/repository` |
| `TOKENHUB_DEPLOYMENT_TYPE` | ビルド時の値 | バイナリに埋め込まれたデプロイ種別を上書きします: `source`、`container`、`native`。Compose ファイルは `container` を設定します |
| `TOKENHUB_MANAGED_UPDATES` | `false` | コンテナデプロイでオンライン更新とロールバックを許可します。ネイティブデプロイでは常に許可されます |
| `TOKENHUB_INSTALL_ROOT` | `/opt/tokenhub` | 管理対象 Release のオンライン更新とロールバックで使用するインストールルート |
| `TOKENHUB_TRUSTED_PROXY_CIDRS` | 空 | `X-Forwarded-For`、`X-Forwarded-Host`、`X-Forwarded-Proto` を提供できるプロキシ IP または CIDR（カンマ区切り）。信頼済みプロキシはクライアント値を転送せず、これらのヘッダーを上書きする必要があります |
| `TOKENHUB_PROVIDER_UPSTREAM_ACCESS_MODE` | `strict` | `strict` は CIDR リストが空のとき RFC1918/ULA リテラルを許可します。ループバックには引き続き `TOKENHUB_PROVIDER_UPSTREAM_ALLOW_LOOPBACK` が必要です。`auto` を設定すると、管理者が設定した内部 DNS 名を許可します。不明な値は厳格モードとして扱います |
| `TOKENHUB_PROVIDER_UPSTREAM_PROXY_LOCAL` | `false` | ローカル上流は既定で選択済みプロキシを迂回します。`true` でローカル対象にも選択済みポリシーを適用しますが、環境継承モードは引き続き `NO_PROXY` に従います。強制する場合は統一プロキシも選択してください |
| `TOKENHUB_PROVIDER_UPSTREAM_ALLOWED_CIDRS` | 空 | 任意の制限用プライベート CIDR リスト。空のリストはどちらのモードでも RFC1918/ULA リテラルを許可します。auto ではこれらの範囲が内部 DNS 結果にも適用されます。非空ならプライベートリテラルを制限し、auto では内部 DNS 結果も制限します。無効な非空設定で制限が解除されることはなく、特殊な危険アドレスは許可できません |
| `TOKENHUB_PROVIDER_UPSTREAM_NAT64_PREFIX` | 空 | 埋め込まれた IPv4 宛先を分類するための任意の RFC 6052 DNS64/NAT64 プレフィックス。32、40、48、56、64、96 ビット長をサポートします。`64:ff9b:1::/48` などのネットワーク固有プレフィックスを使用する場合に設定します。標準の `64:ff9b::/96` は設定不要です |
| `TOKENHUB_PROVIDER_UPSTREAM_ALLOW_LOOPBACK` | `false` | strict または非空のプライベートリストで有効です。その場合 `true` で localhost/127.0.0.1/::1 を許可します。auto かつリストが空ならこの値にかかわらずループバックを許可します |
| `HTTP_PROXY` / `HTTPS_PROXY` | 空 | すべての HTTP Provider チャネルが使用する標準の送信 forward proxy。プロキシ選択は運用者が管理し、プロキシを使用しないリクエストには TokenHub の DNS/IP 送信先検証が引き続き適用されます |
| `NO_PROXY` | 空 | 標準のカンマ区切りプロキシ除外リスト。一致した Provider リクエストは保護された直接接続経路を使用します |
| `TOKENHUB_CORS_ALLOWED_ORIGINS` | 公開 URL | バックエンドを呼び出せる正確なブラウザー Origin（カンマ区切り）。設定時は同じ一覧が OAuth コンソールの戻り先 Origin の完全一致 allowlist にもなります。各値には scheme、host、任意の port だけを含め、path は含めません |
| `TOKENHUB_ADMIN_TOKEN` | `change-me-tokenhub-admin-token` | 任意の Admin API 静的 Token。既知のプレースホルダーは無効化を意味します |
| `TOKENHUB_BOOTSTRAP_ADMIN_PASSWORD` | `change-me-tokenhub-admin-password` | 任意の初期 `admin` パスワード。既知のプレースホルダーは初回起動時のランダム生成を意味します |
| `TOKENHUB_SECRET_KEY` | `change-me-tokenhub-secret-key` | 安定した暗号化ルートキー。新規のファイル型 SQLite データベースでのみ自動生成できます |
| `TOKENHUB_DATABASE_URL` | `sqlite:///app/data/tokenhub.db` | コンテナ内 SQLite データベースパス |
| `TOKENHUB_DB_HOST` | 空 | PostgreSQL ホスト。設定すると `TOKENHUB_DATABASE_URL` ではなく `TOKENHUB_DB_*` の各フィールドから DSN を組み立てるため、パスワードに `#`、`?`、`/`、`%` が含まれる場合の URL エンコードを回避できます。両方設定した場合は `TOKENHUB_DATABASE_URL` が優先されます |
| `TOKENHUB_DB_PORT` | `5432` | PostgreSQL ポート。`TOKENHUB_DB_HOST` を設定した場合にのみ使用されます |
| `TOKENHUB_DB_USER` | 空 | PostgreSQL ユーザー。`TOKENHUB_DB_HOST` を設定した場合にのみ使用されます |
| `TOKENHUB_DB_PASSWORD` | 空 | PostgreSQL パスワード。`TOKENHUB_DB_HOST` を設定した場合にのみ使用されます |
| `TOKENHUB_DB_NAME` | 空 | PostgreSQL データベース名。`TOKENHUB_DB_HOST` を設定した場合にのみ使用されます |
| `TOKENHUB_DB_SSLMODE` | `disable` | PostgreSQL sslmode。`TOKENHUB_DB_HOST` を設定した場合にのみ使用されます |
| `TOKENHUB_SQLITE_BACKUP_DIR` | `/app/data/backups` | バックアップ出力ディレクトリ |
| `TOKENHUB_MODEL_CATALOG_FILE` | `/opt/tokenhub/current/catalog/model-catalog.yaml` | 管理対象デプロイの標準モデルカタログファイル |
| `TOKENHUB_PROVIDER_CATALOG_FILE` | `/opt/tokenhub/current/catalog/provider-catalog.json` | 管理対象デプロイの Provider テンプレートと候補モデルのカタログファイル |
| `TOKENHUB_PROVIDER_CATALOG_UPSTREAM_URL` | `https://raw.githubusercontent.com/ThinkInAIXYZ/PublicProviderConf/dev/dist/all.json` | 明示的同期と毎日のバックグラウンド更新で使う公開カタログ。空にすると同梱カタログのみを使用 |
| `TOKENHUB_PROVIDER_CATALOG_SYNC_INTERVAL_SECONDS` | `86400` | 定期公開カタログ同期の間隔（秒）。`0` でスケジューラーを無効化 |
| `TOKENHUB_PLUGIN_DIR` | `/app/plugins` | 起動時にスキャンされ、プラグインのライフサイクル操作後にホットリロードされる永続的なパッケージディレクトリ。複数インスタンス構成では全レプリカで同じプラグインバージョンを調整する必要があります |
| `TOKENHUB_PLUGIN_MARKETPLACE_URL` | 空 | 管理画面がプラグイン一覧を閲覧するための HTTPS プラグイン市場インデックス URL（オンライン索引は検証まで探索専用） |
| `TOKENHUB_SEED_DEMO` | `false` | デモデータを投入するか |
| `TOKENHUB_RESOURCE_FAILURE_THRESHOLD` | `3` | Provider リソースをクールダウンするまでの失敗しきい値 |
| `TOKENHUB_RESOURCE_KEY_FAILURE_THRESHOLD` | `3` | 同じ API キーが同じリソースでクールダウンに入るまでの連続失敗回数。マイグレーション 22 の適用後にロールバックするには、スキーマバージョン 22 を認識するブリッジリリースが必要です。 |
| `TOKENHUB_RESOURCE_DISTINCT_KEY_THRESHOLD` | `2` | リソースの連続失敗中に失敗した異なる API キーの最小数。単一キーの環境で全体のクールダウン通知が必要な場合は `1` に設定します。 |
| `TOKENHUB_RESOURCE_COOLDOWN_SECONDS` | `300` | クールダウンした Provider リソースがハーフオープン再試行を得るまでの基本待機秒数 |
| `TOKENHUB_RESOURCE_COOLDOWN_MAX_SECONDS` | `3600` | 復旧失敗が続く場合の指数バックオフの上限秒数 |
| `TOKENHUB_METRICS_ENABLED` | `false` | Prometheus メトリクスを収集し `GET /metrics` を提供 |
| `TOKENHUB_METRICS_TOKEN` | 空 | `/metrics` の Bearer トークン。空の場合は管理者トークンにフォールバック |
| `TOKENHUB_METRICS_PROJECT_LABEL` | `false` | ゲートウェイメトリクスに `project_id` を追加。プロジェクト数だけ系列数が増加 |
| `TOKENHUB_TRACING_ENABLED` | `false` | ゲートウェイ呼び出しごとに 1 本の OpenTelemetry トレースを OTLP/HTTP でエクスポート |
| `TOKENHUB_TRACING_ENDPOINT` | 空 | シグナル固有の OTLP traces URL。そのまま使用。Langfuse は `<host>/api/public/otel/v1/traces` |
| `TOKENHUB_TRACING_HEADERS` | 空 | カンマ区切りの `name=value` エクスポートヘッダー。資格情報を含む |
| `TOKENHUB_TRACING_CAPTURE_PAYLOADS` | `false` | プロンプト・レスポンス・上流エラー本文をエクスポートする span に含める |
| `TOKENHUB_TRACING_SAMPLE_RATIO` | `1` | エクスポートする割合。0 から 1 |
| `TOKENHUB_TRACING_TIMEOUT_SECONDS` | `10` | 1 回のエクスポート試行の時間上限 |
| `TOKENHUB_TRACING_QUEUE_SIZE` | `2048` | span 化を待つ完了イベント数。満杯時はリクエストを遅らせずトレースを破棄 |
| `TOKENHUB_UPSTREAM_NON_STREAM_TIMEOUT_SECONDS` | `120` | 非ストリーミングの上流リクエスト 1 件あたりの全体タイムアウト |
| `TOKENHUB_UPSTREAM_STREAM_IDLE_TIMEOUT_SECONDS` | `300` | ストリーミング呼び出しに全体タイムアウトはありません。この値はレスポンスヘッダーの待機時間と、その後ストリームが無音でいられる時間を制限します。1 バイト受信するたびに計測し直します |
| `TOKENHUB_MAX_JSON_REQUEST_BYTES` | `8388608`（8 MiB） | `/v1` エンドポイントの JSON リクエストボディ上限。生のバイト数または二進接尾辞（`8m`、`8mib`、`512k`）を指定できます。512 MiB を超える値は上限に丸められます |
| `TOKENHUB_MAX_MULTIMODAL_REQUEST_BYTES` | `33554432`（32 MiB） | マルチモーダルのチャットエンドポイント（`/v1/chat/completions`、`/v1/responses`、`/v1/messages`、playground）向けの上限。`/v1/responses` は 128 MiB、またはこの値の大きい方まで読み、512 MiB を超えません。OpenAI と Azure のルートは、上流に保存済みの過去項目を除いた後もこの値を超える転送本文を拒否します。ChatGPT サブスクリプションと Codex サブスクリプションのルートは、それらの API が `store: true` を拒否するため、完全な記録をこの読み取りサイズまで転送します。フェイルオーバー先にそれ以外のプロバイダーが含まれる場合は、この値のままです。リバースプロキシの `client_max_body_size` は少なくともその読み取りサイズにしてください。同梱 nginx は `TOKENHUB_NGINX_CLIENT_MAX_BODY_SIZE` を上げるまで `32m` のままです |
| `TOKENHUB_MAX_REQUEST_INPUT_TOKENS` | `0` | `/v1/chat/completions`、`/v1/responses`（バックグラウンドジョブを含む）、`/v1/responses/compact` が対象です。幅広文字と全角文字は各 1 トークン、その他は 4 文字で 1 トークン（端数切り上げ）とし、単語数を下限とします。指示、ツール、スキーマを含み、埋め込みメディアと出力枠を除きます。上限を超えるとルーティング前に HTTP 400 `input_tokens_exceeded` を返します。プロバイダーの計数との一致は保証せず、モデルのコンテキスト長も検証しません。`0` に設定してバックエンドを再起動すると無効になります。 |
| `TOKENHUB_NGINX_CLIENT_MAX_BODY_SIZE` | `32m` | 同梱のマルチインスタンス nginx ロードバランサーのみが読み取ります。バックエンドのバイト形式ではなく nginx のサイズ構文（`32m`、`512k`）を使用します。`/v1/responses` の読み取りサイズ以上にしてください（既定は 128 MiB、`TOKENHUB_MAX_MULTIMODAL_REQUEST_BYTES` の方が大きいときはその値）。既定の `32m` は、それより大きい本文が TokenHub に届く前に拒否します |
| `TOKENHUB_AUDIT_PAYLOAD_SCAN_KB` | `256` | 監査スナップショットのパスがレンダリングとマスキングを行うリクエスト本文の上限（KiB）。超えた本文は `{"omitted":"payload_exceeds_audit_limit","scan_kb":256,"adjust":"TOKENHUB_AUDIT_PAYLOAD_SCAN_KB"}` として記録されます。既定値はコーディングエージェントのリクエストをカバーします（ツール定義と履歴は通常 64 KiB を超えます）。より大きなマルチモーダル本文はさらに引き上げてください。上限は 4096 です。  この機能を含むリリースを導入した後、前のリリースへロールバックするには、スキーマバージョン 21 を認識するそのリリースのブリッジリリースが必要です。バイナリを直接戻すと `unknown_applied_version (version 21)` で起動が拒否され、管理ロールバックの事前チェックはデータベース状態を incompatible と報告します。|
| `TOKENHUB_AUDIT_PAYLOAD_MAX_KB` | `64` | リクエスト/レスポンスのスナップショット列にインラインで保持するプレビューサイズ（KiB）。プレビューを超えるスナップショットは内容アドレス方式のチャンクとして一度だけ保存され、詳細を開いたときに再構築されます。行サイズだけが制約され、再生機能は失われません。`TOKENHUB_AUDIT_PAYLOAD_SCAN_KB` より大きい値はその値に丸められます |
| `TOKENHUB_IN_FLIGHT_LEASE_TTL_SECONDS` | `300` | クラスター全体の同時実行リースの期限と更新間隔の基準 |
| `TOKENHUB_CLUSTER_LOCK_TTL_SECONDS` | `180` | クラスター調整ロックの期限と更新間隔の基準 |
| `TOKENHUB_BILLING_REDIS_URL` | 空 | 高同時実行の課金 admission 用の任意 Redis URL。設定すると、分単位 RPM/TPM 予約と API Key/ユーザー同時実行リースを Redis が処理し、データベースは永続的な課金台帳として残ります |
| `TOKENHUB_GRACEFUL_SHUTDOWN_SECONDS` | `150` | 停止時に処理中リクエストを待機する最大秒数 |
| `TOKENHUB_STOP_GRACE_PERIOD` | `180s` | Docker がバックエンドを強制停止するまでの Compose 猶予時間 |
| `TOKENHUB_CACHE_AFFINITY_ENABLED` | `false` | Chat Completions、Anthropic Messages、Responses で同一セッションを同一の上流アカウントに固定し、上流の prompt cache が継続的にヒットするようにします。ルーティング挙動を変えるため既定では無効 |
| `TOKENHUB_CACHE_AFFINITY_MODELS` | 空 | 段階的ロールアウト用のモデル許可リスト（カンマ区切り）。空の場合は全モデルが対象 |
| `TOKENHUB_CACHE_AFFINITY_ALLOW_USER_SCOPE` | `false` | Chat/Responses の `user` と Anthropic の `metadata.user_id` もアフィニティキーとして受け入れるか。同一ユーザーの並行セッションが同じ値を共有し単一アカウントに集中するため既定では無効 |
| `TOKENHUB_GUARDRAIL_MODEL_URL` | 空 | 専用 Qwen3Guard サービスの完全な OpenAI-compatible chat-completions URL。呼び出し前にローカルの `mask` ルールで一致した値を `[REDACTED]` に置き換え、一致しなかった検査対象テキストはそのサービスへ送信する。空の場合はモデルを呼び出さず、各ポリシーの利用不可時設定を適用 |
| `TOKENHUB_GUARDRAIL_MODEL_API_KEY` | 空 | 専用ガードレールモデルサービス用の任意 Bearer 資格情報 |
| `TOKENHUB_GUARDRAIL_MODEL_NAME` | `Qwen/Qwen3Guard-Gen-0.6B` | ガードレールサービスへ送信するモデル識別子 |
| `TOKENHUB_GUARDRAIL_MODEL_TIMEOUT_SECONDS` | `10` | 1 回のガードレールモデル分類の制限時間 |
| `TOKENHUB_IMAGE_STORAGE_DIR` | `data/images` | 生成された画像アセットを保存するディレクトリ |
| `TOKENHUB_IMAGE_WORKER_CONCURRENCY` | `2` | 画像生成キューを処理するワーカー数 |
| `TOKENHUB_IMAGE_QUEUE_CAPACITY` | `64` | キューで待機できる画像ジョブの上限 |
| `TOKENHUB_IMAGE_JOB_TIMEOUT_SECONDS` | `300` | 単一の画像生成ジョブのタイムアウト。超過すると失敗として扱われます |
| `TOKENHUB_IMAGE_CAPABILITY_RETRY_SECONDS` | `86400` | 画像生成非対応と記録されたプロバイダーリソースを再検査するまでの待機時間 |
| `TOKENHUB_RESPONSE_WORKER_CONCURRENCY` | `2` | 永続化されたバックグラウンド Responses ジョブを取得する Worker 数 |
| `TOKENHUB_RESPONSE_POLL_INTERVAL_MILLIS` | `250` | バックグラウンド Responses ジョブとキャンセル状態を確認するデータベースのポーリング間隔 |
| `TOKENHUB_RESPONSE_JOB_TIMEOUT_SECONDS` | `300` | 1 件のバックグラウンド Responses ジョブの実行タイムアウト |
| `TOKENHUB_RESPONSE_LEASE_TTL_SECONDS` | `30` | 複数レプリカ間でバックグラウンド Responses Worker を保護するリース期間 |
| `TOKENHUB_RESPONSE_RESULT_TTL_SECONDS` | `3600` | 完了後に暗号化されたリクエストと結果 payload を保持する期間 |
| `TOKENHUB_RESPONSE_MAX_QUEUED_JOBS` | `1000` | 1 つのデプロイで受け付ける待機中および実行中のバックグラウンド Responses ジョブの上限 |
| `TOKENHUB_API` | 空 | `tokenhub-migrate` CLI が対象とする Admin API の URL。この CLI のみが読み取り、バックエンドサーバーは読み取りません。`--to` で上書きされます |

Compose で任意の Redis 課金コンポーネントを実行する場合は、通常のコマンドに overlay ファイルを追加します。

```bash
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.yml \
  -f deploy/docker-compose.redis.yml up -d --remove-orphans
```

### ローカルおよび内部モデルサービス

管理者はアクセスモードを変えずに `http://192.168.1.10:8000/v1` のような HTTP プライベートリテラルを入力できます。`auto` を設定すると、追加の CIDR 設定なしでループバックと内部 DNS 名も許可され、`http://127.0.0.1:8000/v1`、`host.docker.internal`、Docker サービス名、企業の内部 DNS 名を入力できます。アドレスはバックエンドから到達可能である必要があります。コンテナーのループバックはコンテナー自身を指します。TokenHub が DNS レコード、Docker ネットワーク接続、ホスト別名を自動作成することはありません。

保存時は URL 構文とリテラルアドレスを検証し、DNS 問い合わせは行いません。オフラインのサービスも設定でき、ストレージ操作をブロックしません。送信前に HTTP ホスト名が許可済みローカルアドレスだけへ解決される必要があります。公開アドレスや公開／内部の混合結果は認証情報と本文の送信前に拒否します。直接接続は再度名前解決せず検証済みアドレスを使い、プロキシは元の Host と TLS サーバー名を維持します。metadata、link-local、multicast など危険な特殊用途アドレスは引き続き拒否します。同じスキームと authority へのリダイレクトは内部サービスでも許可し、クロスオリジンのリダイレクトは拒否します。

HTTP ホスト名をプロキシ経由で接続する場合、検証済み IP への CONNECT を使用し、トンネル内で元の Host を維持します。プロキシはモデルサービスのポートへの CONNECT を許可する必要があります。拒否時に直接接続へフォールバックしません。

strict モードが既定値です。RFC1918/ULA リテラルは許可され、localhost には引き続き `TOKENHUB_PROVIDER_UPSTREAM_ALLOW_LOOPBACK` が必要です。内部 DNS 名を許可するには、運用者が `TOKENHUB_PROVIDER_UPSTREAM_ACCESS_MODE=auto` を設定する必要があります。どちらのモードでも非空のプライベートリストは制限を維持し、すべてのプライベートリテラルを拒否する場合も同様です。ローカル通信も選択済みプロキシに従わせる場合は、別途 `TOKENHUB_PROVIDER_UPSTREAM_PROXY_LOCAL=true` を指定します。これらの設定にはバックエンドの再起動またはコンテナーの再作成が必要です。

再起動せずに **システム設定 → 基本設定 → Provider エグレスモード** で送信経路を変更できます。アップグレード時の既定値である「環境変数のプロキシを継承」は、プロセス起動時に取得した `HTTP_PROXY`、`HTTPS_PROXY`、`NO_PROXY` を使用します。「直接接続」はこれらを無視し、「統一プロキシを使用」は 1 つの HTTP または HTTPS forward proxy を推論、ストリーミング、画像、モデル検出、Provider catalog 更新、Quota、Provider 資格情報更新を含むすべての Provider 上流チャネルに適用します。ID ログイン、通知、Tracing、バージョン更新には適用されません。

統一プロキシは任意の Basic 認証に対応し、パスワードは暗号化して保存され、API とコンソールではマスクされます。プロキシ設定の保存時はその構文だけを検証します。**プロキシ接続をテスト** は現在の未保存フォームと既存 Provider を使い、Provider 資格情報やモデルリクエストを送信せず、プロキシ TCP/TLS、認証、CONNECT、システム CA による対象 TLS だけを検証します。どのプロキシモードでも Provider と Provider Resource の Base URL には従来の保存時スキームおよびリテラルアドレス検証が適用されます。metadata など常に拒否される対象は引き続き拒否され、ローカル対象は上記の auto/strict ポリシーに従います。プロキシ経由の各リクエストの前に、TokenHub は元の Provider ホスト名をローカルで解決し、設定済みのローカルアドレスおよび特殊用途アドレスのポリシーを適用します。そのうえで元の HTTP Host と TLS サーバー名を維持したまま、プロキシリクエストまたは CONNECT トンネルを検証済み IP に固定します。直接接続と `NO_PROXY` に一致するリクエストも、保護されたダイヤル経路で同じアドレスポリシーを適用します。プロキシ設定、認証、接続、タイムアウト、HTTPS CONNECT の失敗はプラットフォームの送信障害として扱われ、Provider リソースへのペナルティやルート failover は発生しません。平文 HTTP プロキシリクエストの場合、HTTP エラー応答はプロキシまたは Provider のどちらから返される可能性があるため、通常の上流エラー処理を維持します。レプリカは共有設定を 5 秒以内に再読み込みし、データベースの一時的な読み取り失敗時は直前の有効設定を保持します。

バックエンドが Fake-IP DNS を使用する場合は、**システム設定 → 基本設定 → Synthetic DNS / Fake-IP 範囲** に実際のプールを設定します。この独立した例外は既定で無効で、DNS 結果だけに適用され、Provider の IP リテラルには適用されません。`198.18.0.0/15` はベンチマーク用であり、すべてのプロキシが使用する Fake-IP 専用範囲ではありません。プライベート synthetic プールには別途明示的な信頼設定が必要です。有効な synthetic プールに一致するホスト名は、その IP が RFC1918/ULA でも HTTPS が必須で、ローカル通信の自動プロキシ迂回を受けません。実際のローカルサービスは上記の auto/strict ポリシーに独立して従います。Synthetic 例外で loopback、link-local、metadata、multicast、保護された NAT64 対象を許可することはできません。

モデルカタログの接続失敗は、DNS アドレスの拒否（`provider_models_address_blocked`）、名前解決の失敗（`provider_models_dns_failed`）、タイムアウト（`provider_models_timeout`）、TLS 証明書検証の失敗（`provider_models_tls_failed`）を区別します。Fake-IP の解決結果が拒否された場合は、実際のプロキシアドレスプールを確認してから既存の例外を設定してください。エラー応答は固定メッセージを使用し、生の通信エラーや認証情報を公開しません。 アドレス拒否エラーは `error.details.blocked_ips` に正規化された拒否 IP を含め、プレイグラウンドの失敗イベントは `error_details.blocked_ips` に同じ情報を含めます。コンソールには拒否アドレスと設定場所が表示されます。設定前に実際のプロキシプールを確認してください。拒否アドレスが自動的に信頼されることはありません。

## フロントエンド環境変数

| 変数 | デフォルト | 説明 |
| --- | --- | --- |
| `TOKENHUB_API_BASE_URL` | `http://localhost:8080` | フロントエンドサーバーが実行時に読み取るバックエンド Admin API URL |
| `NEXT_PUBLIC_API_BASE_URL` | 空 | 非推奨の互換フォールバック。`TOKENHUB_API_BASE_URL` へ移行してください |

## データとバックアップ

SQLite は、プロジェクト、Key、Provider、ルート、ユーザー、リクエストログ、利用量、アラート、承認、セッション、バックアップ記録の永続化元です。

ワンコマンド compose デプロイでは次を使用します。

- コンテナ内データベースパス: `/app/data/tokenhub.db`
- コンテナ内バックアップパス: `/app/data/backups`
- Docker volume 名: `tokenhub-data`

本番環境の推奨:

- SQLite データベースを永続ディスクに保存します。
- バックアップをアプリケーションコンテナ外に保存します。
- 保持ポリシーに従って古いバックアップを削除します。
- Provider 認証情報と Admin Token はシークレット管理または保護された環境変数で扱います。

### SQLite の遅延とメモリ圧迫の診断

WAL モードのファイル型 SQLite は、書き込み用の主接続 1 本、設定・認証/セッション検証・ルーティング読み取り用の query-only 接続 2 本、分析用の独立した query-only 接続 1 本を使用します。主接続の DSN が `cache=shared` を指定していても、ファイル型 WAL の読み取りプールは SQLite のプライベートキャッシュを使用し、共有キャッシュのテーブルロックを回避します。利用量集計が重要な読み取り用プールを占有せず、WAL 書き込みと並行して読み取れます。これは接続数を制限したプールであり、1 秒未満の応答を保証するものではありません。ログインセッションの作成、クォータ/会計、監査の永続化には引き続き永続的な書き込みが必要で、すべてのプールが同じディスクを共有します。プライベートなメモリ内 SQLite は唯一の主接続を分析と共有し、名前付き共有メモリデータベースは独立した分析プールを維持します。`vfs=memdb` では、`file:local?vfs=memdb` はプライベート、`file:/shared?vfs=memdb` は名前付き共有データベースとなり、どちらも WAL を使用しません。PostgreSQL は既存のプール設定を使用します。

管理者向けデータベース状態応答は、`primary`、`read`、`analytics` の `pools` 統計として `max_open_connections`、`open_connections`、`in_use`、`idle`、`wait_count`、累積 `wait_duration_ms` を返します。`sqlite_files` はファイルのメタデータから `database_bytes`、`wal_bytes`、`shm_bytes` を返し、チェックポイントを実行しません。database ping の失敗ログは `pool=<name>` で対象プールを示します。

日次利用量と UTC 時系列は、履歴レコード全体を Go に読み込まず、インデックスを使った対象期間の SQL 集計を行います。内訳の各ディメンションは同じデータベーススナップショットを共有し、リクエストの記録中も合計の整合性を保ちます。利用量リクエストの 10 秒の期限には、メタデータ読み込みとデータベースクエリが含まれます。オンラインバックフィル完了後、概要サマリーと期間指定のない内訳は通常、過去の投影を読み取ります。独立した `/api/admin/usage/summary` は従来の全履歴 SQL 集計を維持し、期間レポートと時系列は期間限定の SQL クエリを維持します。SQLite の数値安全フォールバックも元の履歴を読み取ります。すべての負荷で 1 秒未満の応答を保証するものではありません。投影、キャッシュ、更新の詳細は[管理概要とアラート履歴](development/admin-overview.md)を参照してください。追加型のスキーママイグレーションで利用量の複合インデックスを作成します。既存の大きなデータベースでは、インデックス作成時に既存行を読み取るため、アップグレード後の初回起動に向けて移行時間を設け、十分なディスク空き容量と I/O 処理能力を確保してください。

ホストが応答する場合は、再起動前にタイムスタンプを記録し、同じ時間帯の情報を比較します。

- `docker stats --no-stream tokenhub-backend`、上記の項目を限定した `docker inspect`、ホストの利用可能メモリ、ディスク使用率と遅延を記録します。Linux では `vmstat 1 10` と `iostat -xz 1 10` で CPU 負荷、ページング、I/O wait を区別できます。Docker の OOM フラグだけでなく、カーネルの OOM イベントと cgroup `memory.events` も確認します。高い RSS や 502 だけでは OOM kill を証明できません。
- `/livez` と `/readyz`（または互換の `/healthz`）を比較します。liveness が応答して readiness が失敗する場合、データベースやスキーマの準備状態に問題がある可能性があります。database ping の診断ログを保存します。`in_use` と `idle` はプールの状態、`wait_count` と `wait_duration` はプールが開かれてからの累積値です。一定期間の増分を比較してください。`wait_duration` は単一リクエストの遅延ではなく、ping のタイムアウトだけでは接続待ちとストレージの遅さを区別できません。
- 保護された Prometheus メトリクスを既に有効にしている場合、`go_memstats_heap_alloc_bytes`、`process_resident_memory_bytes`、コンテナメモリを比較します。SQLite/cgo、フロントエンド、ファイルキャッシュは Go ヒープとは独立して増加します。リクエスト同時実行数、サイズ、利用量クエリの期間、データベース/WAL サイズ、ディスク空き容量も記録します。障害報告に資格情報やペイロード本文を含めないでください。

保存するリクエストとレスポンスの監査スナップショットは、切り詰めマーカーを含めて各 8 KiB に制限し、UTF-8 境界とマスキングを維持します。特に大きい、または複雑なペイロードは、全体のシリアライズ/マスキング用コピーを作成する前に省略し、省略マーカーと切り詰めフラグを残します。Trace のペイロード取得も同じ制限済みスナップショットを使用します。これはリクエストごとの監査負荷を減らしますが、既存の大きなスナップショットを削除せず、データベース全体のサイズも制限しません。ゲートウェイ設定でリクエストペイロードの保持期間を設定し、データベースの増大を別途監視してください。

WAL の保守前には SQLite のバックアップ API または TokenHub のバックアップ機能を使用します。稼働中の `.db` ファイルだけのコピーでは、WAL にコミット済みのデータを失う可能性があります。長時間の読み取りや継続的な負荷でチェックポイントが完了しない場合があります。大きな WAL は診断材料であり、破損や単一原因の証明ではありません。`-wal` と `-shm` ファイルを手動で削除してはいけません。

保守時間を設け、リクエストを排出し、データベースを開く全プロセスを停止してから、永続ボリュームにアクセスできる SQLite CLI を使用します。対象データベースで `PRAGMA wal_checkpoint(TRUNCATE);` を実行し、busy/log/checkpointed の結果を確認します。busy は未完了を示すため、繰り返し強制せず、残る接続を調査してください。`VACUUM` は保持期間による削除後の、任意のオフライン領域回収です。データベースを書き直すため、排他的アクセスと十分な一時ディスク空き容量（最大でデータベースサイズの約 2 倍）が必要です。高負荷中の通常の対処として使わないでください。終了後にアプリケーションを再起動し、readiness と短い期間の利用量クエリを確認します。

## カタログファイル

公開される管理対象イメージとネイティブアーカイブには、対応するバージョンの `data/model-catalog.yaml` と `data/provider-catalog.json` が含まれます。これらは Release の残りのファイルとともに `/opt/tokenhub/current/catalog/` で有効化されるため、バックエンドプログラムと両方のカタログが常に同じバージョンになります。バックエンドの起動時は同梱されたローカル Provider カタログだけを読み込み、ネットワークに依存しません。管理者が Provider カタログを明示的に更新すると、`https://raw.githubusercontent.com/ThinkInAIXYZ/PublicProviderConf/dev/dist/all.json` から完全な `PublicProviderConf` カタログを取得します。レスポンスの取得に失敗した場合や内容が不完全な場合は、設定済みのローカル `provider-catalog.json` へフォールバックします。

カスタムモデルカタログを使用する場合は、マウントするファイルを明示します。

```bash
./deploy/install.sh --model-catalog /absolute/path/to/model-catalog.yaml
```

カスタムファイルはイメージ内の追跡対象モデルカタログを上書きするため、そのバージョンは `TOKENHUB_IMAGE_TAG` とは別に管理します。ファイルを更新した後、バックエンドコンテナを再起動するかシステム設定の同期操作を実行し、モデルカタログエラーなしで完了することを確認します。

設定済みカタログファイルを更新した後は、バックエンドを再起動するか、**システム設定 → 基本設定** で **モデル参照カタログを同期** を実行します。どちらも参照メタデータを同期し、カスタム外部モデルを保持しますが、モデルは公開しません。

`data/model-catalog.yaml` は追跡対象カタログの参照メタデータを提供します。ルートの許可リストではなく、モデルを公開するものでもありません。`data/provider-catalog.json` は Provider テンプレートと、Provider 設定時に選択できる上流モデルを提供します。選択項目の取り込みでは永続化された Provider モデルインベントリだけが作成されます。外部モデルと統一された顧客向け価格は Model Directory で個別に作成し、Routing Policies で取り込み済みの Provider モデルへマッピングします。`GET /v1/models` は有効かつ 1 つ以上の有効なルートを持つ外部モデルだけを返し、API Key のモデル許可リストが設定されている場合はさらに絞り込みます。`TOKENHUB_PLUGIN_DIR` は、バックエンド起動時にスキャンされる永続的なプラグインパッケージディレクトリを指します。Docker Compose デプロイではこのディレクトリは `tokenhub-plugins` volume で保持されるため、パッケージ状態はイメージ更新後も残ります。 コンテナのエントリーポイントは `TOKENHUB_PLUGIN_DIR` がルートディレクトリ以外の絶対パスであることを検証し、root 権限を落とす前にディレクトリを作成して実行ユーザー `node` に所有権を設定します。新しいボリュームでも同様です。`TOKENHUB_PLUGIN_MARKETPLACE_URL` は、管理画面でプラグイン一覧を閲覧するための HTTPS JSON インデックスを指せます。オンライン索引は分離署名と失効フィードを検証するまで探索専用で、オフラインミラーはインストール元として利用できます。起動時の読み込みと更新時のフォールバックにカスタム Provider カタログを使うには、同じ `providers` 構造を持つローカル JSON ファイルを `TOKENHUB_PROVIDER_CATALOG_FILE` に指定します。 管理画面の「プロバイダーカタログを同期」と毎日のスケジューラーは、`TOKENHUB_PROVIDER_CATALOG_UPSTREAM_URL` 経由で公開カタログを更新します。取得したスナップショットはローカルに保存され、24 時間のウィンドウ内でカタログ読み取りに再利用されるため、カタログの読み取りに上流の到達可能性は不要です。完全オフラインのデプロイでは `TOKENHUB_PROVIDER_CATALOG_UPSTREAM_URL` を空にし、同梱カタログのみを使用できます。

### Kronk への接続

TokenHub は外部の Kronk Model Server に接続するだけで、Kronk のインストール、GGUF ファイルのダウンロード、llama.cpp の組み込みは行いません。TokenHub コンテナ内の `127.0.0.1` は Docker ホストではなく、そのコンテナ自身を指します。Kronk をホストで実行する場合は、ホスト到達可能なプライベート IP または環境で利用可能な `host.docker.internal` を使用してください。別コンテナで実行する場合は、共有 Docker ネットワークと Kronk のサービス名を使用します。プライベートリテラルは既定の strict モードで利用できます。`host.docker.internal` などの DNS 名には `TOKENHUB_PROVIDER_UPSTREAM_ACCESS_MODE=auto` が必要です。ループバックは TokenHub と Kronk が同じネットワーク名前空間を共有する場合に使用し、strict モードでは `TOKENHUB_PROVIDER_UPSTREAM_ALLOW_LOOPBACK` が必要です。

Kronk は既定で平文 HTTP を待ち受けます。リモート配置では、信頼済みプライベートネットワークまたは TLS リバースプロキシを使用し、適切な Kronk authorization mode を有効にしてください。TokenHub は推論、モデル検出、liveness、readiness エンドポイントだけを使用し、モデルダウンロード、ディレクトリ、セキュリティ管理、debug、pprof、管理 UI の各エンドポイントはプロキシしません。

## リバースプロキシ

本番環境では HTTPS の背後に置き、次のように転送してください。

- 管理コンソールのトラフィックはフロントエンドサービスへ。
- `/api/*`、`/v1/*`、`/v1beta/*`、`/docs`、`/openapi.json`、`/openapi.yaml`、`/livez`、`/readyz`、`/healthz` はバックエンドサービスへ。

長いモデル応答に備えて、リクエストボディサイズとストリーミングタイムアウトを十分に設定してください。

Liveness には `/livez`、Readiness には `/readyz` を使用します。データベースが利用できない場合、またはデータベース進化状態がサービス提供可能でない場合（不完全なマイグレーション、台帳検証の失敗、未完了のブロッキングデータバックフィル）、`/readyz` と後方互換の `/healthz` は `503` を返します。保留中のオンラインデータバックフィルは準備状態に影響しません。

## 任意の Jev セマンティックルーティング

段階的な有効化、リクエスト範囲、テキスト送信、監査、ロールバックは [Jev セマンティックルーティング](semantic-routing.md) を参照してください。サーバー設定に加え、モデル単位で観察または有効モードを指定します。

| 変数 | 初期値 | 用途 |
| --- | --- | --- |
| `TOKENHUB_SEMANTIC_ROUTING_ENABLED` | `false` | 独立した Jev 判断クライアントを有効化。 |
| `TOKENHUB_SEMANTIC_ROUTING_PROJECTS` | 空 | テキスト送信を許可する正確なプロジェクト ID のカンマ区切り。空ならすべて拒否。 |
| `TOKENHUB_TYPESAFE_API_KEY` | 空 | サーバー専用の TypeSafe 認証情報。 |
| `TOKENHUB_TYPESAFE_MODEL` | `jev-1.13.0` | 具体的な評価モデルのバージョン。 |
| `TOKENHUB_TYPESAFE_BASE_URL` | `https://api.typesafe.ai/v1` | 判定 API のルート。評価器は `<base>/systemone` を呼び出します。デプロイが公開ホストへ到達できない場合は、内部の System One 互換分類サービスを指定できます。 |
| `TOKENHUB_SEMANTIC_ROUTING_TIMEOUT_MS` | `1000` | カタログ検索と評価のタイムアウト、1〜10000 ms。 |
