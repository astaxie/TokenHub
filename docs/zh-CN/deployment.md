# 部署

Language: [English](../deployment.md) | 简体中文 | [日本語](../ja/deployment.md)

TokenHub 面向私有化部署，由 Go 后端、Next.js 管理后台和 SQLite 持久化组成。

运行镜像仅复制一次已设置最终归属的 release bundle。容器 bundle 的 `bin/node` 使用指向 `/usr/local/bin/node` 的绝对链接，安装到 `/opt/tokenhub/releases/<version>` 后继续复用基础镜像的 Node。构建标识包含链接目标的 Node 内容，因此运行时升级也能在应用版本不变时激活新 bundle。前端 standalone、目录数据、插件权限和面板升级继续使用现有布局。

## 数据库选择

TokenHub 支持两种数据库后端：

下面的命令使用 Docker Compose。两种后端同样支持不使用 Docker 的方式，参见[原生 Release + systemd](#原生-release--systemd)。

### SQLite（默认）

**优点：**
- 零配置，无需单独的数据库服务
- 适合中小规模部署
- 备份简单（直接复制文件）

**适用场景：**
- 开发和测试环境
- 少于 1000 用户的部署
- 单机部署

**部署：**

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml up -d --remove-orphans
```

### 单实例 HTTP 反向代理

单个容器同时运行前后端时，可使用可选的 Nginx 覆盖配置，需要 Docker Compose 2.24.4 或更高版本。Nginx 接管前端宿主机端口，将 `/api`、`/v1`、`/v1beta`、文档和健康检查路径转发至 `tokenhub-backend:8080`，其余路径转发至 `tokenhub-backend:3000`。内部前端端口不再对外发布，后端宿主机端口保持可用。代理保留原始路径、查询参数、Cookie 和外部 Host 端口，不强制 HTTPS。访问日志不记录查询参数，避免泄露 OAuth code 和 state。

对于已有的 `http://192.168.66.56:4000` HTTP 部署，在 `deploy/.env` 中设置 `TOKENHUB_FRONTEND_PORT=4000` 和 `TOKENHUB_API_BASE_URL=http://192.168.66.56:4000`，并在 `TOKENHUB_CORS_ALLOWED_ORIGINS` 中保留 `http://192.168.66.56:4000`。GitLab 应用和 TokenHub 对应身份源均可继续使用回调地址 `http://192.168.66.56:4000/api/admin/auth/oauth/callback`，无需修改其他身份源。其他集成仍使用原有后端公共地址时，保留该地址。

```bash
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.yml -f deploy/docker-compose.nginx.yml config --quiet
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.yml -f deploy/docker-compose.nginx.yml up -d --no-build
```

后续更新仍需同时指定两个 Compose 文件。切换前备份现有 Compose 和环境文件，保留已有数据卷及外部数据库网络；重建容器会丢失手动附加的网络。不要将前端再代理到已由 Nginx 接管的宿主机端口，以免循环转发。该覆盖配置仅适用于单容器部署，不适用于下文前后端分离的多实例方案。如需信任转发头，仅信任实际代理地址或独立入口网络，不要信任所有客户端网段。

部署后，`/` 应显示控制台，`/healthz` 应返回后端健康状态，未携带有效 state 的 `/api/admin/auth/oauth/callback` 应返回后端的 `400 invalid_oauth_state`，而非 Next.js 404。重新发起 GitLab 登录验证真实回调，不要复用旧授权码和 state。该内网部署支持 HTTP，但凭据和会话在网络上传输时不会加密。

### PostgreSQL（推荐用于生产）

**优点：**
- 企业级数据库，适合高并发场景
- 更好的事务支持和数据完整性
- 支持复制和高可用

**适用场景：**
- 生产环境
- 超过 1000 用户的部署
- 高可用需求

**部署：**

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.postgres.yml up -d --remove-orphans
```

PostgreSQL 的详细配置见 [PostgreSQL 设置指南](../postgresql-setup.md)。

### 使用远端 PostgreSQL 的多实例部署

默认安装使用 SQLite 启动一个前端实例和一个后端实例。需要横向扩容且数据库由 Compose 项目之外的平台托管时，使用 `deploy/docker-compose.remote-postgres.yml`。该配置在可扩容的前后端服务前提供 Nginx 网关，并且不会启动本地数据库。

```mermaid
flowchart TB
    clients["客户端<br/>管理后台 · OpenAI SDK"] --> nginx["Nginx 网关<br/>负载均衡 · 健康检查"]
    nginx --> frontend["前端副本 × N"]
    frontend --> backend["后端副本 × N"]
    backend <--> providers["模型 Provider"]

    local["data/model-catalog.yaml<br/>候选模型元数据"] -->|"启动时解析并写入候选模板<br/>集群租约串行化各副本"| backend
    providerCatalog["data/provider-catalog.json<br/>受版本控制的 Provider 模板与候选模型"] -->|"管理员新建或刷新 Provider"| backend
    backend <-->|"模型 · 路由 · Provider 目录快照<br/>共享状态 · 数据库锁"| postgres[("共享 PostgreSQL")]

    backend -->|"创建 Provider"| rule["路由创建规则<br/>显式开启候选模型 → 写入 Model → Route<br/>自动候选模型 ∩ 本地 Model → Route"]
    local -.-> rule
    providerCatalog -.-> rule
    rule -->|"创建匹配的 Route"| postgres
```

多实例模式下：

- Nginx 将管理后台、API 和健康检查流量负载均衡到健康副本。
- Nginx 会把 `/docs`、`/openapi.json` 和 `/openapi.yaml` 转发到后端，因此自托管的公开网关 API 参考与模型 API 使用同一个公开 origin。
- 后端副本将持久化配置、OAuth 会话、配额计数、审计数据、集群锁和请求并发租约统一存储在 PostgreSQL 中。
- 租约过期和归属判断使用 PostgreSQL 时钟，避免不同宿主机的时钟偏差导致租约被提前接管；失去租约后，心跳会取消对应任务或请求。
- 每个后端启动时都会同步当前配置目录中的候选模型元数据，并通过集群租约串行执行幂等同步。
- Provider 模板和候选模型从仓库中受版本控制的本地目录读取，运行时不依赖远端目录服务。
- 后端会将本地 Provider 目录快照持久化到 PostgreSQL，使各副本使用同一目录；本地文件缺失时则回退至已写入数据库的内置模板。
- 数据库协调故障只释放 Provider 容量，不会把健康的模型 Provider 错误计为失败。

在 `deploy/.env` 中配置远端 `TOKENHUB_DATABASE_URL`、公网网关地址、生产密钥、可信代理 CIDR，以及所需的 `TOKENHUB_BACKEND_REPLICAS` 和 `TOKENHUB_FRONTEND_REPLICAS` 后运行：

```bash
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.remote-postgres.yml up -d
```

所有实例必须使用相同的 `TOKENHUB_SECRET_KEY`。`TOKENHUB_DB_MAX_OPEN_CONNS` 是单实例连接数，需要确保所有实例的连接池总和低于 PostgreSQL 限制。不得让多个后端实例共享 SQLite 文件。

使用 `./deploy/test-multi-instance.sh` 运行真实的双实例 PostgreSQL E2E 测试。

## 原生 Release + systemd

单机 Linux 使用 systemd 时，可以选择原生 Release 安装方式。原生安装包支持 `linux/amd64` 和 `linux/arm64`，其中包含 Go 后端、独立运行的 Next.js 管理后台和匹配的 Node.js 运行时。

下载安装脚本并检查内容，然后安装最新稳定版：

```bash
curl -fsSL https://raw.githubusercontent.com/astaxie/TokenHub/main/deploy/native/install.sh \
  -o /tmp/tokenhub-install.sh
sudo bash /tmp/tokenhub-install.sh install
```

未设置 `TOKENHUB_PUBLIC_HOST` 时，安装器会请求 `https://ipinfo.io/json` 并使用其中通过校验的 IP；查询失败后依次回退到 `hostname -I` 返回的第一个地址和 `127.0.0.1`。如果服务器位于 NAT、代理或负载均衡器之后，检测到的出口 IP 可能不是用户访问的入口地址，此时应显式设置 `TOKENHUB_PUBLIC_HOST`。使用 IPv6 字面地址时，安装脚本会在生成 URL 时自动添加方括号：

```bash
sudo env TOKENHUB_PUBLIC_HOST=tokenhub.example.com \
  bash /tmp/tokenhub-install.sh install
```

安装器会把最终使用的主机地址写入 `/etc/tokenhub/tokenhub.env`，后续执行升级等操作时会继续使用该值，避免自动 IP 检测结果变化导致输出地址漂移。

如果希望首次启动就使用 PostgreSQL，而不是默认的 SQLite，请在第一次安装时传入数据库 URL：

```bash
sudo env \
  TOKENHUB_DATABASE_URL='postgres://user:password@db.example.com:5432/tokenhub?sslmode=require' \
  bash /tmp/tokenhub-install.sh install
```

安装器只会在首次创建配置时将该值写入 `/etc/tokenhub/tokenhub.env`。后续执行 install、upgrade 或 rollback 会保留已有配置；确需切换数据库时，请编辑该文件并重启 TokenHub。

首次安装会生成生产密钥和初始管理员密码，密码只会输出一次。运行文件分别保存在：

- Release 和 `current` 软链接：`/opt/tokenhub`
- 配置与密钥：`/etc/tokenhub/tokenhub.env`
- SQLite 数据库与备份：`/var/lib/tokenhub`
- 生成图片：`/var/lib/tokenhub/images`
- Linux systemd 单元：`/etc/systemd/system/tokenhub.service`

需要修改公网地址、CORS Origin、端口、数据库或密钥时，编辑 `/etc/tokenhub/tokenhub.env`，然后重启服务：

```bash
sudo systemctl restart tokenhub
sudo systemctl status tokenhub
sudo journalctl -u tokenhub -f
```

安装脚本会先使用 `checksums.txt` 校验 Release 压缩包，再激活版本；升级时会保留配置和数据：

```bash
sudo bash /tmp/tokenhub-install.sh upgrade
sudo bash /tmp/tokenhub-install.sh upgrade --version 0.3.3
sudo bash /tmp/tokenhub-install.sh rollback --version 0.3.2
sudo bash /tmp/tokenhub-install.sh uninstall
```

`upgrade` 会拒绝低于当前安装版本的目标；需要降级时必须显式使用 `rollback`。使用新版安装器升级旧安装时，如果尚未配置 `TOKENHUB_IMAGE_STORAGE_DIR`，安装器会自动将持久化图片目录补充为 `/var/lib/tokenhub/images`。

`uninstall` 会保留 `/etc/tokenhub` 和 `/var/lib/tokenhub`。只有确定要同时删除配置和应用数据时，才使用 `uninstall --purge`。
安装器会在应用、配置和状态目录中写入所有权标记。卸载时，如果目录没有标记或标记与当前配置不一致，安装器会拒绝递归删除；`/opt`、`/etc`、`/var/lib` 等系统级目录也不会被接受为托管目录。首次安装会拒绝相同的前后端端口；如果系统提供 `ss` 或 `lsof`，脚本还会在下载 Release 前拒绝已被占用的端口。安装或升级只有在 systemd 服务处于 active 状态、后端健康检查和管理后台都可访问后才会报告成功；就绪检查失败时会同时输出近期服务日志。

使用 fork 测试时，请下载该 fork 中的安装脚本，并指定它的公开 Release 仓库：

```bash
sudo env TOKENHUB_RELEASE_REPOSITORY=your-account/TokenHub \
  bash /tmp/tokenhub-install.sh install --version 0.3.3
```

原生 Release 安装会在版本面板中显示为「原生 Release」。管理员可以直接在页面下载并校验更新或回退版本，然后点击「立即重启」，由 systemd 激活目标版本。每个 GitHub Release 标签必须是以 `v` 开头的严格语义化版本，并包含 Linux 压缩包和 `checksums.txt`；发布 Release 后，`.github/workflows/native-release.yml` 会构建并附加 `linux/amd64` 和 `linux/arm64` 文件。
已经下载并校验通过的版本会保留在本地，即使 GitHub Releases API 暂时不可访问，也可以继续回退。

## Docker Compose

创建部署环境变量文件：

```bash
cp deploy/.env.example deploy/.env
```

启动前检查 `deploy/.env`：

- `TOKENHUB_ADMIN_TOKEN`：可选的 Admin API 静态 Token。运维自动化需要使用时，设置至少 32 字节的随机值；否则保留占位值以禁用该 Token。
- `TOKENHUB_INTEGRATION_TOKEN`：可选的外部平台集成事件和模型访问凭证控制接口专用凭证。必须使用与 `TOKENHUB_ADMIN_TOKEN` 不同且至少 32 字节的随机值。
- `TOKENHUB_INTEGRATION_CONTEXT_SECRET`：独立的租户上下文签名密钥，用于校验租户级集成请求。外部集成服务使用相同随机值；先部署发送端签名能力，再启用此配置。生产环境启用集成 Token 时要求至少 32 字节。
- `TOKENHUB_BOOTSTRAP_ADMIN_PASSWORD`：可选的初始 `admin` 密码。可以设置至少 12 字节的密码，也可以保留占位值，由 TokenHub 自动生成。
- `TOKENHUB_SECRET_KEY`：后端加密根密钥。PostgreSQL 和已有 SQLite 数据库必须配置至少 32 字节的稳定值。全新文件型 SQLite 部署可以保留占位值，TokenHub 会在数据库旁生成权限为 `0600` 的密钥文件。
- `TOKENHUB_IMAGE_TAG`：托管 TokenHub 镜像标签，默认 `latest`。
- `TOKENHUB_PUBLIC_BASE_URL`：展示给用户的后端访问地址。
- `TOKENHUB_API_BASE_URL`：浏览器管理后台访问后端的地址，由前端服务在运行时读取。旧变量 `NEXT_PUBLIC_API_BASE_URL` 保留一个兼容周期，作为回退配置。
- `TOKENHUB_BACKEND_PORT`：后端宿主机端口，默认 `8080`。
- `TOKENHUB_FRONTEND_PORT`：管理后台宿主机端口，默认 `3000`。
- `TOKENHUB_BACKEND_REPLICAS`：远端 PostgreSQL Compose 的后端副本数，默认 `2`。
- `TOKENHUB_FRONTEND_REPLICAS`：远端 PostgreSQL Compose 的前端副本数，默认 `2`。

后端会在 `/docs` 提供公开网关 API 参考，并在 `/openapi.json` 和 `/openapi.yaml` 提供机器可读的 OpenAPI 3.1 合约。文档中的 server URL 优先来自 `TOKENHUB_PUBLIC_BASE_URL`，未配置时使用当前请求 origin。服务位于反向代理后方时，请让 `TOKENHUB_PUBLIC_BASE_URL` 与浏览器可访问的后端 origin 保持一致。

浏览器客户端（包括 `/docs` 的 **Try it out** 流程）只有在文档页与后端网关同源时才无需额外 CORS 配置。如果管理后台或文档页与 `TOKENHUB_PUBLIC_BASE_URL` 不同源，请将该浏览器 origin 精确加入 `TOKENHUB_CORS_ALLOWED_ORIGINS`。不要为了让浏览器调用可用而在生产环境放宽为通配 CORS。

在仓库根目录启动：

```bash
./deploy/install.sh
```

脚本会先校验 Compose 环境变量，再拉取已发布镜像并启动托管应用容器，不在部署服务器构建镜像；只有在最多等待 180 秒且 Compose 健康检查通过后才报告成功。从旧的双容器结构升级时，脚本会移除已废弃的独立前端容器，但保留 `tokenhub-data` 数据卷。首次发布 GHCR 镜像期间，如果镜像无法拉取，脚本会自动改为从当前代码构建。校验失败时会列出不安全的变量，但不会输出敏感值。新后端启动失败或未能进入健康状态时，脚本会打印本次启动产生的最多 100 行日志。

安装脚本优先使用当前的 `docker compose` CLI 插件；只有系统仅提供旧式命令时才回退到 `docker-compose`。对于支持 `config --format`、但不支持 `config --environment` 的 Compose 版本，脚本也可兼容；该回退路径需要 `python3`。

只校验配置，不拉取镜像或启动容器：

```bash
./deploy/install.sh --check-only
```

使用其他环境文件时，可执行 `./deploy/install.sh --env-file /path/to/deploy.env`。

### 已发布镜像的版本规则

GitHub Actions 为 `linux/amd64` 和 `linux/arm64` 发布完整的 `ghcr.io/astaxie/tokenhub-backend` 镜像。镜像名称为兼容旧部署而保留，其中实际包含后端、独立 Next.js 管理后台、Node.js 运行时和容器监督进程。

- 发布带有严格 `v` 前缀语义化标签的 GitHub Release 后，自动构建对应的纯数字镜像标签；非预发布版本同时更新主次版本标签和 `latest`。
- `workflow_dispatch` 仅允许发布 `edge` 或独立的 `manual-*` 标签，不能覆盖正式版本标签或 `latest`。
- PR 不构建或推送容器镜像。
- 合并到 `main` 不发布镜像。

工作流先使用本次运行专用的暂存标签推送并验证多平台镜像，再发布最终标签。生产部署建议固定完整版本标签，不依赖持续变化的 `latest`。

GHCR 首次发布产生的 Package 默认为私有。开放匿名部署前，仓库所有者需要将该 Package 调整为 Public。在此之前，使用默认 `latest` 标签的安装会在拉取失败后自动改为从本地源码构建。如果显式配置的 `TOKENHUB_IMAGE_TAG` 无法拉取，安装脚本会直接退出，不会把当前源码标记成该版本。

### Docker 版本状态与回退

平台管理员可以点击 TokenHub 标志下方的版本胶囊，查看当前运行版本、检查最新的 GitHub 正式 Release，并列出最多 3 个更早的稳定版本。正式镜像构建会从发布工作流获得精确版本号；本地源码构建使用项目包版本，并明确标记为源码构建。托管更新、回退和重启请求都会写入管理员审计日志。

版本检查会通过限时的出站 HTTPS 请求访问公开的 GitHub Releases API，并将成功结果缓存 20 分钟。默认检查 `astaxie/TokenHub`；维护者可以将 `TOKENHUB_RELEASE_REPOSITORY` 设置为其他可信的公开 `owner/repository`，用于 fork 发布验证。GitHub 故障或仓库尚无 Release 不会影响网关流量；面板会展示不可用状态，同时保留当前版本信息。

例如，在源码部署中检查 fork 的 Release：

```bash
TOKENHUB_RELEASE_REPOSITORY=your-account/TokenHub ./start.sh
```

默认 SQLite 和本地 PostgreSQL Compose 使用一个托管应用容器。管理员可以点击「立即更新」，等待系统下载、校验并将当前平台的完整 Release 包安装到 `tokenhub-releases` 卷，然后点击「立即重启」。接口返回成功后进程主动退出，Docker 的 `restart: unless-stopped` 会同时以目标版本重新启动后端和前端。容器不会挂载 Docker Socket，也不会控制宿主机 Docker daemon。

新拉取的镜像首次使用该卷时，镜像版本和内容指纹共同构成基线。页面安装的版本、`current` 链接和历史 Release 都保存在 `tokenhub-releases`，因此使用同一镜像进行普通重启或重建容器不会丢失更新结果；拉取其他镜像，或者在相同版本下重新构建了不同源码时，会激活新的镜像内容。远端 PostgreSQL 多实例 Compose 禁用原地更新，因为只更新收到管理员请求的单个副本会造成集群版本分裂；该模式提示管理员使用原来的 Compose 文件和环境配置手工更新，以保留已配置的副本数。源码部署仍提示手工更新。回退前必须完成数据库备份，并确认目标版本支持当前数据库结构。

### 可选：本地构建

需要从当前代码构建镜像时执行：

```bash
./deploy/install.sh --build
```

以下加速配置仅适用于本地源码构建。

项目 Dockerfile 不写死区域性的包镜像源。如果服务器访问 Docker Hub、npm 或 Go Module 源较慢，请优先在部署服务器上配置加速，而不是修改 Dockerfile。

对于基础镜像拉取，可在服务器 Docker daemon 中配置镜像加速，例如 `/etc/docker/daemon.json`，然后重启 Docker：

```json
{
	"registry-mirrors": [
		"https://<your-docker-registry-mirror>"
	]
}
```

对于镜像构建阶段的依赖下载，建议在服务器上为 Docker 或 BuildKit 配置 HTTP/HTTPS 出口代理。这样可以保持构建可移植，避免把特定环境的 npm 或 Go 代理配置提交到仓库。

如果部署环境直接访问上游源较慢，可以参考以下服务器侧配置示例：

```bash
# Go Module 下载
go env -w GOPROXY=https://goproxy.cn,direct

# npm 包下载
npm config set registry https://registry.npmmirror.com
```

这些命令用于配置服务器或构建环境。除非明确维护特定环境的分支，否则不要直接写入项目 Dockerfile。

Compose 会启动：

- 后端：`http://localhost:8080`
- 前端：`http://localhost:3000`
- SQLite 数据：保存在 Docker named volume `tokenhub-data`
- 模型目录：使用所选后端镜像中内置的版本

查看状态：

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml ps
```

首次登录后台：

- 用户名：`admin`
- 密码：配置的 `TOKENHUB_BOOTSTRAP_ADMIN_PASSWORD`，或通过以下命令获取自动生成的密码：

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml \
  exec tokenhub-backend /opt/tokenhub/current/bin/tokenhub initial-admin-password
```

自动生成的密码仅以密文保存。首次成功登录或重置密码后，该密码不再可查询。登录后应立即修改密码。Kubernetes 部署可以通过 `kubectl exec <pod> -- ...` 执行同一命令。

在 `prod`、`production`、预发布等非开发环境中，已知的 Admin Token 和初始密码占位值会按未配置处理，其他非空弱值仍会被拒绝。除全新文件型 SQLite 数据库外，加密根密钥始终为必填项；SQLite 首次启动时生成的密钥会持久化在数据库旁，已有数据库不会自动生成替代密钥。

如果配置无法安全加载，进程会继续响应 `/livez`，但 `/readyz`、`/healthz` 和业务接口会返回 `503`。该状态可避免编排系统因进程退出而持续重启 Pod，同时不会把实例加入服务。修正配置后需要重启 TokenHub；存活探针应使用 `/livez`，就绪探针应使用 `/readyz`。

手动查看或持续跟踪日志：

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml logs -f
```

停止服务：

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml down
```

停止并删除 SQLite 数据卷：

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml down -v
```

仅在明确需要删除本地数据时使用 `down -v`。

### 外部平台集成接口

以下内部接口统一使用专用 Integration Token 认证，不得替换为 Admin Token 或模型访问 Key：

- `POST /api/internal/integration/events`：同步租户、组织、人员、项目和工作负载投影。
- `GET /api/internal/integration/reconciliation?tenant_id=...`：返回指定租户的 Inbox 事件水位、各业务对象事件数量和 `projection_summaries`，用于上游平台对账。每项投影摘要包含 `count`、`max_version` 和 SHA-256 `digest`；摘要按外部 ID 排序计算，并覆盖关系、名称、生命周期状态、版本和删除标记等稳定拓扑字段，但不返回事件 payload 或投影记录。设置 `include_details=1` 可为每种投影类型返回有界的明细分页；`details_page` 默认为 `1`，`details_page_size` 默认为 `100` 且最大为 `100`，`projection_detail_totals` 返回各类型的完整数量。
- `GET /api/internal/model-access-keys?tenant_id=...`：在单一租户范围内查询集成管理的模型访问 Key；可选的 `project_id`、`principal_id` 和有效 `status` 筛选由 TokenHub 执行。接口支持 `page` 和 `page_size`（最大 100），并返回分页元数据。
- `POST /api/internal/model-access-keys`：为已生效的项目和人员/工作负载签发模型访问 Key。`request_id` 必填且幂等，仅首次成功响应返回 `api_key` 明文。
- `POST /api/internal/model-access-keys/{id}/reveal`：精确校验 `tenant_id`、`principal_type`、`principal_id` 所有权后展示 active Key。每次成功展示都会写审计，审计数据不包含 Key 原文。
- `POST /api/internal/model-access-keys/{id}/revoke`：在请求提供的 `tenant_id` 范围内吊销集成管理的 Key；可选的 `principal_type` 和 `principal_id` 用于强制本人自助所有权。不提供轮转或宽限期。
- `POST /api/internal/model-access-keys/{id}/project`：使用 `{tenant_id, principal_type:"user", principal_id, project_id, expected_project_id, requested_by}` 改绑个人凭证的项目。所有字段必填，且 `requested_by` 必须等于主体。接口要求集成 Token，凭证必须属于该租户和本人并处于 active 状态。TokenHub 校验目标项目、租户、主体、组织和组织成员关系有效后，在同一事务中更新 scope 并记录审计。预期原项目已变化时返回 `409 model_access_key_project_conflict`；重复最近一次成功改绑请求可幂等重试。
- `GET /api/internal/providers`：查询 Provider，支持服务端 `name`、`type`、`status`、`health` 筛选和分页；响应不包含 API Key、Headers、Options 或资源 Secret。
- `GET /api/internal/routes`：查询模型路由，支持服务端 `model_name`、`provider_id`、`strategy`、`status` 筛选和分页；响应仅包含安全的 Provider/资源名称及路由元数据。

集成管理的项目投影会在同一事务中物化为 TokenHub 服务项目。租户、项目和人员/工作负载投影未生效时，Key 创建请求将被拒绝。项目关联组织后，该组织也是授权生命周期边界：用户 Key 要求组织和用户的组织成员关系均为 active，工作负载 Key 则通过项目继承组织状态。临时禁用租户、组织、人员、组织成员关系或工作负载会使适用的 Key 暂时不可用，但不修改 Key 自身的持久化状态；投影重新启用后，原本有效且未过期、未吊销的 Key 自动恢复。删除租户、组织或工作负载、将人员移出租户时，受影响的 Key 将被永久吊销。人员状态和组织成员关系只控制个人 Key，不会隐式禁用该人员所拥有工作负载的 Key。显式吊销或已过期的 Key 不会因投影重新启用而恢复。

集成管理的模型访问 Key 同时保存单向认证 Hash，以及由 `TOKENHUB_SECRET_KEY` 进行 AES-GCM 加密的密文。无法生成密文时创建操作直接失败，禁止明文入库。所有副本和重启过程必须保持 `TOKENHUB_SECRET_KEY` 稳定；更换该值会导致已有 Key 无法再次展示，但基于 Hash 的网关鉴权仍可继续工作。

改绑保留凭证 ID、Key 原文、限额、累计额度桶和在途并发租约。新请求准入直接从数据库读取已提交项目，不存在凭证 scope 缓存。已准入请求在结算时保留原项目快照。历史请求日志和用量保留记录中的项目，项目筛选与分组按记录 scope 查询。改绑响应及审计快照均不包含 Key 原文。应先部署本接口，再部署提供个人凭证项目选择的客户端。

集成管理的 Key 响应可选返回 `configured_status`，表示 Key 持久化的生命周期状态；`status` 继续表示经过期和投影检查后的有效状态。自身配置为 active、仅因原项目归档而禁用的 Key，可以改绑到已授权的有效项目。自身配置为 disabled、已吊销或已过期的 Key 不可改绑。Key 改绑后重放原项目的创建请求会返回 `409 model_access_key_request_project_changed`；新的凭证生命周期应使用新的请求 ID。

已有 Responses 和图片任务在改绑后保留原项目及 API Key 身份。Responses 的读取与取消、图片任务的跨项目读取必须使用原 Key，并重新校验原项目的租户、组织、人员和成员关系状态。图片任务在原项目内继续沿用已有的项目共享读取行为。Responses 的读取与取消继续遵守原项目的有效模型、可用路由和路由策略可见性校验。仅归档新项目不会阻断原项目授权仍有效的任务。Worker 在执行前校验 Key 自身状态、过期时间、IP 规则和原模型范围；队列中的 Responses 在准入时继续使用原项目的额度与预算策略。用量和请求日志仍按原项目结算，同一 Key 的累计额度跨项目持续生效。

本地改绑验证覆盖 SQLite 事务和并发。PostgreSQL 复用现有租户及 API Key advisory lock，并配合行锁；本次尚未在真实 PostgreSQL 多副本部署中验收，生产上线前仍需在目标环境验证。
## 本地运行生产构建（不使用 Docker）

`deploy/local/run-local.sh` 以完全不依赖 Docker、不需要 root、不需要 systemd 的方式，在自己的机器上用生产构建运行后端和控制台。它是开发辅助手段，不是部署方式：要把 TokenHub 装到服务器上，请使用[原生 Release + systemd](#原生-release--systemd) 或 [Docker Compose](#docker-compose)。

```bash
./deploy/local/run-local.sh          # 前台运行，Ctrl-C 同时停止两者
./deploy/local/run-local.sh -d       # 后台运行，立即返回
./deploy/local/run-local.sh status
./deploy/local/run-local.sh logs -f
./deploy/local/run-local.sh stop
```

按需构建两个组件，然后以 loopback 方式运行。二进制、控制台产物、数据库、日志和 pid 文件都放在仓库内的 `.tokenhub/`（已被 gitignore），删除该目录即可重置实例。构建过程还可能刷新前端的常规忽略产物（`frontend/node_modules`、`frontend/.next`）。不安装任何系统级内容，也不创建服务账号。

它运行的是**生产构建**——和部署时完全相同的 standalone 产物——而不是 dev server，因此能暴露只在生产构建下出现的问题。它使用开发用凭据（`admin` / `admin123456`），只监听 loopback，数据存放在 `.tokenhub/tokenhub.db` 这个 SQLite 数据库中。

加 `-d` 后服务会脱离启动它的 shell，在该 shell 退出、终端关闭后继续运行；但重启机器不会自动拉起，需要这种能力请使用正式的安装方式。两种模式都会写 pid 文件，因此 `status` 和 `stop` 对前台实例同样有效。`stop` 在发信号前会校验记录的 pid 仍属于本实例，因此不会误杀被系统复用了该号码的其它进程；启动前还会先占用两个端口，端口被占用时直接报错，不会把别的服务的响应误判成启动成功。

需要 Go（版本见 `backend/go.mod`）、Node 22 或更高、npm 和 C 编译器，因为后端通过 cgo 链接 SQLite。

以上在 Linux 上验证过。macOS 没有 `setsid`，脚本会退化为遍历进程树来停止服务；该路径已实现但未在 macOS 上实测。

其他参数：`--rebuild`、`--reset`（清空本地数据库）、`--backend-port N`、`--console-port N`、`restart`。

## 后端环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `TOKENHUB_ENV` | `prod` | 运行环境标识 |
| `TOKENHUB_HTTP_ADDR` | `:8080` | 后端监听地址 |
| `TOKENHUB_PUBLIC_BASE_URL` | `http://localhost:8080` | 展示给用户的后端地址 |
| `TOKENHUB_RELEASE_REPOSITORY` | `astaxie/TokenHub` | 版本检查使用的可信公开 GitHub 仓库，格式为 `owner/repository` |
| `TOKENHUB_DEPLOYMENT_TYPE` | 编译期取值 | 覆盖二进制中编译的部署类型：`source`、`container` 或 `native`。Compose 文件设置为 `container` |
| `TOKENHUB_MANAGED_UPDATES` | `false` | 允许容器部署执行在线更新与回退；原生部署始终允许 |
| `TOKENHUB_INSTALL_ROOT` | `/opt/tokenhub` | 托管 Release 在线更新与回退使用的安装根目录 |
| `TOKENHUB_TRUSTED_PROXY_CIDRS` | 空 | 允许提供 `X-Forwarded-For`、`X-Forwarded-Host` 和 `X-Forwarded-Proto` 的代理 IP 或 CIDR，逗号分隔；可信代理必须覆盖这些请求头，不得透传客户端值 |
| `TOKENHUB_PROVIDER_UPSTREAM_ACCESS_MODE` | `strict` | `strict` 在 CIDR 清单为空时允许 RFC1918/ULA 字面量。回环地址仍需 `TOKENHUB_PROVIDER_UPSTREAM_ALLOW_LOOPBACK`。设置为 `auto` 后才允许管理员配置的内网域名。未知值按严格模式处理 |
| `TOKENHUB_PROVIDER_UPSTREAM_PROXY_LOCAL` | `false` | 本地上游默认绕过所选代理。设为 `true` 后本地目标也遵循所选代理策略；继承环境模式仍遵循 `NO_PROXY`。若需强制走代理，应同时选择“使用统一代理” |
| `TOKENHUB_PROVIDER_UPSTREAM_ALLOWED_CIDRS` | 空 | 可选的限制性私网 CIDR 清单。空清单在两种模式下都允许 RFC1918/ULA 字面量；自动模式下这些范围也适用于内网域名解析结果。非空时限制私网字面量，自动模式还会同时限制内网域名解析结果。非空但无效的配置不会退回全部放行；特殊危险地址不能通过清单放行 |
| `TOKENHUB_PROVIDER_UPSTREAM_NAT64_PREFIX` | 空 | 可选的 RFC 6052 DNS64/NAT64 前缀，用于识别其中嵌入的 IPv4 目标。支持 32、40、48、56、64、96 位前缀；使用 `64:ff9b:1::/48` 等网络专用前缀时需要配置，标准 `64:ff9b::/96` 前缀无需配置 |
| `TOKENHUB_PROVIDER_UPSTREAM_ALLOW_LOOPBACK` | `false` | 仅严格模式或配置了非空私网清单时生效，此时 `true` 允许 localhost/127.0.0.1/::1。自动模式且清单为空时忽略此值并允许回环 |
| `HTTP_PROXY` / `HTTPS_PROXY` | 空 | 所有 HTTP Provider 通道使用的标准出站 forward proxy。代理选择由运维配置负责；未走代理的请求继续接受 TokenHub 的 DNS/IP 出站校验 |
| `NO_PROXY` | 空 | 标准代理绕过列表，以逗号分隔；匹配的 Provider 请求使用带防护的直连路径 |
| `TOKENHUB_CORS_ALLOWED_ORIGINS` | 公网地址 | 允许调用后端的精确浏览器 Origin，逗号分隔；设置后，同一列表也是 OAuth 控制台回跳 Origin 的精确白名单。每项只能包含 scheme、host 和可选端口，不得包含路径 |
| `TOKENHUB_ADMIN_TOKEN` | `change-me-tokenhub-admin-token` | 可选的 Admin API 静态 Token；已知占位值表示禁用 |
| `TOKENHUB_INTEGRATION_TOKEN` | `change-me-tokenhub-integration-token` | 可选的外部平台集成事件和模型访问凭证控制接口专用 Token |
| `TOKENHUB_INTEGRATION_CONTEXT_SECRET` | `change-me-tokenhub-integration-context-secret` | 集成请求的独立租户上下文签名密钥 |
| `TOKENHUB_BOOTSTRAP_ADMIN_PASSWORD` | `change-me-tokenhub-admin-password` | 可选的初始 `admin` 密码；已知占位值表示首次启动时随机生成 |
| `TOKENHUB_SECRET_KEY` | `change-me-tokenhub-secret-key` | 稳定的加密根密钥；仅全新文件型 SQLite 数据库可以自动生成 |
| `TOKENHUB_DATABASE_URL` | `sqlite:///app/data/tokenhub.db` | 容器内 SQLite 数据库路径 |
| `TOKENHUB_DB_HOST` | 空 | PostgreSQL 主机。设置后改用 `TOKENHUB_DB_*` 各字段拼装 DSN，而不是 `TOKENHUB_DATABASE_URL`，可避免密码含 `#`、`?`、`/`、`%` 时的 URL 编码问题。两者同时设置时仍以 `TOKENHUB_DATABASE_URL` 优先 |
| `TOKENHUB_DB_PORT` | `5432` | PostgreSQL 端口；仅在设置了 `TOKENHUB_DB_HOST` 时生效 |
| `TOKENHUB_DB_USER` | 空 | PostgreSQL 用户名；仅在设置了 `TOKENHUB_DB_HOST` 时生效 |
| `TOKENHUB_DB_PASSWORD` | 空 | PostgreSQL 密码；仅在设置了 `TOKENHUB_DB_HOST` 时生效 |
| `TOKENHUB_DB_NAME` | 空 | PostgreSQL 数据库名；仅在设置了 `TOKENHUB_DB_HOST` 时生效 |
| `TOKENHUB_DB_SSLMODE` | `disable` | PostgreSQL sslmode；仅在设置了 `TOKENHUB_DB_HOST` 时生效 |
| `TOKENHUB_POSTGRES_NETWORK` | `tokenhub-database` | 将托管应用容器连接到外部 PostgreSQL 容器的 Docker 网络名称 |
| `TOKENHUB_POSTGRES_NETWORK_EXTERNAL` | `false` | 当 `TOKENHUB_POSTGRES_NETWORK` 已存在且由当前 Compose 项目之外管理时设为 `true`；启动前必须先创建该外部网络 |
| `TOKENHUB_SQLITE_BACKUP_DIR` | `/app/data/backups` | 备份目录 |
| `TOKENHUB_MODEL_CATALOG_FILE` | `/opt/tokenhub/current/catalog/model-catalog.yaml` | 托管部署中的标准模型目录文件 |
| `TOKENHUB_PROVIDER_CATALOG_FILE` | `/opt/tokenhub/current/catalog/provider-catalog.json` | 托管部署中的 Provider 模板与候选模型目录文件 |
| `TOKENHUB_PLUGIN_DIR` | `/app/plugins` | 持久化插件包目录，后端启动时扫描，并在插件生命周期操作后热加载；多实例部署必须协调所有副本使用相同插件版本 |
| `TOKENHUB_PLUGIN_MARKETPLACE_URL` | 空 | HTTPS 插件市场索引 URL，供管理后台浏览插件列表；在线索引在完成验证前仅用于发现 |
| `TOKENHUB_SEED_DEMO` | `false` | 是否写入演示数据 |
| `TOKENHUB_RESOURCE_FAILURE_THRESHOLD` | `3` | Provider 资源进入冷却前的失败阈值 |
| `TOKENHUB_RESOURCE_COOLDOWN_SECONDS` | `300` | Provider 资源进入冷却后获得半开重试前的基础等待秒数 |
| `TOKENHUB_RESOURCE_COOLDOWN_MAX_SECONDS` | `3600` | 反复恢复失败时指数退避的上限秒数 |
| `TOKENHUB_METRICS_ENABLED` | `false` | 采集 Prometheus 指标并提供 `GET /metrics` |
| `TOKENHUB_METRICS_TOKEN` | 空 | `/metrics` 的 Bearer 令牌；留空时回落到管理员令牌 |
| `TOKENHUB_METRICS_PROJECT_LABEL` | `false` | 为网关指标添加 `project_id` 标签，会按项目数放大时间序列数量 |
| `TOKENHUB_TRACING_ENABLED` | `false` | 通过 OTLP/HTTP 为每次网关调用导出一条 OpenTelemetry 链路 |
| `TOKENHUB_TRACING_ENDPOINT` | 空 | OTLP traces 的信号级 URL，按原样使用；Langfuse 为 `<host>/api/public/otel/v1/traces` |
| `TOKENHUB_TRACING_HEADERS` | 空 | 逗号分隔的 `name=value` 导出请求头，包含凭据 |
| `TOKENHUB_TRACING_CAPTURE_PAYLOADS` | `false` | 在导出的 span 中包含提示词、响应和上游错误文本 |
| `TOKENHUB_TRACING_SAMPLE_RATIO` | `1` | 导出比例，取值 0 到 1 |
| `TOKENHUB_TRACING_TIMEOUT_SECONDS` | `10` | 单次导出尝试的时间上限 |
| `TOKENHUB_TRACING_QUEUE_SIZE` | `2048` | 等待转换成 span 的完成事件数；队列满时丢弃链路而不是拖慢请求 |
| `TOKENHUB_UPSTREAM_NON_STREAM_TIMEOUT_SECONDS` | `120` | 单个非流式上游请求的整体超时 |
| `TOKENHUB_UPSTREAM_STREAM_IDLE_TIMEOUT_SECONDS` | `300` | 流式请求没有整体超时；该值限制等待响应头的时长，以及流开始后允许的静默时长。每收到一个字节即重新计时 |
| `TOKENHUB_MAX_JSON_REQUEST_BYTES` | `8388608`（8 MiB） | `/v1` 接口的 JSON 请求体上限。可填原始字节数或二进制单位（`8m`、`8mib`、`512k`）。超过 512 MiB 会被截断到上限 |
| `TOKENHUB_MAX_MULTIMODAL_REQUEST_BYTES` | `33554432`（32 MiB） | 多模态对话接口（`/v1/chat/completions`、`/v1/responses`、`/v1/messages`、playground）的更高请求体上限。请将反向代理的 `client_max_body_size` 至少设置为该值 |
| `TOKENHUB_NGINX_CLIENT_MAX_BODY_SIZE` | `32m` | 仅内置的多实例 nginx 负载均衡器读取该值。它使用 nginx 尺寸语法（`32m`、`512k`），不是后端的字节格式，且应不小于 `TOKENHUB_MAX_MULTIMODAL_REQUEST_BYTES` |
| `TOKENHUB_IN_FLIGHT_LEASE_TTL_SECONDS` | `300` | 集群并发租约的过期时间及续租周期基准 |
| `TOKENHUB_CLUSTER_LOCK_TTL_SECONDS` | `180` | 集群协调锁的过期时间及续租周期基准 |
| `TOKENHUB_BILLING_REDIS_URL` | 空 | 可选 Redis URL，用于高并发计费准入。设置后，Redis 处理每分钟 RPM/TPM 预留以及 API Key/用户并发租约；数据库仍是持久计费账本 |
| `TOKENHUB_GRACEFUL_SHUTDOWN_SECONDS` | `150` | 停机时等待在途请求完成的最长秒数 |
| `TOKENHUB_STOP_GRACE_PERIOD` | `180s` | Docker 强制停止后端前的 Compose 宽限时间 |
| `TOKENHUB_CACHE_AFFINITY_ENABLED` | `false` | 对 Chat Completions、Anthropic Messages 和 Responses，将同一会话固定到同一个上游账号，使上游 prompt cache 持续命中。默认关闭，因为它会改变路由行为 |
| `TOKENHUB_CACHE_AFFINITY_MODELS` | 空 | 逗号分隔的模型灰度名单；留空表示对全部模型生效 |
| `TOKENHUB_CACHE_AFFINITY_ALLOW_USER_SCOPE` | `false` | 是否接受 Chat/Responses 的 `user` 和 Anthropic 的 `metadata.user_id` 作为亲和键。默认关闭，因为同一用户的并发会话会共享取值、全部落到同一个账号 |
| `TOKENHUB_GUARDRAIL_MODEL_URL` | 空 | 专用 Qwen3Guard 服务的完整 OpenAI-compatible chat-completions URL。每次调用前，本地 `mask` 规则命中的值会替换为 `[REDACTED]`，未命中的待检测文本仍会发送到该服务；留空时不调用模型，并按各策略配置的不可用行为处理 |
| `TOKENHUB_GUARDRAIL_MODEL_API_KEY` | 空 | 专用安全模型服务的可选 Bearer 凭据 |
| `TOKENHUB_GUARDRAIL_MODEL_NAME` | `Qwen/Qwen3Guard-Gen-0.6B` | 发送给安全模型服务的模型标识 |
| `TOKENHUB_GUARDRAIL_MODEL_TIMEOUT_SECONDS` | `10` | 单次安全模型分类的超时时间 |
| `TOKENHUB_IMAGE_STORAGE_DIR` | `data/images` | 生成图片资产的存放目录 |
| `TOKENHUB_IMAGE_WORKER_CONCURRENCY` | `2` | 消费图片生成队列的工作协程数量 |
| `TOKENHUB_IMAGE_QUEUE_CAPACITY` | `64` | 队列中允许排队的图片任务上限 |
| `TOKENHUB_IMAGE_JOB_TIMEOUT_SECONDS` | `300` | 单个图片生成任务的超时时间，超时判定为失败 |
| `TOKENHUB_IMAGE_CAPABILITY_RETRY_SECONDS` | `86400` | 被标记为不支持图片生成的供应商资源，隔多久重新探测一次 |
| `TOKENHUB_RESPONSE_WORKER_CONCURRENCY` | `2` | 领取持久化后台 Responses 任务的 Worker 数量 |
| `TOKENHUB_RESPONSE_POLL_INTERVAL_MILLIS` | `250` | 后台 Responses 任务与取消状态的数据库轮询间隔 |
| `TOKENHUB_RESPONSE_JOB_TIMEOUT_SECONDS` | `300` | 单个后台 Responses 任务的执行超时 |
| `TOKENHUB_RESPONSE_LEASE_TTL_SECONDS` | `30` | 多实例间隔离后台 Responses Worker 的租约时长 |
| `TOKENHUB_RESPONSE_RESULT_TTL_SECONDS` | `3600` | 任务完成后加密请求与结果载荷的保留时长 |
| `TOKENHUB_RESPONSE_MAX_QUEUED_JOBS` | `1000` | 单个部署接受的后台 Responses 排队和运行任务上限 |
| `TOKENHUB_API` | 空 | `tokenhub-migrate` CLI 的目标 Admin API 地址。仅由该 CLI 读取，后端服务不会读取；可被 `--to` 覆盖 |

如需通过 Compose 运行可选 Redis 计费组件，请在常规命令中追加 overlay 文件：

```bash
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.yml \
  -f deploy/docker-compose.redis.yml up -d --remove-orphans
```

### 本机与内网模型服务

管理员可以直接填写 `http://192.168.1.10:8000/v1` 等 HTTP 私网字面量，无需更改访问模式。设置为 `auto` 后，还可在不配置 CIDR 清单的情况下填写回环地址和内网域名，例如 `http://127.0.0.1:8000/v1`、`host.docker.internal`、Docker 服务名或企业内网域名。地址须从后端所在环境可达；容器的回环地址指向容器自身。TokenHub 不会自动创建 DNS 记录、加入 Docker 网络或配置宿主机别名。

保存时校验 URL 语法和字面量地址，不查询 DNS，因此离线服务也可配置，且不会阻塞存储操作。发送请求前，HTTP 域名必须全部解析为获准的本地地址；公网或混合公网／私网结果会在发送凭据和请求体前被拒绝。实际直连使用已校验地址，不再次解析；代理请求保留原始 Host 与 TLS 服务名。metadata、link-local、multicast 等特殊危险目标继续禁止。同协议、同地址及端口的重定向可以继续，包括内网同源跳转；跨源跳转仍被拒绝。

HTTP 域名走代理时，TokenHub 使用 CONNECT 连接已验证 IP，并在隧道内保留原始 Host。代理须允许 CONNECT 到模型服务端口；拒绝时不会回退为直连。

严格模式是默认值。它允许 RFC1918/ULA 字面量，localhost 仍需 `TOKENHUB_PROVIDER_UPSTREAM_ALLOW_LOOPBACK`。运维人员必须设置 `TOKENHUB_PROVIDER_UPSTREAM_ACCESS_MODE=auto`，才会放行内网域名。两种模式下，非空私网清单都会继续限制访问范围，包括用来禁止全部私网字面量。如本地流量也必须遵循所选代理，需另外设置 `TOKENHUB_PROVIDER_UPSTREAM_PROXY_LOCAL=true`。这些部署配置需重启后端或重建容器生效。

无需重启也可以在「系统设置 → 基础设置 → Provider 出口模式」切换出口。升级默认使用「继承环境变量代理」，读取进程启动时捕获的 `HTTP_PROXY`、`HTTPS_PROXY` 和 `NO_PROXY`；「直接连接」忽略这些变量；「使用统一代理」把一个 HTTP 或 HTTPS forward proxy 用于全部 Provider 上游通道，包括推理、流式、图片、模型发现、Provider catalog 刷新、额度查询和 Provider 凭据刷新。身份登录、通知、Tracing 和版本更新不受这项设置影响。

统一代理支持可选的 Basic 认证，密码会加密保存，API 与控制台只显示掩码。保存代理配置时只校验其语法；「测试代理连接」使用当前未保存表单和已有 Provider，仅验证代理 TCP/TLS、认证、CONNECT 与目标 TLS（使用系统 CA），不会发送 Provider 凭据或模型请求。无论选择哪种代理模式，Provider 与 Provider Resource 的 Base URL 都保留原有的入库协议和字面量地址校验：metadata 等始终禁止的目标仍会被拒绝，本地目标遵循上文的自动／严格访问策略。每次代理请求前，TokenHub 都会在本地解析原始 Provider 域名，执行已配置的本地地址与特殊用途地址策略，并把代理请求或 CONNECT 隧道固定到已校验的 IP，同时保留原始 HTTP Host 和 TLS 服务名。直连及 `NO_PROXY` 命中的请求也会在受保护的拨号路径执行相同地址策略。代理配置、认证、连接、超时和 HTTPS CONNECT 失败按平台出口故障处理，不会惩罚 Provider 资源，也不会触发路由故障转移。对于明文 HTTP 代理请求，HTTP 错误响应可能来自代理或 Provider，因此保留常规上游错误处理。多实例会在五秒内加载共享配置，数据库临时读取失败时继续使用上一份有效配置。

后端使用 Fake-IP DNS 时，在「系统设置 → 基础设置 → Synthetic DNS / Fake-IP 网段」配置代理实际地址池。这项独立例外默认关闭，只作用于域名解析结果，不放行字面量 Provider IP。不要假定所有代理都使用 `198.18.0.0/15`，该网段为基准测试保留，并非 Fake-IP 专属。私网 synthetic 地址池仍需单独开启私网信任。命中已启用 synthetic 地址池的域名继续要求 HTTPS，且不享受本地默认绕过代理，即使其 Fake-IP 位于 RFC1918/ULA。真实本地服务独立遵循上文的自动／严格策略。Synthetic 例外不能放行 loopback、link-local、metadata、multicast 或受保护的 NAT64 目标。

模型目录连接失败现在区分 DNS 地址被安全策略拒绝（`provider_models_address_blocked`）、域名解析失败（`provider_models_dns_failed`）、超时（`provider_models_timeout`）和 TLS 证书验证失败（`provider_models_tls_failed`）。若 Fake-IP 解析结果被拒绝，应核实代理实际地址池后配置现有兼容例外。错误响应使用固定文案，不暴露原始传输错误或凭据。 地址被拒绝的错误在 `error.details.blocked_ips` 中提供规范化的实际 IP；演练场失败事件通过 `error_details.blocked_ips` 提供相同信息。控制台同时显示被拒绝地址和配置入口。配置前应核实代理实际地址池，系统不会自动信任被拒绝的地址。

## 前端环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `TOKENHUB_API_BASE_URL` | `http://localhost:8080` | 前端服务在运行时读取的后端 Admin API 地址 |
| `NEXT_PUBLIC_API_BASE_URL` | 空 | 已弃用的兼容回退配置，需要迁移到 `TOKENHUB_API_BASE_URL` |

## 数据和备份

SQLite 是项目、Key、Provider、路由、用户、请求日志、用量、告警、审批、会话和备份记录的持久化来源。

在一键 compose 部署中：

- 容器内数据库路径：`/app/data/tokenhub.db`
- 容器内备份路径：`/app/data/backups`
- Docker volume 名称：`tokenhub-data`

生产建议：

- 将 SQLite 数据库放在持久化磁盘上。
- 将备份保存到应用容器外部。
- 按保留策略清理旧备份。
- 将 Provider 凭证和 Admin Token 放在密钥管理系统或受保护的环境变量中。

## 目录文件

发布的托管镜像和原生安装包都包含对应版本的 `data/model-catalog.yaml` 与 `data/provider-catalog.json`。它们会随其余 Release 一起激活到 `/opt/tokenhub/current/catalog/`，确保后端程序和两类目录来自同一版本。后端启动时只读取随版本提供的本地 Provider 目录，不依赖网络。管理员显式刷新 Provider 目录时，系统会从 `https://raw.githubusercontent.com/ThinkInAIXYZ/PublicProviderConf/dev/dist/all.json` 拉取完整的 `PublicProviderConf` 目录；若响应失败或内容不完整，则回退到配置的本地 `provider-catalog.json`。

需要使用自定义模型目录时，显式指定挂载文件：

```bash
./deploy/install.sh --model-catalog /absolute/path/to/model-catalog.yaml
```

自定义文件会覆盖镜像内的跟踪模型目录，其版本需要与 `TOKENHUB_IMAGE_TAG` 分别管理。更新文件后，重启后端容器或执行系统设置中的目录同步操作，并确认没有模型目录错误。

更新当前配置的目录文件后，可以重启后端，也可以在「系统设置 → 基础设置」中点击「同步模型参考目录」。两种方式都会同步参考元数据、保留自定义对外模型，但不会发布任何模型。

`data/model-catalog.yaml` 提供跟踪目录的参考元数据，它不是路由准入清单，也不会发布模型。`data/provider-catalog.json` 提供 Provider 模板，以及在 Provider 配置中可选择的上游模型。引入选中项只会创建持久化的 Provider 模型库存；对外模型及其统一对客价格需要在模型目录中单独创建，再到路由策略映射到已引入的 Provider 模型。`GET /v1/models` 只返回启用且至少存在一条启用路由的对外模型；配置 API Key 模型白名单时还会进一步过滤。`TOKENHUB_PLUGIN_DIR` 指向后端启动时扫描的持久化插件包目录。Docker Compose 部署中该目录由 `tokenhub-plugins` volume 承载，所以插件包状态会在镜像升级后保留。 容器入口脚本会校验 `TOKENHUB_PLUGIN_DIR` 为非根目录的绝对路径，并在降低 root 权限前创建目录、将其所有者设为运行时的 `node` 用户，首次使用新卷时也会执行。`TOKENHUB_PLUGIN_MARKETPLACE_URL` 可以指向一个 HTTPS JSON 索引，用于在管理后台浏览插件列表；在线索引在完成分离签名和吊销源验证前仅用于发现，离线镜像可作为安装来源。如需为启动加载和刷新回退使用自定义 Provider 目录，将 `TOKENHUB_PROVIDER_CATALOG_FILE` 指向具有相同 `providers` 结构的本地 JSON 文件。

### 连接 Kronk

TokenHub 只连接外部 Kronk Model Server，不安装 Kronk、不下载 GGUF 文件，也不在进程内嵌 llama.cpp。TokenHub 容器内的 `127.0.0.1` 指向容器自身，而不是 Docker 宿主机。Kronk 运行在宿主机时，应使用宿主机可达的私网 IP 或环境支持的 `host.docker.internal`；运行在其他容器时，应加入共享 Docker 网络并使用 Kronk 服务名。私网字面量在默认严格模式下即可使用。`host.docker.internal` 等域名需要 `TOKENHUB_PROVIDER_UPSTREAM_ACCESS_MODE=auto`。只有 TokenHub 与 Kronk 共享同一网络命名空间时才应使用回环地址；严格模式需要 `TOKENHUB_PROVIDER_UPSTREAM_ALLOW_LOOPBACK`。

Kronk 默认监听明文 HTTP。远程部署时应使用可信私网或 TLS 反向代理，并启用合适的 Kronk authorization mode。TokenHub 只访问推理、模型发现、存活和就绪端点，不代理模型下载、目录、安全管理、调试、pprof 或管理 UI 端点。

## 反向代理

生产环境建议使用 HTTPS，并转发：

- 管理后台流量到前端服务。
- `/api/*`、`/v1/*`、`/v1beta/*`、`/docs`、`/openapi.json`、`/openapi.yaml`、`/livez`、`/readyz` 和 `/healthz` 流量到后端服务。

长文本生成和流式响应可能耗时较长，请合理设置请求体大小和超时时间。

存活探针使用 `/livez`，就绪探针使用 `/readyz`。数据库不可用，或数据库演进状态不可服务（迁移处于脏状态、账本校验失败，或阻塞型数据回填未完成）时，`/readyz` 和向后兼容的 `/healthz` 会返回 `503`。待执行的在线数据回填不影响就绪状态。

企业集成升级保留企业分支原有的 SQLite v7 和 PostgreSQL v8 迁移，同时严格识别集成分支已知的 v7/v8 历史。启动时会执行 v19–v21 扩展，不改写任何一套历史账本。扩展会为新入场的异步任务持久化原始用户配额桶，确保恢复时按原作用域退还预留。这些修复无需新增环境变量。

升级共享数据库前，请停止所有旧版后端实例。对于尚未保存配额作用域的历史已入场任务，恢复逻辑会依据保留的请求租约、租户配额迁移时间及预留计数识别原始桶。证据无法确定时，会报告 `async job user quota admission scope is ambiguous` 并保持计数不变；请保留数据库和 Redis 证据以便排查。

## 可选的 Jev 智能路由

灰度启用、请求范围、文本外发、审计和回滚见 [Jev 智能路由](semantic-routing.md)。下列服务端配置还需配合模型级「观察」或「启用」模式。

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `TOKENHUB_SEMANTIC_ROUTING_ENABLED` | `false` | 开启独立的 Jev 决策客户端。 |
| `TOKENHUB_SEMANTIC_ROUTING_PROJECTS` | 空 | 允许外发用户文本的精确项目 ID，以逗号分隔；空名单全部拒绝。 |
| `TOKENHUB_TYPESAFE_API_KEY` | 空 | 仅供服务端使用的 TypeSafe 凭据。 |
| `TOKENHUB_TYPESAFE_MODEL` | `jev-1.13.0` | 明确的评估模型版本。 |
| `TOKENHUB_SEMANTIC_ROUTING_TIMEOUT_MS` | `1000` | 目录查询与评估超时，范围为 1–10000 ms。 |
