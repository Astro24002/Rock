# Rock 独立控制面

本目录说明 Rock 独立控制面的部署和 API：UUID 用户身份、团队租户、团队成员关系、独立平台角色、显式团队请求范围、幂等命令与 Outbox、Team-scoped Project 仓库登记，以及 Workspace 权威记录。

控制面是独立进程和独立数据库。它不启动、调用或读取旧 `cmd/server` 服务，也不要求旧应用、流水线、环境、集群或制品表存在。

## 前置条件

- Go 1.25+
- MariaDB 11+ 或兼容 MySQL
- `migrate` CLI

创建专用数据库，不能与旧服务数据库混用：

```sql
CREATE DATABASE rock_control_plane
  CHARACTER SET utf8mb4
  COLLATE utf8mb4_unicode_ci;
```

## 配置

API 和 bootstrap 共用以下数据库配置：

```bash
export ROCK_CONTROL_PLANE_DATABASE_DSN='rock_control_plane:password@tcp(127.0.0.1:3306)/rock_control_plane?parseTime=true&loc=UTC'
export ROCK_CONTROL_PLANE_DATABASE_URL='mysql://rock_control_plane:password@tcp(127.0.0.1:3306)/rock_control_plane?multiStatements=true'
```

可选连接池配置：

```bash
export ROCK_CONTROL_PLANE_DATABASE_MAX_OPEN_CONNS=25
export ROCK_CONTROL_PLANE_DATABASE_MAX_IDLE_CONNS=5
export ROCK_CONTROL_PLANE_DATABASE_CONN_MAX_LIFETIME_SECONDS=300
export ROCK_CONTROL_PLANE_DATABASE_CONN_MAX_IDLE_TIME_SECONDS=60
```

API 还要求：

```bash
export ROCK_CONTROL_PLANE_HTTP_ADDRESS=':8090'
export ROCK_CONTROL_PLANE_MODE='release'
export ROCK_CONTROL_PLANE_LOG_LEVEL='info'
export ROCK_CONTROL_PLANE_PUBLIC_ORIGIN='http://127.0.0.1:8090'
```

平台使用邮箱注册、密码登录和 HttpOnly Cookie 会话，不接受身份 Bearer Token，不再要求 JWT 配置或外部身份提供方。登录及写请求必须携带与公开访问地址一致的 `Origin` 和 `X-Rock-CSRF: 1`。注册用户不自动获得团队或平台权限，由管理员分配。当前注册不发送邮箱验证码。账号接口见[登录与团队管理设计](../../docs/superpowers/specs/2026-11-02-user-login-team-administration-design.md)。

服务凭据登记还需要 `ROCK_CREDENTIAL_KEYRING_FILE=/absolute/path/credential-keyring.json`，只读挂载给 API；私有 Git 准备也需要 Worker 读取相同 keyring，不能挂载给 Gateway 或用户容器。文件存放独立 AES-256 键和稳定的独立幂等 HMAC 键，权限建议 0600/0640。未配置时登记返回 503，其他功能、凭据元数据查询和撤销仍可用；已配置但无效则拒绝启动。结构、备份和轮换见[凭据存储设计](../../docs/superpowers/specs/2026-10-30-credential-storage-design.md)。

## 迁移

执行独立迁移：

```bash
make controlplane-migrate
```

迁移只创建：

- `users`
- `teams`
- `team_memberships`
- `platform_role_bindings`
- `operations`（迁移 `000002_operation_outbox`）
- `outbox_messages`（迁移 `000002_operation_outbox`）
- `projects`（迁移 `000003_projects`，每个 Team 可登记多个 Git 仓库）
- `workspaces`（迁移 `000004_workspaces`，固定项目、Owner、来源 Commit、工作分支与镜像 digest）
- `users.resource_username`（迁移 `000004_workspaces`，不依赖 Email 或展示名）
- `development_environments`、`development_environment_versions` 和 `workspaces.environment_version_id`（迁移 `000005_development_environments`）
- `projects.config_version` 和 `projects.default_environment_version_id`（迁移 `000006_project_default_environment`）
- `workspaces.runtime_details`、Outbox 租约字段（迁移 `000007_workspace_runtime`）
- `workspace_access_tickets`、`workspace_access_sessions`（迁移 `000008_workspace_access`，仅保存访问凭据摘要）
- Workspace 生命周期约束与访问代次（迁移 `000009_workspace_lifecycle`）
- `user_ssh_keys`、环境版本 `ssh_user` 和公钥审计类型（迁移 `000010_workspace_ssh`）
- `development_environment_checks` 和镜像检查命令/事件类型（迁移 `000011_environment_checks`）
- `development_environment_builds` 和镜像构建命令/事件类型（迁移 `000012_environment_builds`）
- `credentials`、加密秘密材料与登记/撤销审计类型（迁移 `000013_credentials`）
- Project 仓库凭据引用和 Workspace 创建快照（迁移 `000014_project_git_credentials`）
- 不可变开发环境版本的 Registry 凭据授权引用（迁移 `000015_environment_registry_credentials`）
- 镜像构建的发布凭据与输出仓库快照（迁移 `000016_environment_publish_credentials`）
- 个人模型供应商、固定工具配置、兼容性检查和 Workspace 模型绑定（迁移 `000017_ai_models`）
- 密码账号、持久化浏览器会话和用户创建审计类型（迁移 `000018_user_login`）

迁移目录为 `backend/controlplane/migrations`，不会执行 `backend/migrations` 中的旧迁移。专用数据库中的迁移版本表也与旧服务隔离。

## 一次性初始化

空 schema 必须通过一次性命令建立首个治理主体。Bootstrap 只用于首次初始化；后续 Team 和 Membership 变更通过下文的命令 API 执行。

创建 `/secure/path/bootstrap.json`：

```json
{
  "user": {
    "id": "11111111-1111-4111-8111-111111111111",
    "email": "platform-admin@example.com",
    "display_name": "Platform Admin",
    "resource_username": "platform-admin"
  },
  "team": {
    "id": "22222222-2222-4222-8222-222222222222",
    "slug": "platform-team",
    "name": "Platform Team"
  },
  "platform_admin": true,
  "grant_reference": "initial-governance-bootstrap"
}
```

`user.id` 是平台内部用户 UUID。将初始管理员密码放入权限为 0600 的 `/secure/path/admin-password.txt`，执行：

```bash
cd backend
go run ./cmd/controlplane-bootstrap -manifest /secure/path/bootstrap.json -password-file /secure/path/admin-password.txt
```

命令仅在四张身份/团队表全部为空时成功，在一个事务中创建 User、密码账号、Team、admin Membership 和可选 `platform_admin` Binding；密码账号写入失败也会回滚治理主体。`resource_username` 可选；省略时由 User UUID 稳定生成，不会从 Email 或展示名推导。任一表已有记录时会拒绝再次执行。初始化后应删除部署 Job 和初始密码输入材料；后续权限变更通过管理 API 执行。

## 启动与验证

运行测试和构建：

```bash
make controlplane-test
make controlplane-build
```

启动 API：

```bash
make controlplane-run
```

同一进程在 `http://127.0.0.1:8090/login` 提供独立登录页，在 `/register` 提供邮箱注册页。登录后可以查询当前用户、有效团队、团队上下文、团队项目和项目 Workspace，并提交团队/成员关系、项目与 Workspace 命令。会话秘密只存于 HttpOnly Cookie，写命令每次生成新的 `Idempotency-Key`。

**可选隔离试用**：配置 `ROCK_HEADLAMP_URL` 后，`GET /v1/me` 返回 `data.headlamp: true`，`GET /v1/auth/registration` 返回 `data.enabled: false`，不允许自助注册。`/headlamp/` 仅接受 Rock 登录会话，按 `ROCK_HEADLAMP_TOKEN_FILE` 指定的文件使用共享身份，不能按团队隔离。未启用时该路径为 404，自助注册恢复。详见 [Helm 配置和撤销](../../charts/rock/README.md#可选-headlamp)。

健康检查：

```bash
curl http://127.0.0.1:8090/healthz
curl http://127.0.0.1:8090/readyz
```

身份查询：

```bash
export CONTROL_PLANE_ORIGIN='http://127.0.0.1:8090'
export CONTROL_PLANE_COOKIE='/secure/path/rock-session.cookies'

# login.json contains email and password; both files must have mode 0600.
curl -c "$CONTROL_PLANE_COOKIE" \
  -H "Origin: $CONTROL_PLANE_ORIGIN" -H 'X-Rock-CSRF: 1' \
  -H 'Content-Type: application/json' --data-binary @/secure/path/login.json \
  "$CONTROL_PLANE_ORIGIN/v1/auth/login"

curl -b "$CONTROL_PLANE_COOKIE" -H "Origin: $CONTROL_PLANE_ORIGIN" -H "X-Rock-CSRF: 1" \
  http://127.0.0.1:8090/v1/me

curl -b "$CONTROL_PLANE_COOKIE" -H "Origin: $CONTROL_PLANE_ORIGIN" -H "X-Rock-CSRF: 1" \
  http://127.0.0.1:8090/v1/me/teams
```

团队上下文查询必须同时提供路径团队 UUID 和匹配的 active team header：

```bash
export ACTIVE_TEAM_ID='22222222-2222-4222-8222-222222222222'

curl -b "$CONTROL_PLANE_COOKIE" -H "Origin: $CONTROL_PLANE_ORIGIN" -H "X-Rock-CSRF: 1" \
  -H "X-Active-Team-Id: $ACTIVE_TEAM_ID" \
  "http://127.0.0.1:8090/v1/teams/$ACTIVE_TEAM_ID/context"
```

注册不能指定团队或角色。团队访问始终由控制面数据库中的当前有效 Membership 决定，平台角色不会隐式产生团队成员关系。

列出当前团队的工程项目，以及登记 HTTPS Git 仓库：

```bash
curl -b "$CONTROL_PLANE_COOKIE" -H "Origin: $CONTROL_PLANE_ORIGIN" -H "X-Rock-CSRF: 1" \
  -H "X-Active-Team-Id: $ACTIVE_TEAM_ID" \
  "http://127.0.0.1:8090/v1/teams/$ACTIVE_TEAM_ID/projects"

curl -X POST "http://127.0.0.1:8090/v1/teams/$ACTIVE_TEAM_ID/projects" \
  -b "$CONTROL_PLANE_COOKIE" -H "Origin: $CONTROL_PLANE_ORIGIN" -H "X-Rock-CSRF: 1" \
  -H "X-Active-Team-Id: $ACTIVE_TEAM_ID" \
  -H "Idempotency-Key: register-payments-api-001" \
  -H 'Content-Type: application/json' \
  -d '{"slug":"payments-api","name":"Payments API","repository_url":"https://github.com/acme/payments-api.git","default_branch":"main","description":"支付服务仓库"}'
```

Team `developer` / `admin` 与有效 `platform_admin` 可以创建项目；团队成员可读取所属团队的项目。项目创建只登记规范化 HTTPS 地址，不会访问远端仓库、验证凭据或创建 Workspace。创建命令在同一事务写入 Operation、Project 和 Outbox 记录。

### 项目默认开发环境

项目查询返回 `config_version`（初始为 1）和可空的 `default_environment_version_id`。Team admin 或显式平台作用域的 platform admin 可以固定或清除项目默认版本。版本必须属于本 Team 的环境或平台预置环境。

```text
PATCH /v1/teams/:team_id/projects/:project_id/default-environment
```

请求沿用登录 Cookie、Origin/CSRF、`Idempotency-Key` 和 Team scope；Team 成员作用域必须携带匹配的 Team header。body 示例：

```json
{"expected_version":1,"environment_version_id":"66666666-6666-4666-8666-666666666666"}
```

清除默认值必须显式发送 `"environment_version_id":null`，省略字段返回 `400 INVALID_COMMAND`。成功只返回 Operation UUID，并在同一事务内更新 Project、递增 `config_version`、写入 `project.default_environment_updated` Outbox 事件。过期配置版本返回 `409 CONCURRENT_MODIFICATION`；不存在或跨团队 Project 返回 `404 PROJECT_NOT_FOUND`，不可见版本返回 `404 DEVELOPMENT_ENVIRONMENT_VERSION_NOT_FOUND`。

Web 验证台在“工程项目 → 项目配置”提供设置和清除入口。创建 Workspace 会自动选中项目默认的确定版本，也允许用户切换到其他版本或直接镜像。

## 服务凭据

Web 验证台“服务凭据”提供 Git HTTPS、镜像仓库和模型 API Key 登记、元数据查询与撤销。API 路径：

```text
GET  /v1/teams/:team_id/credentials
POST /v1/teams/:team_id/credentials
POST /v1/teams/:team_id/credentials/:credential_id/revoke
```

登记字段为 `name`、`kind`（`git_https` / `registry` / `model_api_key`）、`endpoint`、`username`、`secret`；模型凭据的用户名为空。Git/Registry Endpoint 为 HTTPS origin，模型允许 base path，禁止 URL 内嵌认证、query 和 fragment。撤销 body 为 `{}`。写入遵循现有幂等命令规则，成功只返回 Operation UUID。

Team developer/admin 可登记自己的凭据；成员只看自己的元数据，Team admin 可查看和撤销本 Team 的凭据；显式 platform admin 可执行管理命令但不隐式获得 Team 列表权限。不存在明文读取接口。撤销清空当前数据库密文，不撤销供应商端令牌。登记不验证服务连通性。私有 Git 准备已接入显式项目授权，私有镜像拉取已接入不可变环境版本授权；个人模型供应商、精确版本配置、异步兼容性检查和 Workspace 显式模型授权已实现，详见[模型运行时设计](../../docs/superpowers/specs/2026-10-30-model-provider-runtime-design.md)。详见[凭据存储设计](../../docs/superpowers/specs/2026-10-30-credential-storage-design.md)。

### 项目仓库授权

```text
PATCH /v1/teams/:team_id/projects/:project_id/repository-credential
{"expected_version":1,"credential_id":"<UUID>"}
```

Team admin 或显式 platform admin 只能绑定自己拥有、同 Team、有效且匹配仓库 HTTPS origin 的 Git 凭据。该动作授权本项目有效开发成员创建空间时使用。解除授权显式传 null，省略字段拒绝，共用项目配置版本。Web“项目配置 → 仓库访问授权”提供选择和授权确认。

Worker 需要 `ROCK_WORKSPACE_GIT_HELPER_IMAGE` 指定管理员维护的可信 Git 镜像，不能使用用户开发镜像处理秘密值。Worker 解析内容 ID，在只读根目录、tmpfs 和受限临时容器内拉取；删除秘密和容器后才启动 IDE。新空间固定创建时的凭据引用，队列中的空间遇到改绑或撤销会失败，不能自动换用新凭据。恢复已有空间不拉代码。详见[私有 Git 设计](../../docs/superpowers/specs/2026-10-30-private-git-workspace-design.md)。

## Workspace 权威记录

Workspace 创建命令先持久化 `requested` 记录与事件。独立 Docker Worker 准备镜像、持久卷与 HTTPS Git 代码，并检查 IDE/SSH 服务；私有仓库通过上文项目授权准备。调用者传入确定的完整来源 Commit，环境来自固定版本、直接镜像引用或项目默认版本。启用独立 Web IDE 网关后，满足权限及运行条件的空间返回 `ide_available=true`；`ssh_available` 独立反映 SSH 网关与公钥同步状态，`connections_available` 为任一入口可用。

长期 Worker 在独立后台循环持续检查 `ready` 空间，正常间隔 30 秒；观察超过 90 秒后 API 和网关拒绝连接。GET 的顶层 `health` 返回 `healthy`、`degraded`、`unknown` 或 `stale`，与生命周期 `status` 分开。IDE/SSH 按对应服务的检查结果独立开放；故障或检查过期会撤销旧连接凭据，恢复后需重新连接。健康检查不运行项目测试，不修改用户代码或重建资源，不增加 Workspace 配置版本。详见[健康检查设计](../../docs/superpowers/specs/2026-10-29-workspace-health-design.md)。

列出项目下的开发空间：

```bash
export PROJECT_ID='44444444-4444-4444-8444-444444444444'

curl -b "$CONTROL_PLANE_COOKIE" -H "Origin: $CONTROL_PLANE_ORIGIN" -H "X-Rock-CSRF: 1" \
  -H "X-Active-Team-Id: $ACTIVE_TEAM_ID" \
  "http://127.0.0.1:8090/v1/teams/$ACTIVE_TEAM_ID/projects/$PROJECT_ID/workspaces"
```

创建请求默认由当前用户作为 Owner。`source_commit` 必须为完整 SHA-1 或 SHA-256；`image_reference` 必须使用 `name@sha256:<64位小写十六进制>`。同一项目中的非回收 Workspace 不可共用工作分支；资源名由服务端生成为 `rock-{project-slug}-{resource-username}-{6位随机后缀}`，备注只写平台数据库。

`GET /v1/teams/:team_id/workspace-owners` 返回当前有效的团队 `developer` / `admin`，用于选择 Workspace Owner。创建请求可以传 `owner_user_id`；省略时默认当前用户。无论通过页面还是直接调用 API，服务端都会在创建事务内重新确认目标用户有效且仍是团队 developer/admin。

```bash
curl -X POST "http://127.0.0.1:8090/v1/teams/$ACTIVE_TEAM_ID/projects/$PROJECT_ID/workspaces" \
  -b "$CONTROL_PLANE_COOKIE" -H "Origin: $CONTROL_PLANE_ORIGIN" -H "X-Rock-CSRF: 1" \
  -H "X-Active-Team-Id: $ACTIVE_TEAM_ID" \
  -H "Idempotency-Key: create-workspace-001" \
  -H 'Content-Type: application/json' \
  -d '{"source_branch":"main","source_commit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","work_branch":"workspace/payments-api","image_reference":"registry.example.com/team/dev@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","note":"接口联调"}'
```

修改备注使用读取到的 `version`，只改变 Workspace 平台记录，不触发运行时动作；空字符串用于清空备注：

```bash
export WORKSPACE_ID='55555555-5555-4555-8555-555555555555'

curl -X PATCH "http://127.0.0.1:8090/v1/teams/$ACTIVE_TEAM_ID/projects/$PROJECT_ID/workspaces/$WORKSPACE_ID/note" \
  -b "$CONTROL_PLANE_COOKIE" -H "Origin: $CONTROL_PLANE_ORIGIN" -H "X-Rock-CSRF: 1" \
  -H "X-Active-Team-Id: $ACTIVE_TEAM_ID" \
  -H "Idempotency-Key: update-workspace-note-001" \
  -H 'Content-Type: application/json' \
  -d '{"expected_version":1,"note":"准备联调"}'
```

成功写入 Operation、Workspace 与 Outbox 记录使用同一事务，Operation 的目标用户记录 Workspace Owner。重复工作分支返回 `409 WORKSPACE_BRANCH_ALREADY_ACTIVE`；Owner 不再具备有效 developer/admin 成员资格时返回 `403 WORKSPACE_OWNER_NOT_ELIGIBLE`；版本过期返回 `409 CONCURRENT_MODIFICATION`。命令成功表示请求已接受，运行结果单独记录。

### Workspace Worker 与失败重试

本地启用：`make controlplane-dev-worker-up`。普通 `make controlplane-dev-up` 保持只启动 API 和数据库；Worker 持有 Docker socket，API 不持有。部署时使用独立进程，环境变量仅需数据库配置：

```bash
cd backend
CGO_ENABLED=0 go build -o /path/to/controlplane-worker ./cmd/controlplane-worker
/path/to/controlplane-worker -docker-socket /var/run/docker.sock -namespace rock-local
```

Worker 和 Docker 宿主机、工作镜像需要兼容的 Linux CPU 架构。镜像需具备 Git、`/bin/sh`、HTTPS CA、`chown`、可写的 `/tmp`、正常启动的 Web IDE 与 SSH 服务。Worker 根据环境版本使用固定启动参数、运行用户、端口和健康路径，不为 Workspace 发布宿主机端口。直接镜像方式使用环境配置默认值。

GET Workspace 的 `runtime` 包含阶段、错误码、后端/卷/实例标识、四项就绪检查与观察时间。ready 只在代码、卷、IDE 健康和 SSH 服务均实际通过时写入。失败原子写 failed 和对应 Outbox 的稳定错误码，保留卷；Worker 不保存原始 Docker/Git 错误文本到 API 或 Outbox。

```text
POST /v1/teams/:team_id/projects/:project_id/workspaces/:workspace_id/retry
{"expected_version":3}
```

重试沿用身份、Team scope 与幂等键。仅 failed Workspace 的 Owner 或管理员可执行，其他开发者返回 `403 WORKSPACE_OWNER_REQUIRED`；非 failed 返回 `409 WORKSPACE_STATE_CONFLICT`；版本过期返回 `409 CONCURRENT_MODIFICATION`。重试保留 Workspace UUID、镜像版本、代码起点及持久卷，新增幂等 Operation 和原失败动作对应的事件。Web 验证台展示阶段、失败原因和重试入口。

运行时 Worker 支持租约过期接管、令牌校验和 Workspace 独占执行锁，重复运行复用归属匹配的资源、保留已有文件。Worker 数据库连接池至少为 3，以支持独立连接的执行锁和租约续约。SSH 公钥与网关已实现，连接镜像约定见下文。实现细节见 [Docker 运行时设计](../../docs/superpowers/specs/2026-10-27-workspace-docker-runtime-design.md)。

### Workspace 暂停、恢复与回收

```text
POST /v1/teams/:team_id/projects/:project_id/workspaces/:workspace_id/pause
POST /v1/teams/:team_id/projects/:project_id/workspaces/:workspace_id/resume
POST /v1/teams/:team_id/projects/:project_id/workspaces/:workspace_id/recycle
{"expected_version":3}
```

沿用身份、Team header、Owner/管理员权限及幂等键。暂停仅允许 ready，恢复仅允许 paused，回收允许 ready/paused/failed。命令受理即进入 pausing/resuming/recycling，Worker 完成后分别进入 paused/ready/recycled；失败为 failed，retry 重试原动作。Operation 成功表示受理，不表示资源操作已经完成。

暂停停止进程并保留原容器和卷；恢复启动原容器，重新检查服务，不重新检出或重置 Git。回收释放容器、准备容器和独立网络，保留 `/workspace` 卷、未提交文件、固定版本与备注，完成后释放工作分支占用。实例内未写入卷的定制会随回收删除；recycled 暂不支持恢复，也没有卷删除接口。

命令事务轮换访问代次并撤销 IDE 票据和会话。恢复后需要重新打开 Web IDE，旧会话不能复活。Web 验证台提供状态对应按钮、回收确认及自动刷新。详见 [生命周期设计](../../docs/superpowers/specs/2026-10-28-workspace-lifecycle-design.md)。

### Web IDE 连接

```text
POST /v1/teams/:team_id/projects/:project_id/workspaces/:workspace_id/ide-ticket
```

使用登录 Cookie、Origin/CSRF 和匹配 Team header，仅 Owner 或有效 Team admin 可签发最长 45 秒的一次性连接票据；不要求幂等键。前端将票据通过 POST 表单提交到返回 URL，Gateway 生成 HttpOnly 会话并跳转到 IDE。IDE 会话最长 30 分钟，且不超过签发时登录会话的到期时间；每次请求复核权限，WebSocket 定期复核。票据不应放入 URL 或应用日志。

API 与 Gateway 配置相同的环境变量：

```bash
export ROCK_CONTROL_PLANE_PUBLIC_ORIGIN='https://rock.example.com'
export ROCK_WORKSPACE_URL_TEMPLATE='https://{workspace_id}.ide.example.net'
export ROCK_WORKSPACE_NAMESPACE='rock-production'
```

Gateway 运行 `cmd/controlplane-gateway`，仅需数据库配置与上述公开地址；不需要 JWT 公钥或 Docker socket。Worker 使用同一 namespace，并通过 `-gateway-container` 指定带 namespace 与 `rock.controlplane.role=gateway` 标签的网关容器。正式入口需 wildcard DNS/TLS 和支持 WebSocket 的反向代理；API 与 IDE 必须使用隔离域名。

本地使用 `make controlplane-dev-worker-up`，控制台为 `http://127.0.0.1:8090`，每个 Workspace 为 `<uuid>.localhost:8093`。无票据/会话、跨空间、无权限、非 ready 都不能访问。详见 [Web IDE 网关设计](../../docs/superpowers/specs/2026-10-28-workspace-web-ide-gateway-design.md)。

### SSH 公钥与终端连接

```text
GET /v1/me/ssh-keys
POST /v1/me/ssh-keys
{"name":"开发笔记本","public_key":"ssh-ed25519 AAAA..."}
POST /v1/me/ssh-keys/:key_id/revoke
{}
GET /v1/teams/:team_id/projects/:project_id/workspaces/:workspace_id/ssh-connection
```

公钥接口只管理调用者自己的记录，使用身份认证；写入沿用幂等键、Operation 和事务 Outbox。支持 Ed25519、ECDSA 和至少 3072 位 RSA，拒绝私钥、证书、公钥选项与多个公钥。撤销保留审计记录，不能重新登记同一指纹。

环境版本可设置 `ssh_user`（例如 coder），同时遵守持久化主机密钥与 authorized_keys 文件约定。为空的旧版本不会自动启用 SSH。Worker 同步有效公钥后，Owner 或 Team admin 可从页面获取严格校验主机公钥的配置和连接命令。公钥登记后等待同步并重新查询；私钥留在本机。网关只允许到指定 Workspace SSH 端口的跳板连接，撤销公钥/成员关系、暂停或回收会终止连接。

本地 SSH 网关为 `127.0.0.1:2223`，新环境版本 **4.143.1-ssh** 支持真实连接；已有版本保持固定。详细配置、镜像约定、权限和已知边界见 [SSH 连接设计](../../docs/superpowers/specs/2026-10-28-workspace-ssh-design.md)。

## 开发环境与镜像版本

可从可见的固定基础版本构建新镜像并保存版本：POST `/v1/teams/:team_id/development-environments/:environment_id/builds`（平台目录使用 `/v1/development-environments/:environment_id/builds`），body 为 `{"source_version_id":"<UUID>","name":"v1-custom","script":"<公开安装脚本>"}`，要求 Idempotency-Key。对应团队 GET 路径返回最近十次构建、阶段和结果。创建者 developer 或管理员维护团队目录；平台目录仅限 platform admin。同一环境同时最多一个构建，成功后按发布 digest 追加不可变版本，失败不产生版本。输入脚本是公开配置，不接受密码或 Token。

API 和 Worker 的 `ROCK_ENVIRONMENT_IMAGE_REGISTRY_PREFIX` 配置相同的管理员输出仓库前缀，Worker 也支持 `-image-registry-prefix`。团队 GET `/v1/teams/:team_id/development-environment-build-settings` 返回非秘密的 `registry_prefix`，构建记录固定受理时目标；配置变化后使用 `ENVIRONMENT_BUILD_REGISTRY_CHANGED` 失败，需重新提交。本地 runtime profile 启动 `127.0.0.1:15000` Registry。构建使用全新临时容器及独立网络，不挂载现有 Workspace 或平台凭据；成功保存版本不等于通过镜像契约检查。

团队构建 body 可追加 `publish_credential_id`，显式授权发起者自己的有效 Registry 凭据用于输出推送及新版本后续拉取。要求同 Team、匹配输出 origin，并在受理、执行、推送解密及完成入库时复核；不指定时匿名发布。新版本绑定本次发布凭据，不继承基础镜像凭据。平台预置构建不接受团队发布凭据。撤销阻止后续发布，失败不保存版本。Workspace 自动快照和完整构建输出尚未实现。详见 [镜像构建设计](../../docs/superpowers/specs/2026-10-30-environment-image-build-design.md)及[私有 Registry 设计](../../docs/superpowers/specs/2026-10-30-private-registry-design.md)。

版本登记后可在 Web 页面点击“检查镜像”。POST `/v1/development-environment-versions/:version_id/checks` 用于平台版本；团队版本使用 `/v1/teams/:team_id/development-environment-versions/:version_id/checks`。body 为 `{}`，要求 Idempotency-Key。有效团队成员可通过对应团队 GET 路径读取最近十次结果。同一版本已有检查时返回 409。Operation 表示受理，独立记录表示 pending/running/passed/failed。

检查使用固定镜像、空卷和禁用网络的临时容器，验证 IDE/SSH、基础工具、目录权限、SSH 用户存在性及声明的 AI 工具可执行文件；回收完成才可通过。不执行项目测试、不导出用户工作区，也不验证模型连接。详见[镜像检查设计](../../docs/superpowers/specs/2026-10-29-environment-image-check-design.md)。迁移 `000011_environment_checks` 新增检查记录并扩展命令和事件类型；已有检查命令后不支持直接回滚此迁移。

环境目录提供平台预置（`scope=platform`）与团队自定义（`scope=user`）两类。自定义环境记录创建者，并在所属 Team 内共享。有效成员读取当前 Team 的自定义环境和平台预置环境：

```text
GET /v1/teams/:team_id/development-environments
GET /v1/teams/:team_id/development-environments/:environment_id/versions
GET /v1/teams/:team_id/development-environment-versions/:version_id
```

读取需要与路径一致的 `X-Active-Team-Id` 和有效 Membership。跨团队环境与版本返回 404。

团队 developer/admin 可登记自定义环境；仅创建者、Team admin 或 platform admin 可追加版本。平台预置只能由 platform admin 在平台作用域维护：

```text
POST /v1/teams/:team_id/development-environments
POST /v1/teams/:team_id/development-environments/:environment_id/versions
POST /v1/development-environments
POST /v1/development-environments/:environment_id/versions
```

写请求沿用登录 Cookie、Origin/CSRF、`Idempotency-Key` 和 Operation 响应。团队命令携带 Team header；平台命令不携带 Team header。环境创建 body 为 `{"slug":"go-ide","name":"Go IDE","description":"团队开发环境"}`。环境标识在所属范围内唯一，版本名称在同一环境内唯一，版本只追加，不支持覆盖。

版本登记 body 示例：

```json
{
  "name": "v1.0.0",
  "image_reference": "registry.example.com/team/go-ide@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "ide_port": 8080,
  "ide_path": "/",
  "healthcheck_path": "/healthz",
  "ssh_port": 22,
  "run_user": "1000:1000",
  "startup_command": ["/usr/local/bin/start-ide", "--workspace", "/workspace"],
  "ai_tools": ["claude_code", "codex"]
}
```

省略端口、路径、运行用户时使用上述默认值；`startup_command` 是参数数组，不按 shell 字符串解析。镜像必须带完整 SHA-256 digest；IDE 与 SSH 端口不能相同。工具列表只记录镜像声明，不代表工具已安装或模型已连接。版本 GET 返回固定配置、创建者、时间和 `status=registered`。

团队版本可追加可选 `registry_credential_id`，显式授权团队使用此版本拉取私有镜像、执行镜像契约检查及构建衍生版本。只能绑定维护者自己的有效 Registry 凭据，要求同 Team、匹配 HTTPS Registry origin，且凭据创建者仍有开发权限；平台预置版本不允许绑定团队凭据。引用不可修改，轮换需登记新版本。Worker 内部复核当前事件租约后解密，通过本机 Docker Engine 认证 header 拉取，不把秘密交给用户容器。撤销后新请求返回 `404 CREDENTIAL_NOT_FOUND`，排队消费失败使用 `REGISTRY_CREDENTIAL_UNAVAILABLE`；已有空间恢复不拉镜像。Docker Engine 负责 TLS 信任。详见[私有 Registry 设计](../../docs/superpowers/specs/2026-10-30-private-registry-design.md)。

创建 Workspace 时可用 `environment_version_id` 替代 `image_reference`，二者互斥。均未提供时，在创建事务内解析项目默认版本；项目未配置默认值则返回 `400 PROJECT_DEFAULT_ENVIRONMENT_REQUIRED`。显式选择优先于项目默认。服务端核对版本可见范围，保存版本 UUID 和该版本的镜像 digest。追加环境版本、修改或清除项目默认配置不会改变已有 Workspace；幂等重试也返回原 Operation，不重新解析默认值。历史直接传 digest 的调用继续可用，返回的版本引用为 null。

环境与版本命令各自产生同事务 Operation 和 Outbox。重复标识返回 `409 DEVELOPMENT_ENVIRONMENT_SLUG_EXISTS`，重复版本返回 `409 DEVELOPMENT_ENVIRONMENT_VERSION_EXISTS`，非创建者/管理员追加返回 `403 DEVELOPMENT_ENVIRONMENT_OWNER_REQUIRED`，不可见的版本返回 `404 DEVELOPMENT_ENVIRONMENT_VERSION_NOT_FOUND`。目录登记不构建镜像、不检查 registry/IDE 就绪；启用 Worker 后，创建 Workspace 时执行实际准备与检查。

## 团队和成员关系命令

所有写命令要求恰好一个非空的 `Idempotency-Key`。同一 actor 使用相同 key 重试等价请求时，服务返回原始 Operation；同一 key 用于不同命令或不同 payload 时返回 `409 OPERATION_IDEMPOTENCY_CONFLICT`。缺失、重复、空白或包含首尾空白的 key 返回 `400 IDEMPOTENCY_KEY_REQUIRED`。

每个成功命令只返回 Operation UUID：

```json
{
  "data": {
    "operation_id": "33333333-3333-4333-8333-333333333333"
  },
  "request_id": "..."
}
```

成功的 Team 或 Membership 变更、`operations` 记录和对应的 `outbox_messages` 记录在一个本地数据库事务中持久化。独立 Worker 仅消费 `workspace.requested`，治理与目录等其他事件继续作为持久交接记录保留，不会被发送。

创建 Team 仅限 active `platform_admin`，使用平台 scope，不需要也不会创建 Team Membership：

```bash
curl -X POST http://127.0.0.1:8090/v1/teams \
  -b "$CONTROL_PLANE_COOKIE" -H "Origin: $CONTROL_PLANE_ORIGIN" -H "X-Rock-CSRF: 1" \
  -H "Idempotency-Key: create-platform-team-001" \
  -H 'Content-Type: application/json' \
  -d '{"slug":"platform-team","name":"Platform Team"}'
```

授予或撤销 Membership 可由 active `platform_admin`（平台 scope）执行，也可由目标 Team 的 active `admin` Membership 执行。Team admin 必须提供与路径 UUID 相同的 `X-Active-Team-Id`；平台 admin 不会因该 header 获得或模拟 Membership。

```bash
export ACTIVE_TEAM_ID='22222222-2222-4222-8222-222222222222'

curl -X POST "http://127.0.0.1:8090/v1/teams/$ACTIVE_TEAM_ID/memberships" \
  -b "$CONTROL_PLANE_COOKIE" -H "Origin: $CONTROL_PLANE_ORIGIN" -H "X-Rock-CSRF: 1" \
  -H "Idempotency-Key: grant-developer-001" \
  -H "X-Active-Team-Id: $ACTIVE_TEAM_ID" \
  -H 'Content-Type: application/json' \
  -d '{"user_id":"11111111-1111-4111-8111-111111111111","role":"developer"}'

export MEMBERSHIP_ID='33333333-3333-4333-8333-333333333333'

curl -X POST "http://127.0.0.1:8090/v1/teams/$ACTIVE_TEAM_ID/memberships/$MEMBERSHIP_ID/revoke" \
  -b "$CONTROL_PLANE_COOKIE" -H "Origin: $CONTROL_PLANE_ORIGIN" -H "X-Rock-CSRF: 1" \
  -H "Idempotency-Key: revoke-membership-001" \
  -H "X-Active-Team-Id: $ACTIVE_TEAM_ID" \
  -H 'Content-Type: application/json' \
  -d '{"expected_version":1}'
```

命令校验错误返回 `400 INVALID_COMMAND`。授权失败返回 `403 PLATFORM_ROLE_REQUIRED` 或 `403 TEAM_ADMIN_REQUIRED`；不存在或不可用的对象分别返回 `404 USER_NOT_FOUND`、`403 USER_INACTIVE`、`404 TEAM_NOT_FOUND`；并发和状态冲突返回 `409 TEAM_SLUG_ALREADY_EXISTS`、`MEMBERSHIP_ALREADY_ACTIVE`、`MEMBERSHIP_NOT_ACTIVE` 或 `CONCURRENT_MODIFICATION`。所有错误使用控制面 envelope 并包含 `request_id`，不返回数据库或 token 细节。
