# Rock 控制面阶段 3：把服务发到环境

## 状态

本文定义独立控制面在 Phase 2 之后的第二条用户动作：**把已有 Service 发到本 Team 的 `dev` / `staging` / `prod`。**

实现仍是模块化单体、单一控制面数据库。不导入、调用、迁移或检查已移除的旧应用、旧 API、旧认证、旧流水线、旧制品或旧数据库。本阶段依赖 Phase 2 的 Service 与固定 Environment 套件。

用户模型不加第四个名词。部署是动词。发到环境的内容必须是容器镜像引用，不是自由版本号。

## 用户模型

用户需要记住的全部词汇仍是：

```text
团队 Team
  └── 服务 Service
  └── 环境 Environment   固定为 dev / staging / prod
```

主路径到本阶段为止：

```text
1. 进团队
2. 创建服务
3. 把服务发到 dev / staging / prod
```

用户看到的事实是一句话：

> `payments-api` 在 staging 上是 `ghcr.io/org/payments-api:1.4.2`

刻意不进入用户主路径的概念：

- Deployment、Release、Artifact、Execution、purpose
- Operation、Outbox、幂等键、`config_version`
- 审批、回滚命令、金丝雀、调用图、CI

产品文案说「已发布到 staging」，不说「创建了一条 Deployment」。

## 目标

阶段 3 交付后，控制面必须证明：

1. Team 的 `developer` 或 `admin`，以及 `platform_admin`，可以把本 Team 的 Service 发到 `dev`、`staging` 或 `prod`。
2. 请求用环境 slug 和环境镜像引用，不要求用户提供 Environment UUID。
3. `image` 必须是合法容器镜像引用，且必须带 tag 或 digest；不接受裸版本号，不隐含 `:latest`。
4. 每个 Service 在每个 Environment 上最多一个当前镜像。再发一次就是换镜像。
5. `viewer` 只能看当前镜像，不能发。
6. 三个环境同一套发布规则。本阶段没有审批。
7. 控制面只记录期望镜像，不拉取镜像，不调用集群，不分发 Outbox。
8. 写命令遵守 Phase 1 的 Operation、幂等与事务内 Outbox 契约；这些机制不进入用户模型。

## 范围

### 包含

- 每个 Service × Environment 的当前期望镜像。
- 一条新写命令：发布到环境。
- 在既有 Service 查询上展示三个环境的当前镜像。
- 对应 Operation 类型、Outbox 事件和稳定错误码。

### 不包含

- Artifact / 制品库 / 构建产物登记。
- 回滚命令（再发旧镜像就是回滚）。
- 分环境不同权限；`prod` 审批。
- 异步 Execution、执行器、集群、运行时状态、健康检查。
- 发布历史列表 API。
- 挂起服务或环境对发布的新用户动作（本阶段仍拒绝非 active 目标，但不教挂起）。
- 镜像仓库登录、拉取、扫描、签名校验。
- CI。

## 方案决策

### 部署是动词，当前镜像是 Service 上的事实

不把 Deployment 做成用户要管理的一等公民。权威状态是：

```text
这个服务，在这个环境，当前期望镜像是什么
```

查询挂在 Service 上，三个环境各一个 `image`（未发布过则为 `null`）。没有 `GET /deployments`。

### 必须是镜像引用

控制面不登记制品。发布内容是镜像引用本身。

接受：

```text
ghcr.io/org/payments-api:1.4.2
ghcr.io/org/payments-api@sha256:<64 hex>
registry.example.com:5000/team/payments-api:1.4.2
nginx:1.27
```

拒绝：

```text
1.4.2
latest
nginx
https://example.com/app
./app.tar
```

规则：必须有仓库名，以及 tag **或** digest，二者至少其一。省略 tag 不 Implicit `:latest`，以免用户以为「写了仓库名就算发布」。控制面做格式校验，不解析仓库、不拉取、不验证镜像存在。

规范化：trim 空白；host 部分小写；其余按输入保存。规范化后的字符串用于存储、比较和幂等哈希。

### 三个环境同一规则

`developer` 和 `admin` 都能发 `dev` / `staging` / `prod`。审批在用户已经会发布之后再教。

### 相同镜像再发一次

若该 Service 在该 Environment 上的当前镜像已等于请求镜像：提交 succeeded Operation，不改行，不写 Outbox。用户看到成功。不为「已经是这个镜像」发明错误码。

### 控制面记下期望，不执行

本阶段成功表示「控制面接受了这个期望镜像」。谁去集群里真正跑，留给执行器规格。Outbox 事件是后续执行器的入口，本阶段仍不分发。

## 领域模型

### ServiceEnvironmentImage

`service_environment_images` 保存当前期望镜像：

| 字段 | 约束 |
| --- | --- |
| `id` | UUID 主键，由控制面生成。 |
| `team_id` | 非空外键，冗余所属 Team，不可变。 |
| `service_id` | 非空外键，不可变。 |
| `environment_id` | 非空外键，不可变。 |
| `image` | 规范化后的镜像引用，非空。 |
| `config_version` | 正整数；镜像变化时递增，初始为 1。 |
| `created_at`, `updated_at` | UTC 时间。 |

不变量：

- `(service_id, environment_id)` 唯一。一行就是该服务在该环境的当前期望。
- `service_id` 与 `environment_id` 必须属于同一 `team_id`。
- Environment 必须是该 Team 固定套件中的一个。
- 未发布过的组合没有行；查询对该环境返回 `image: null`。
- 不保存发布历史。历史由 Operation / Outbox 承担，不作为用户查询模型。
- 本阶段没有删除命令。换镜像是更新同一行。

Service 与 Environment 表结构不变。Service 仍然没有 `environment_id`。

## 授权

JWT subject 仍是唯一 actor 身份来源。请求体不能覆盖 `actor_user_id`、`team_id` 或角色。本阶段不新增角色。

| 动作 | 谁可以 |
| --- | --- |
| 发布到 `dev` / `staging` / `prod` | 目标 Team 的 active `developer` 或 `admin` Membership，或 active `platform_admin` |
| 查看当前镜像 | 目标 Team 的当前有效 Membership（含 `viewer`） |

用户语言：

- **开发者和管理员**能发布
- **成员**能看见服务在三个环境上的镜像
- 三个环境没有不同权限

控制面规则：

- Team 成员必须使用显式 Team Scope；`X-Active-Team-Id` 必须与路径 Team UUID 相等。
- platform_admin 通过平台 scope 发布到任意 active Team 的 Service，不合成 Membership。
- `viewer` 发布返回 `TEAM_DEVELOPER_REQUIRED`（名称表示至少需要 developer；admin 已满足）。
- 查询仍不向无 Membership 的 platform_admin 开放 Team 范围列表。

## 镜像引用规则

`image` 规范化后必须同时满足：

1. 长度 1–255，无首尾空白。
2. 符合容器镜像引用的常见形状：`[host[:port]/][namespace/]name[:tag][@digest]`。
3. 有 tag 或 digest 之一。digest 仅接受 `sha256:` 后接 64 位小写十六进制。
4. tag 匹配 `^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`。
5. 不含空格、反斜杠、或 `://`。

非法镜像返回 `400 INVALID_COMMAND`，不单开镜像错误码，以免用户多记一个词。

## 命令 API

写命令要求恰好一个非空 `Idempotency-Key`。成功响应仍只含 `operation_id`。

### 发布到环境

```text
POST /v1/teams/:team_id/services/:service_id/deployments
```

路径用 `deployments` 作为动词集合，不表示用户要管理 Deployment 资源。没有 GET/DELETE 该集合。

```json
{
  "environment": "staging",
  "image": "ghcr.io/org/payments-api:1.4.2"
}
```

`environment` 必须是 `dev`、`staging` 或 `prod`。控制面在该 Team 内解析对应 Environment。用户不传 Environment UUID。

`service_id` 必须属于路径 Team，且 Service 为 `active`。Environment 必须属于同一 Team，且为 `active`。

成功事务：

1. 解析 Team、Service、Environment。
2. 规范化并校验 `image`。
3. 若该 Service×Environment 尚无行：插入，`config_version = 1`，写 `service.deployed`。
4. 若已有行且 `image` 不同：更新镜像，递增 `config_version`，写 `service.deployed`。
5. 若已有行且 `image` 相同：标 Operation `succeeded`，不改行，不写 Outbox。
6. Operation 类型为 `service.deploy`。

`team_id` 取自路径。请求体不能覆盖 Service 所属 Team。

幂等哈希覆盖命令类型与规范化后的 payload：`service_id`、`environment` slug、`image`。

## 查询 API

不新增用户要学的资源路径。扩展 Phase 2 的 Service 查询。

### 读取 Service

```text
GET /v1/teams/:team_id/services/:service_id
```

在 Phase 2 字段上增加三个环境的当前镜像，按 `dev`、`staging`、`prod` 固定顺序：

```json
{
  "data": {
    "id": "...",
    "slug": "payments-api",
    "name": "Payments API",
    "status": "active",
    "environments": [
      {"slug": "dev", "image": "ghcr.io/org/payments-api:1.4.1"},
      {"slug": "staging", "image": "ghcr.io/org/payments-api:1.4.2"},
      {"slug": "prod", "image": null}
    ]
  },
  "request_id": "..."
}
```

未发布过的环境 `image` 为 `null`。不返回 Environment UUID、purpose、`config_version`。

### 列出 Service

```text
GET /v1/teams/:team_id/services
```

每条 Service 使用与读取相同的 `environments` 形状，避免为看镜像再学一次「详情页」。

Environment 列表/读取 API 不附带各服务镜像。环境仍是团队的三条跑道，不是发布记录。

## Operation 与 Outbox

| type | 成功时的权威变更 |
| --- | --- |
| `service.deploy` | 插入或更新一行当前期望镜像；镜像未变化时无行变更 |

`scope_type`：Team 成员路径为 `team`；platform_admin 路径为 `platform`。成功时 `team_id` 必填。

| event_type | aggregate_type | aggregate_id |
| --- | --- | --- |
| `service.deployed` | `service` | Service UUID |

payload 不含 secret：

```json
{
  "team_id": "...",
  "service_id": "...",
  "environment_id": "...",
  "environment": "staging",
  "image": "ghcr.io/org/payments-api:1.4.2"
}
```

镜像未变化时不写 Outbox。本阶段仍不分发。期望业务失败提交 failed Operation，不写业务行，不写 Outbox。

## Bootstrap 与迁移

bootstrap 不创建 Service，也不写期望镜像。空库检查增加 `service_environment_images` 必须为空。

新增独立迁移，例如 `000004_service_environment_images`，只创建 `service_environment_images`。

要求：

- 外键指向 `teams.id`、`services.id`、`environments.id`。
- `(service_id, environment_id)` 唯一。
- 不引用旧业务表。
- 不为既有 Service 回填镜像行。

## 稳定错误码

沿用既有 envelope。本阶段用户能碰到的新码：

| HTTP | Code | 含义 |
| --- | --- | --- |
| 403 | `TEAM_DEVELOPER_REQUIRED` | 需要 developer 或 admin Membership |
| 404 | `SERVICE_NOT_FOUND` | 已有；目标服务不存在或不属于路径 Team |
| 400 | `INVALID_COMMAND` | 已有；环境 slug 非法或镜像引用非法 |

非法 `environment`（不是三个固定 slug 之一）与非法 `image` 都用 `INVALID_COMMAND`。不为镜像单开错误码。

Service 非 active、Environment 非 active、或 Environment 不属于该 Team：分别返回 `SERVICE_NOT_FOUND` 与 `ENVIRONMENT_NOT_FOUND`。本阶段 Environment 恒为 active，后一码主要为路径/解析失败保留。

已有码继续使用：`IDEMPOTENCY_KEY_REQUIRED`、`OPERATION_IDEMPOTENCY_CONFLICT`、`TEAM_ADMIN_REQUIRED` 不用于本命令、`TEAM_ACCESS_DENIED`、`TEAM_NOT_FOUND`。

## 包边界

扩展：

- `command`：`DeployService` DTO、镜像规范化与应用服务。
- `service` 或小的内部类型：当前期望镜像；不把该类型做成用户资源包。
- `operation` / `outbox`：`service.deploy` 与 `service.deployed`。
- `authorization`：新增「Team developer 或 admin」检查；platform_admin 仍走平台 scope。
- `persistence`：新表与按 `(service_id, environment_id)` 的 upsert。
- `httpapi`：发布命令；扩展 Service 查询响应。
- `bootstrap`：空库检查包含新表。

`httpapi` 不访问 GORM。领域服务不导入 Gin。禁止无范围的 `Get` / `List`。镜像格式校验放在 command 层，不放 HTTP 层。

## 测试策略

实现采用测试驱动顺序。

### 领域

- 接受带 tag 或 digest 的镜像引用；拒绝无 tag/digest、裸版本号、URL、空白。
- host 小写；比较与幂等使用规范化字符串。
- `environment` 只接受 `dev` / `staging` / `prod`。

### 持久化

- `(service_id, environment_id)` 唯一。
- 首次发布插入一行；换镜像更新同一行并递增版本。
- 相同镜像再发不改行。
- Service 与 Environment 必须同 Team，跨 Team 组合写失败。

### 应用 / HTTP

- developer 与 admin 可发三个环境；viewer 得到 `TEAM_DEVELOPER_REQUIRED`。
- platform_admin 可发且不合成 Membership。
- 请求体用环境 slug，不接受 Environment UUID 作为发布目标。
- 查询在 Service 上返回三个环境的 `image`；没有 Deployment 列表路由。
- 写命令只返回 `operation_id`。
- 幂等重试返回同一 Operation。

### 验证

```bash
cd backend && go test -race ./internal/controlplane/...
cd backend && go test ./...
cd backend && go build ./cmd/controlplane ./cmd/controlplane-bootstrap
cd backend && go vet ./...
git diff --check
```

隔离检查对旧包导入和旧表名继续无输出。

## 完成条件

1. 本阶段唯一新增写命令是发布到环境。
2. `image` 必须是带 tag 或 digest 的镜像引用。
3. 每个 Service 在每个环境最多一个当前镜像；查询挂在 Service 上。
4. developer 与 admin 可发全部三个环境；viewer 只读。
5. 没有 Artifact、审批、回滚命令、执行器或 Outbox 分发。
6. platform_admin 授权不合成 Team Membership。
7. 既有 Phase 0/1/2 测试在扩展 Service 查询形状后仍然通过。
8. 全量测试、race、构建、`go vet`、`git diff --check` 与遗留隔离检查通过。

## 后续工作

按用户主路径，每次只加一个需要学习的动作：

1. 真正执行期望镜像（执行器）。用户语言仍是「发布」，只是状态从「已记录」变成「已运行」。
2. `prod` 审批。
3. Artifact / CI，仅当镜像引用不够、需要构建入口时引入。
4. 回滚作为「再发已有镜像」的快捷方式，而不是新对象。
5. Service 改名 / 挂起；Environment 挂起。
6. Web 文案：团队 / 服务 / 环境 / 镜像，不展示 Deployment 与 Operation。
