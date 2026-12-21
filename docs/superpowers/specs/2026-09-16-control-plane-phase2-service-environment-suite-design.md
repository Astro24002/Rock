# Rock 控制面阶段 2：Service 与固定 Environment 套件

## 状态

本文定义独立控制面在 Phase 1 之后的第一条交付领域纵切，并按**降低学习成本**收口：用户只需理解三个词，本阶段只新增一条写命令。

实现仍是模块化单体、单一控制面数据库。不导入、调用、迁移或检查已移除的旧应用、旧 API、旧认证、旧流水线、旧制品或旧数据库。

## 用户模型

用户需要记住的全部词汇：

```text
团队 Team
  └── 服务 Service     你要交付的东西，彼此独立
  └── 环境 Environment 每个团队固定有 dev / staging / prod
```

主路径只有一句话：**进团队，创建服务，以后把它发到 dev、staging 或 prod。**

刻意不进入用户主路径的概念（控制面内部保留，API 不拿来教用户）：

- `purpose`、套件物化、Operation、Outbox、幂等键、`config_version`、平台角色与团队角色的区分细节
- Application、调用图、制品、部署、审批、CI

本阶段用户在界面或 API 上手要做的新事情只有一件：管理员创建一个服务。环境不能创建、不能删除、不能改名；创建团队时自动出现。

## 产品上下文

Rock 是应用交付平台；CI 是后续能力，不是产品中心。控制面继续作为权威治理层。

已锁定的不变量：

1. 一等公民是相互独立的 Service。调用关系图是以后的派生投影，不授权、不拥有、不发布。
2. 每个 Service 恰好属于一个 Team。第一版禁止跨团队共享所有权，禁止更改 `team_id`。
3. Environment 是 Team 私有的固定套件。Service 只能部署到其所属 Team 的 Environment。
4. Service slug 与 Environment slug 在 Team 内唯一；全局唯一标识是 UUID。
5. JWT 只证明身份；团队请求必须显式 `X-Active-Team-Id`；平台角色不是 Team Membership；写命令走 Operation 与同事务 Outbox。
6. 用户可感知的环境只有 `dev` / `staging` / `prod`。purpose 由 slug 决定，不出现在本阶段查询响应中。

## 目标

阶段 2 交付后，控制面必须证明：

1. 每个成功创建的 Team（含 bootstrap）在同一事务中拥有恰好三个 Environment：`dev`、`staging`、`prod`。
2. 没有创建、删除、改名、挂起 Environment 的公开 API。
3. Team admin 或 platform_admin 可以在所属 Team 内创建 Service；`developer` 与 `viewer` 不能。
4. Service 创建只需 `slug`；`name` 可省略，默认等于 slug。slug 创建后不可变。
5. 团队成员可以列出本 Team 的 Environment 与 Service。
6. Service 不绑定某个 Environment。
7. 新写命令遵守 Phase 1 的 Operation、幂等与事务内 Outbox 契约；这些机制不进入用户模型。

## 范围

### 包含

- `environments` 与 `services` 权威表及独立迁移。
- 扩展现有 `team.create`：同事务物化固定 Environment 套件。
- 扩展 bootstrap：首个 Team 同样物化套件。
- 一条新写命令：创建 Service。
- Team 范围内的 Environment 与 Service 只读查询。
- 对应 Operation 类型、Outbox 事件和稳定错误码。

### 不包含

- Environment 的任何管理命令（创建、删除、改名、挂起、恢复）。
- Service 改名、挂起、恢复、删除、跨团队搬家。
- 查询响应中的 `purpose`、Operation、Outbox。
- Application / 产品包等聚合发布单元。
- Artifact、Release、Deployment、回滚、执行器。
- RiskAssessment、Approval、异步 Execution。
- Outbox dispatcher、对外事件发布、审计投影。
- CI / Pipeline / Runner。
- 服务调用图。
- 浏览器业务工作台。

挂起环境或服务、改名、按 purpose 审批，全部留给后续规格。本阶段把对象立住，不把状态机教给用户。

## 方案决策

### 环境是家具，不是用户资源

每个 Team 恰好三个 Environment：

| slug | 内部 purpose | 展示名 |
| --- | --- | --- |
| `dev` | `development` | Development |
| `staging` | `staging` | Staging |
| `prod` | `production` | Production |

slug 决定 purpose，请求体不能指定 purpose。套件在创建 Team 的同一事务中物化，bootstrap 使用同一规则。

用户把它们当成三个固定名字，而不是可配置对象。因此本阶段：

- 没有 `POST /environments`
- 没有挂起/恢复
- 查询只返回 `id`、`slug`、`name`、`status`（恒为 `active`）

`purpose` 写入数据库，供后续生产门禁使用，但不出现在本阶段 HTTP 响应里。

### 本阶段只增加「创建服务」

学习成本来自命令数量。Phase 1 已有创建团队与成员变更。Phase 2 只加：

```text
POST /v1/teams/:team_id/services
```

列出服务与环境是只读。改名、挂起不是创建服务所必需，延后。

创建字段尽量少：必填只有 `slug`。`name` 缺省时等于规范化后的 slug。

### Service 独立于 Environment

Service 只归属 Team。它不记录当前环境、副本数或地址。环境中的存在是后续 Deployment 的事实。

### 查询与命令分离

写命令继续只返回 `operation_id`。客户端通过 Team 范围查询读取资源 UUID。用户产品文案应说「已创建」，而不是「提交了一条 Operation」。

### 扩展 `team.create` 的 Outbox

Phase 1 的 `team.create` 成功时写入 `team.created`。本阶段在同一 Operation 上再写 `environment.suite_materialized`，payload 列出三个 Environment 的 UUID 与 slug。

不写三条 `environment.created`，以免与 `(operation_id, event_type)` 唯一约束冲突。套件是原子事实。

## 领域模型

### Environment

`environments` 保存 Team 私有的固定跑道：

| 字段 | 约束 |
| --- | --- |
| `id` | UUID 主键，由控制面生成，不可变。 |
| `team_id` | 非空外键，不可变。 |
| `slug` | 仅允许 `dev`、`staging`、`prod`；Team 内唯一；创建后不可变。 |
| `purpose` | 仅允许 `development`、`staging`、`production`；由 slug 决定；创建后不可变。本阶段不对外返回。 |
| `name` | 展示名，物化时写入 `Development` / `Staging` / `Production`。 |
| `status` | 本阶段恒为 `active`。列存在是为后续挂起规格，本阶段没有变更命令。 |
| `config_version` | 正整数，初始为 1。本阶段不因用户命令递增。 |
| `created_at`, `updated_at` | UTC 时间。 |

不变量：

- 每个 Team 恰好三行，slug 集合必须是 `{dev, staging, prod}`。
- `(team_id, slug)` 唯一。
- 不提供删除。Team 停用后环境仍保留；Phase 0 已拒绝 suspended/disabled Team 的请求范围。

slug 到 purpose：

```text
dev      -> development
staging  -> staging
prod     -> production
```

### Service

`services` 保存 Team 拥有的独立交付单元：

| 字段 | 约束 |
| --- | --- |
| `id` | UUID 主键，由控制面生成，不可变。 |
| `team_id` | 非空外键；恰好一个所属 Team；第一版不可改。 |
| `slug` | 规范化稳定标识，Team 内唯一；创建后不可变、不可复用。 |
| `name` | 展示名；创建时若省略则等于 slug。本阶段没有改名命令。 |
| `status` | 本阶段恒为 `active`。列存在是为后续挂起规格。 |
| `config_version` | 正整数，初始为 1。 |
| `created_at`, `updated_at` | UTC 时间。 |

不变量：

- `(team_id, slug)` 唯一。即使将来停用，slug 仍被该行占用。
- slug 规则与 Team slug 相同：规范化小写，匹配 `^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`。
- Service 没有 `environment_id`。
- 换 Team 等于新建 Service。

### 对现有 Team 的影响

`teams` 表结构不变。`team.create` 的成功事务从「只写 Team」变为「写 Team + 三行 Environment」。

已存在、没有套件的 Team 必须在本阶段迁移中回填，使「每个 Team 恰好三个 Environment」在部署完成后立即成立。

## 授权

JWT subject 仍是唯一 actor 身份来源。请求体不能覆盖 `actor_user_id`、`team_id` 或角色。本阶段不新增角色。

| 动作 | 谁可以 |
| --- | --- |
| 创建 Team（连带三个环境） | 仍为 active `platform_admin` |
| 创建 Service | active `platform_admin`，或目标 Team 的 active `admin` Membership |
| 列出或读取 Environment / Service | 目标 Team 的当前有效 Membership（`viewer`、`developer`、`admin`） |

用户语言可以更短：

- **管理员**能创建服务
- **成员**能看见本团队的服务和环境
- 环境没有管理员操作

控制面规则不变：

- Team admin 必须使用显式 Team Scope；`X-Active-Team-Id` 必须与路径 Team UUID 相等。
- platform_admin 通过平台 scope 管理任意 active Team，不合成 Team Membership。
- 查询不向无 Membership 的 platform_admin 开放 Team 范围列表。

## 命令 API

写命令要求恰好一个非空 `Idempotency-Key`。同一 actor 使用同一 key 重试等价 payload 时返回原始 Operation；同一 key 用于不同命令类型或不同 payload 时返回 `OPERATION_IDEMPOTENCY_CONFLICT`。成功响应仍为：

```json
{
  "data": {
    "operation_id": "..."
  },
  "request_id": "..."
}
```

### 扩展：创建 Team

```text
POST /v1/teams
```

请求体不变：`slug`、`name`。授权不变：仅 platform_admin。

成功事务必须：

1. 创建 Team，状态 `active`，`config_version = 1`。
2. 插入三个 Environment，UUID 由服务生成，slug/purpose/name 按套件表赋值，状态 `active`，`config_version = 1`。
3. 写入 `team.created`（aggregate = Team UUID）。
4. 写入 `environment.suite_materialized`（aggregate = Team UUID）。
5. 将 Operation `team.create` 标为 `succeeded`。

幂等哈希仍只覆盖命令类型与请求 payload（`slug`、`name`）。slug 冲突时提交 failed Operation，不写 Team、Environment 或 Outbox。

### 创建 Service

```text
POST /v1/teams/:team_id/services
```

```json
{
  "slug": "payments-api",
  "name": "Payments API"
}
```

`name` 可省略。省略或空白时，`name` 等于规范化后的 `slug`。

服务生成 Service UUID。slug 规范化为小写，必须满足 Phase 0 slug 规则，且在该 Team 内唯一。新 Service 状态为 `active`，`config_version = 1`。`team_id` 取自路径，不接受请求体覆盖。

路径 Team 必须存在且为 `active`。Team admin 的 scope Team 必须与路径一致。

事务发出 `service.created`，aggregate 为 Service UUID。

本阶段没有 rename / suspend / resume / delete 路由。

## 查询 API

所有查询要求认证和显式 Team Scope；路径 `:team_id` 必须与 `X-Active-Team-Id` 相等。当前有效 Membership 即可。

响应只返回用户需要识别对象的字段。不返回 `purpose`、Operation、Outbox。

### 列出 Environment

```text
GET /v1/teams/:team_id/environments
```

返回该 Team 的三个 Environment，按 slug 顺序 `dev`、`staging`、`prod`。字段：`id`、`slug`、`name`、`status`。

### 读取 Environment

```text
GET /v1/teams/:team_id/environments/:environment_id
```

目标不属于该 Team 时返回 `ENVIRONMENT_NOT_FOUND`。

### 列出 Service

```text
GET /v1/teams/:team_id/services
```

返回该 Team 的全部 Service，按 slug 稳定排序。字段：`id`、`slug`、`name`、`status`。

### 读取 Service

```text
GET /v1/teams/:team_id/services/:service_id
```

目标不属于该 Team 时返回 `SERVICE_NOT_FOUND`。

## Operation 与 Outbox

本阶段 Operation `type`：

| type | 成功时的权威变更 |
| --- | --- |
| `team.create` | 已有；现额外插入三个 Environment |
| `service.create` | 插入 Service |

`scope_type`：`team.create` 仍为 `platform`；`service.create` 在 Team admin 路径为 `team`，在 platform_admin 路径为 `platform`。成功的 `service.create` 必须带 `team_id`。

Outbox `event_type`：

| event_type | aggregate_type | aggregate_id |
| --- | --- | --- |
| `team.created` | `team` | Team UUID（已有） |
| `environment.suite_materialized` | `team` | Team UUID |
| `service.created` | `service` | Service UUID |

`environment.suite_materialized` payload 不含 secret：

```json
{
  "team_id": "...",
  "environments": [
    {"id": "...", "slug": "dev"},
    {"id": "...", "slug": "staging"},
    {"id": "...", "slug": "prod"}
  ]
}
```

Outbox 唯一约束保持 `(operation_id, event_type)`。本阶段仍不分发 Outbox。期望业务失败提交 failed Operation，不写业务行，不写 Outbox。基础设施错误回滚整个事务。

## Bootstrap

一次性 `controlplane-bootstrap` 在创建首个 User、Team、admin Membership 和可选 `platform_admin` Binding 的同一事务中插入三个 Environment。Environment UUID 由命令生成，不出现在 manifest 中。

空库检查扩展为：原四张身份/团队表以及 `environments`、`services` 必须全部为空。bootstrap 仍然不是 HTTP API，不写 Operation。

## 迁移

新增独立迁移，例如 `000003_service_environment_suite`，只创建：

- `environments`
- `services`

要求：

- `environments.team_id` 与 `services.team_id` 外键指向 `teams.id`。
- `(team_id, slug)` 在两张表上都唯一。
- 不引用旧业务表。

对迁移时已存在的 Team，同一迁移版本必须回填缺失的套件。回填使用数据库生成的 UUID、固定 purpose 映射、`active` 状态和 `config_version = 1`。已有完整套件的 Team 不得重复插入。

不回填 Service。不修改 `operations` / `outbox_messages` 的既有约束。

## 稳定错误码

沿用 Phase 0/1 envelope。本阶段新增的用户能碰到的码尽量少：

| HTTP | Code | 含义 |
| --- | --- | --- |
| 404 | `ENVIRONMENT_NOT_FOUND` | Environment 不存在或不属于路径 Team |
| 404 | `SERVICE_NOT_FOUND` | Service 不存在或不属于路径 Team |
| 409 | `SERVICE_SLUG_ALREADY_EXISTS` | 该 Team 内 slug 已被占用 |

已有码继续使用：`INVALID_COMMAND`、`IDEMPOTENCY_KEY_REQUIRED`、`OPERATION_IDEMPOTENCY_CONFLICT`、`PLATFORM_ROLE_REQUIRED`、`TEAM_ADMIN_REQUIRED`、`TEAM_NOT_FOUND`、`TEAM_ACCESS_DENIED`。

Team 范围查询在缺失 Membership 时仍返回 `TEAM_ACCESS_DENIED`。命令路径对 platform_admin 可返回 `TEAM_NOT_FOUND`。

不引入 `ENVIRONMENT_NOT_ACTIVE`、`SERVICE_NOT_SUSPENDED` 等状态机错误码；本阶段没有这些命令。

## 包边界

在现有控制面模块下新增：

```text
internal/controlplane/environment/   Environment 类型、套件常量
internal/controlplane/service/       Service 类型
```

扩展：

- `command`：`CreateService` DTO 与应用服务；扩展 `CreateTeam` 事务。
- `operation` / `outbox`：`service.create` 与 `environment.suite_materialized`。
- `authorization`：复用 Team admin 与 platform admin 检查。
- `persistence`：新表、事务仓储、既有 Team 的套件回填。
- `httpapi`：创建 Service 与只读查询；不访问 GORM。
- `bootstrap`：同事务写入套件，并扩展空库检查。

`httpapi` 不直接访问 GORM。领域服务不导入 Gin。Service 包不依赖 Environment 包。禁止新增无范围的 `Get(id)` / `List()`。

## 测试策略

实现采用测试驱动顺序。

### 领域

- 套件常量只有三个 slug，且 slug→purpose 映射唯一。
- Service slug 与 Team slug 规则一致；大写、空格、下划线、首尾连字符被拒绝。
- 省略 `name` 时 name 等于 slug。

### 持久化

- 迁移只增加本阶段两张表。
- `(team_id, slug)` 唯一；跨 Team 允许相同 Service slug。
- 创建 Team 的事务写入 1 个 Team + 3 个 Environment + 1 个 succeeded Operation + 2 条 Outbox。
- Team slug 冲突不留下 Environment。
- 既有 Team 回填后恰好三个 Environment，不重复。

### 应用 / HTTP

- 创建 Service 仅 Team admin 或 platform_admin；developer/viewer 得到 `TEAM_ADMIN_REQUIRED`。
- 不存在 Environment 写路由，也不存在 Service rename/suspend/resume 路由。
- 查询需要有效 Membership；不返回 `purpose`。
- 写命令只返回 `operation_id`。
- 幂等重试返回同一 Operation。

### Bootstrap

- 空库事务创建 User、Team、Membership、可选 platform_admin 与三个 Environment。
- `environments` 或 `services` 非空时拒绝。
- manifest 不能指定 Environment。

### 验证

```bash
cd backend && go test -race ./internal/controlplane/...
cd backend && go test ./...
cd backend && go build ./cmd/controlplane ./cmd/controlplane-bootstrap
cd backend && go vet ./...
git diff --check
```

隔离检查对旧包导入和旧表名继续无输出。新表名 `environments` 是控制面表，隔离检查必须区分旧环境表与本规格表。

## 完成条件

1. 每个新 Team（API 与 bootstrap）在同一事务中拥有恰好 `dev` / `staging` / `prod`。
2. 不存在任何 Environment 写 API。
3. 本阶段唯一新增写命令是创建 Service。
4. 仅 Team admin 与 platform_admin 可创建 Service。
5. Service slug 在 Team 内唯一且创建后不可变；创建时可只提供 slug。
6. 查询可列出本 Team 的 Environment 与 Service，且不返回 `purpose`。
7. platform_admin 授权不合成 Team Membership。
8. 既有 Phase 0/1 测试在更新 CreateTeam 期望后仍然通过。
9. 全量测试、race、构建、`go vet`、`git diff --check` 与遗留隔离检查通过。

## 后续工作

后续规格按用户主路径排序，每次只加一个需要学习的动作：

1. **发布到环境**（Phase 3）：把 Service 发到 `dev` / `staging` / `prod`，内容必须是镜像引用。规格见 `2026-09-16-control-plane-phase3-service-deploy-design.md`。
2. 执行器：把已记录的期望镜像真正跑起来。
3. `prod` 的审批；在用户已经会发布之后再教。
4. Artifact / CI，仅当镜像引用不够时引入。
5. Service 改名 / 挂起；Environment 挂起。
6. Web 文案用「团队 / 服务 / 环境」，不展示 Operation 与 purpose。
