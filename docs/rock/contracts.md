# 交付数据与接口契约

目标设计，名称用于统一实现讨论，不代表已存在的表或 HTTP 路由。需求见[产品](product.md)，当前基线见[架构](architecture.md)。首版交付单元为 OCI 容器镜像和无状态组件。

## 关系和不可变边界

以下均以 `team_id` 为边界。使用内部 UUID 作主键，展示编号、仓库标识、标签、组件名不可作为跨表身份。跨团队引用在服务层及数据库复合外键双重约束；必要时先为存量父表加 `(team_id,id)` 唯一键。索引至少覆盖团队、父对象、时间及分页游标。

| 对象 / 拟用表 | 关键字段及约束 |
| --- | --- |
| Artifact / `artifacts` | 唯一 `(team_id,registry_host,repository,digest)`；路径含 namespace，域名含非默认端口。保存不可变内容身份与首次发现时间；可用性另记，不能按 tag 覆盖。 |
| Origin / `artifact_origins` | 一条来源对应一个制品。D1 一次成功 Run 至多一个输出，唯一 `(team_id,run_id,output_name)`；多次构建同一 Digest 保留全部来源。存工程、完整 Commit、工作流版本和仓库定位快照。外部导入另记操作者和理由。 |
| Verification / `verifications` | 只追加每次执行，主体二选一：`origin_id` + 制品 Digest + 项目验证配置版本，或 `deployment_id` + 部署快照哈希 + 联合验证配置版本；保存结论、时间、证据引用，不能混用。 |
| Application / `applications` | 团队内唯一 slug、名称、版本号、归档状态。一个应用含多个 `components`，组件稳定 ID、应用内唯一 key、允许的来源、运行模板版本、依赖边。归档不删除历史。 |
| Release / `releases` + `release_components` | `(team_id,application_id,revision)` 唯一；基线版本、内容哈希、创建人和完整有序组件集合。每项固定组件身份、来源、Digest、模板内容或不可变引用。禁止缺项、重复项、依赖环和跨应用混入。 |
| Environment / Target | 复用 `team_delivery_environments` 和 `team_deployment_targets`。环境补保护级别，不能按名称猜生产。一个目标只属于一个环境；已有绑定禁止悄悄更换集群或 namespace。 |
| Binding / `application_bindings` | 首版每应用每环境一个活动目标，环境可有多个可选目标。记录管理模式、写入方、期望代次、最后成功部署和当前动作。按集群身份、namespace、资源类型、名称排他认领，别名连接不得绕过。 |
| Config / `environment_config_versions` | 应用与环境下只追加版本；实例数、域名、资源、非敏感配置、版本化 Secret 引用、校验哈希。不能覆盖镜像或改变其他团队目标。 |
| Deployment / `deployments` | 绑定、代次、Release、配置、目标身份与版本、渲染器版本、脱敏清单哈希、操作人、策略、前序成功 ID、回滚来源、状态和时间。快照不可改，状态变化有追加事件。 |
| Observation / `runtime_observations` | 按绑定、组件、资源 UID、容器记录实际 Digest、期望及就绪副本、代次、来源、采样时间与有效期。最新视图和历史变更分离，删除实例保留离线时间。 |

**例子**：`R1=[F1,B1]` 只换后端得到 `R2=[F1,B2]`。`deploy(R2,test,C7)` 与 `deploy(R2,prod,C9)` 共用两份镜像，配置分别为 C7、C9。生产回滚创建新记录，引用此前成功的 `R1` 和对应生产配置，不修改旧记录，不取当前分支或最新标签。

## 应用定义

应用定义仅引用团队工程身份。D2-01 依赖 D1-02 的工程和来源身份，D2-02 冻结发布版本时额外依赖 D1-05 的验证结论。维护定义不调用集群。每次保存增加一个版本，组件和依赖按版本追加，归档后仍可读取历史。首版每个组件指定一个来源工程、服务端口和模板版本。端口变化必须递增模板版本。

创建提交 `slug`、`name`、`components`。每项有 UUID `id`、`key`、`project_id`、`template`（`version` 和 `port`）和 `depends_on`（同应用组件 UUID 数组）。客户端可生成 UUID 来表达同次创建的依赖。更新提交 `expected_version`、名称与完整组件集合，归档单独提交 `expected_version`、`archived=true`。旧版本写入返回 409。详情可带 `version` 查看旧定义。回退前停止写入，有数据时禁止降级。

## API 草案

统一前缀 `/v1/teams/:team_id`。沿用登录 Cookie、`X-Active-Team-Id`、写请求 `Origin` 和 `X-Rock-CSRF: 1`。以下为**新增**路径；现有 `/delivery/*` 管理连接，`/artifact-registry/content` 浏览仓库，不改变其语义。

| 阶段 | 方法与相对路径 | 契约 |
| --- | --- | --- |
| D1 | `GET /artifacts`、`GET /artifacts/:id` | 按工程、Run、Digest、仓库过滤；返回来源、可用性、验证和不可发布原因。来源列表分页。 |
| D1 | `GET /projects/:project_id/ci/runs/:run_id` | 按项目直接读取历史运行，保留完整 Commit。 |
| D1 | `GET /projects/:project_id/artifact-origins` | 按 `run_id` 可选筛选，每页 20 条，`cursor` 翻页。来源含 `policy_version`、`latest_verification`、`release_blocker`。 |
| D1 | `POST /artifact-origins/:id/verifications`、`GET /verifications/:id` | 请求体 `{"policy_version":1}`。受理返回 202 和 `operation_id`、`verification_id`。按 ID 查询执行记录，当前有效性以来源查询为准。 |
| D2 | `GET/POST /applications`、`GET/PATCH /applications/:id` | 按版本编辑应用和组件；仅团队内可用来源。 |
| D2 | `POST /applications/:id/releases`、`GET /applications/:id/releases/:revision` | 提交基线版本和组件变更；服务端补全、校验、冻结差异和完整快照。 |
| D3 | `GET/POST /applications/:id/bindings`、`POST /bindings/:id/config-versions` | 团队成员读取当前配置，管理员绑定目标和追加配置版本。 |
| D3 | `POST /bindings/:id/plan`、`POST /bindings/:id/deployments` | 前者只读预演并返回差异及计划哈希；后者校验哈希和代次后受理。 |
| D4 | `GET /runtime`、`GET /deployments/:id`、`GET /bindings/:id/runtime`、`GET /bindings/:id/events`、`GET /bindings/:id/events/:event_id`、`GET /bindings/:id/instances/:uid/logs` | 总览省略组件；详情返回 item 和 logs_enabled。事件列表最多 50 条，has_snapshot 表示可按团队和绑定读取详情 snapshot。实例日志返回 content，不允许透传 namespace 或查询参数。 |
| D5 本地预演 | `POST /deployments/:id/promotion-preview` | 仅发布负责人。请求 target_id、target_version、replicas、cpu_milli、memory_mi。响应包含同一版本的 components、source、target 和 blockers，不返回可执行计划。 |
| D5 联合验证 | `GET /deployments/:id/verifications`、`POST /deployments/:id/verifications` | 团队成员读取 policy_version、blockers、latest、valid。有目标环境交付权限的成员以 Idempotency-Key 和 policy_version 受理，202 返回 operation_id、verification_id，不代表测试通过。验证明细沿用 `GET /verifications/:verification_id`。 |
| D5 环境授权 | `GET/PUT /delivery/environments/:id/approval-policy` | 审批环境，团队管理员。PUT 带当前 version、publisher 和 reviewer 两个不同的发布负责人用户 ID；停用用 version 和 disable=true。每次追加不可变授权版本，绑定两名成员当时的成员版本。任一成员角色变化后需重新授权，恢复原角色不会恢复旧审批。 |
| D5 审批 | `GET/POST /deployments/:id/approvals` | 从测试部署发起。POST 使用晋级预演的 target、plan_hash 及 reason、recovery。GET 返回最近 20 项，status 为记录状态，effective_status 表示重新核查后的当前状态，review_hash 用于决定。 |
| D5 决定 | `GET /approvals/pending`、`POST /approvals/:approval_id/decision` | 仅指定审批人可决定。提交 decision=approve 或 reject、review_hash、comment。待办筛选当前用户及团队，按最早到期候选 20 项复核，最多显示 5 项。写操作需 Idempotency-Key，返回 operation_id，申请的 operation_id 即审批 ID。通过当前身份校验后，同键重试保留原审批拒绝或冲突结果，改参返回 `409 APPROVAL_CONFLICT`。 |
| D5 预发晋级 | `POST /bindings/:id/plan`、`POST /bindings/:id/deployments` | 仅 `staging + approval` 的原申请人。两次请求均传 `approval_id`，且版本、配置与代次须匹配审批快照。批准不自动部署。 |
| D5 发布管理 | `GET /deployments`、`POST /bindings/:id/rollbacks` | 团队最近 100 条部署。有目标环境交付权限的成员基于历史成功快照新建非生产直接恢复部署。审批环境不允许直通回滚。 |

### D6 接入、移交与观测

`GET /bindings/:binding_id/deployments` 按代次倒序返回最近 20 项。维护记录包含 `maintenance.action` 和 `maintenance.before_replicas`，普通部署省略 `maintenance`。列表省略完整快照，时间线可直接区分重启与扩缩容。详情通过 `GET /deployments/:deployment_id` 读取。

`POST /bindings/:binding_id/maintenance-plan` 仅预演 Direct 绑定最新已成功部署的整套应用。传 `release_id`、`config_version`、`expected_generation`、`maintenance:{action:"restart"}` 或 `maintenance:{action:"scale",replicas:3}`。响应 `plan`、`plan_hash`、`execution_enabled`。`POST /bindings/:binding_id/maintenance` 另传 `reason`、`plan_hash`、`expires_at` 和 `Idempotency-Key` 请求头，返回 202 与 `operation_id`、`deployment_id`。生成新部署代次，不生成 Release；扩缩容额外追加一版配置。`plan.maintenance` 含 `action`、`before_replicas`，目标取 `plan.resources.replicas`。沿用环境授权、部署执行开关、历史详情和事件接口。不得混用回滚或普通部署入口。

团队上下文下，`GET /discovery/targets/:target_id?read_only=true` 仅预览登记目标内的 Deployment。`GET/POST /discovery/imports` 和 `DELETE /discovery/imports/:import_id` 维护本地应用关联。均需团队管理员。写请求校验 `Idempotency-Key`；发现和关联不产生部署、发布版本或集群写入。POST 传 `application_id`、`target_id`、`target_version`、`read_only: true`、`name`、`uid` 和 `preview_hash`。资源、权限版本或摘要变化后必须重新预览，不能盲重试。解绑后的导入重放不会重新建立关联。

`POST /discovery/imports/:import_id/handover` 传 `confirm:true`，核验原管理方声明、不可变外部镜像并加密备份，形成 15 分钟有效的移交计划。`POST /discovery/imports/:import_id/approve` 另传 `plan_hash`，由另一名团队管理员复核。均需 `Idempotency-Key`。列表的可选 `handover` 含申请、审批及镜像来源，不返回备份。通过后与 Direct 共用 `binding_claims`，禁止解绑或重复认领；不授予发布权限、不写集群。

`GET /bindings/:binding_id/telemetry?minutes=15&logs=false` 由服务器固定截止时间，窗口仅允许 15、60、360 分钟。仅通过团队内绑定解析应用与环境。响应含 UTC 起止时间、同窗部署、指标、告警与可选历史日志；`topology.components` 区分归属资源和声明依赖，`traces.calls` 仅含实际采样的调用。各源独立降级；显式请求日志时另验权限并记录审计，不存正文。回退时停用外部数据源，保留关联和审计，禁止丢数据降级。

### 团队角色与环境权限（迁移 48）

成员读接口返回 `roles` 数组，保留 `role` 表示排序后的第一个角色以兼容单角色显示。授权使用完整集合。提交成员授权传 `roles` 或旧字段 `role`，不可同时传。修改已有角色同时提交 `membership_id`、`user_id` 与 `expected_version`。平台后台使用平台上下文，显式指定团队的请求只使用该团队身份。

环境 `access_level` 独立于环境用途 `protection`。普通环境 `normal` 允许团队管理员、开发人员和发布负责人直接交付。受保护环境 `protected` 仅允许发布负责人。审批环境 `approval` 禁止直接交付，生产环境固定为审批级别。非管理员读取部署连接仅返回标识、名称、环境、类型和版本。

### 绑定与只读预演

迁移 40 对历史环境设置 `unknown`，保留连接。团队管理员在环境管理选择 `development`、`test` 或 `staging` 后才能创建直接绑定。`production` 和 `unknown` 不允许直接部署。绑定后的环境级别和连接身份固定，凭证轮换后要重新核对目标版本并保存配置。Kubernetes 账户需要读取 `kube-system` 和目标 namespace 的权限，以 UID 区分目标别名和命名空间重建。连接检测的 Secret 权限不能代替这两项权限。

绑定和追加版本都传 `application_id`、`application_version`、`environment_id`、`target_id`、`target_version`、`expected_version`、`replicas`、`cpu_milli` 和 `memory_mi`。新绑定 `expected_version` 为 0，之后为读到的 C 版本号。上限按每个组件副本计算。镜像和端口来自发布版本。

管理员在 `/applications` 的环境绑定中选择已保存的配置与发布版本。`POST /bindings/:id/plan` 接收 `release_id`、`config_version` 和 `expected_generation`，仅恢复时另传 `restore_from`。返回 `plan`、`plan_hash`、`execution_enabled`，有效期取五分钟与最早验证过期时间的较早者。服务端检查发布摘要、绑定、目标、配置、资源认领和每个组件的当前验证。预演只读集群，不产生部署记录。当前实现范围见[本地测试](evidence/delivery-local.md)。

`POST /bindings/:id/deployments` 由有目标环境交付权限的成员提交。`expires_at` 与 `plan_hash` 取预演响应原值，最长五分钟。预演与受理都读取目标资源。更新使用资源 UID 和 resourceVersion 作前置条件，预演后发生变化需重新确认。未启用时返回 `403 DIRECT_DISABLED`。`GET /bindings/:id/deployments` 返回最近 20 条，`GET /deployments/:id` 返回本团队快照和事件。当前只支持非生产。例子中的尖括号为占位符。

预发审批只对 `promotion-preview` 返回 `destination`、`config_hash` 且无阻断的目标生效。`destination` 是同应用已绑定的预发目标，含配置版本、代次及集群与命名空间 UID。审批时冻结这些字段；离线审批和生产目标无 `destination`，不能执行。发布人用审批快照中的 `release_id`、`destination.version`、`destination.generation` 分别作为 `release_id`、`config_version`、`expected_generation`，连同 `approval_id` 请求预演。确认使用本次 **部署预演** 的摘要和期限，另传原申请的 `reason`、`recovery`（字段名 `exit_plan`）及 `Idempotency-Key`。不接受 `restore_from`、`maintenance` 或声明可逆性。

受理后 `status=approved` 保留决定，`effective_status=consumed`，`consumed_by` 指向部署，部署快照的 `approval` 保存 ID、发布人和审批请求摘要。审批到期、替代申请和执行失败都不会抹去消费关系。重试使用相同幂等键和参数；新命令不得复用已消费审批。

```json
{
  "release_id": "<uuid>", "config_version": 9, "expected_generation": 14,
  "plan_hash": "sha256:<64 hex>", "expires_at": "<RFC3339>",
  "reason": "部署 R2 到隔离环境联调", "rollback_safety": "reversible"
}
```

新增变更命令要求 `Idempotency-Key`，同操作者同键同规范请求重放原 Operation，异参冲突 `409`。建议返回 `202` 和 `operation_id`、业务记录 ID，客户端凭业务记录跟踪执行；受理不表示部署成功。读接口按稳定游标分页。无会话 `401`，已知团队内无权 `403`，他队对象 `404`，版本冲突 `409`，参数不合法 `400`，依赖不可达显式报告可重试错误。错误不得包含密码、原始清单、集群 Token 或未处理的远端响应。

### 发布管理与恢复（D5-03）

- `GET /deployments` 返回当前团队最近 100 条部署，按创建时间及 ID 倒序，含 `current_version`、`current_generation`，不含快照。详情读取 `GET /deployments/:id`。列表中的版本和代次只是查询时的值。
- 普通部署禁止传 `restore_from`。首发（`expected_generation=0`）必须提供 `exit_plan`（最多 512 字）。`rollback_safety` 取 `unknown`（默认）、`irreversible` 或 `reversible`，是发起人的迁移声明，不是数据库自动检查结果。
- 恢复预演传历史成功部署的 `restore_from` 和 `release_id`，另传**当前** `config_version`、`expected_generation`。确认时向 `POST /bindings/:id/rollbacks` 提交同一组字段和 `plan_hash`、`expires_at`、`reason`、请求头 `Idempotency-Key`。响应与普通部署相同。禁止通过普通部署提交低于当前代次的发布修订号。
- 同绑定的后续代次须全部已成功或失败且明确可逆；旧配置必须能用当前验证、目标和应用定义版本重建。恢复检查不通过可返回 `409 RECOVERY_BLOCKED`，缺失、过期、资源冲突及权限错误沿用原接口错误。若配置版本不同，计划中的 `binding.version` 为当前版本加一，受理时原子新建配置和部署代次。只复用历史内容，重新读取集群前置条件。见[恢复边界](evidence/recovery-local.md)。

## 写入、执行与恢复

1. 读取并校验团队、角色、来源和引用。计划哈希覆盖规范化的版本组合、配置、绑定、目标版本、预期代次、发布策略和验证策略版本。任何一项变化重新预演并重新审批。
2. 在事务内锁定 Binding，确认预期代次且无未结动作，消费有效审批，写入新代次、Operation、Deployment、审计及 Outbox。提交后再调用外部系统。禁止在数据库事务中等待网络。
3. 执行器领取租约，重查目标、来源可用性、写入权与代次。外部动作带部署 ID 和代次；重放先读资源身份和已执行结果。写请求使用资源版本或等效前置条件，旧持有者不得覆盖新代次。结果写回时再次校验租约与代次。
4. 丢失响应时进入 `uncertain`，优先查询外部动作及最新资源，不重发未知副作用。超时后冻结该绑定的新动作并告警，待重新观测或管理员核对后审计解锁。多组件部分失败保留每项结果，不宣称原子更新。
5. 以实际新代次就绪作为完成条件。发布完成之后的健康变化归入运行时间线，不覆盖原发布结论。失败或回滚不删除原记录。

| 记录 | 状态路径和判定 |
| --- | --- |
| CI | 复用现有 `pending/running/succeeded/failed/canceled`；无输出不改写成功结果 |
| 来源核验 | `pending → available / rejected / unavailable`；缺失、超时、摘要不符均不得发布。重试只允许同一内容身份 |
| Verification | `pending → running → passed / failed / inconclusive / canceled`；只认可与当前主体和策略一致、未过期的通过记录 |
| 部署动作 | `queued → applying → reconciling → succeeded / failed`；提交前可取消，外部动作不明进入 `uncertain` 后核对，不把取消当回滚 |
| 观测 | 当前 `healthy / progressing / degraded / drifted / unknown`，未部署单列 `not_deployed`；不与动作状态复用。失败或过期时保留 last_success_at 和旧组件，仅供历史参考。 |

建议事件：`artifact.discovered`、`artifact.checked`、`release.created`、`deployment.requested`、`deployment.observed`、`verification.completed`。载荷仅含事件 ID、团队、聚合 ID、代次、因果 ID 与时间。按事件 ID 去重；增加事件时同步 Go 枚举、SQL CHECK、领取筛选及失败重试策略，避免事件无人消费。
