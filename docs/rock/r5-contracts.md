# R5 数据、接口与一致性契约

这是目标契约，非已上线 API 清单。实现状态查 [backlog](backlog.json)，既有接口查 [router.go](../../backend/internal/controlplane/httpapi/router.go)。基线为 v0.4.0 / MariaDB schema 58。保留 Go 单进程和内嵌 Web。无需引入插件框架、外部工作流或新数据库。

## HTTP 边界

前缀 /v1。P = /admin，仅有效平台管理员；T = /teams/:team_id，路径和 X-Active-Team-Id 一致且成员有效；M = /me，仅当前账号。平台命令从服务端取目标团队，不继承浏览器选中的团队。任何管理业务成员的例外必须是明确的平台管理命令，不放宽业务 GET。沿用 cookie 会话、Origin、CSRF、幂等键和 data/error/request_id 封装。敏感响应禁缓存。前端不可代替服务端鉴权。

| 任务 | 路径与方法（目标） | 最小请求、结果和检查 |
| --- | --- | --- |
| 01/02 | GET M、GET M/teams、PUT M/default-team | platform_admin 独立；仅返回有效业务成员关系及 roles[]。无团队为 []；拒绝非法默认项，不持久化平台为默认团队。 |
| 03 | GET/POST P/users、PATCH P/users/:id、POST P/users/:id/reset-password、POST P/users/:id/revoke-sessions | 创建只需 email；display_name 缺省或全空白时取邮箱前缀。可附 team_id 和 roles。禁止提交 password 或 resource_username。重置只接受 expected_version 和 confirm=true，撤销全部会话及旧挑战。统一初始密码不回显、不写审计，首次改密前无正式会话。 |
| 03 | GET M/sessions、DELETE M/sessions/:id、POST M/sessions/revoke-others | 返回非凭证会话 ID、当前标识、终端、地址、时间。禁止枚举其他用户的会话。 |
| 04 | POST /teams、GET P/teams、PATCH/DELETE P/teams/:id、P/teams/:id/memberships、T/memberships | 创建传 name、可选 slug 和 note；名称最多 32 个字符，仅文字、数字和连字符。slug 默认取合法名称的小写形式，最多 16 个 ASCII 字母、数字和中间连字符，保存为小写。角色集合去重排序，非空且限四种。团队状态写入带版本，冲突时返回阻塞类型和数量，不返回业务正文。 |
| 05 | GET/POST P/environment-types、PATCH/DELETE P/environment-types/:id、PUT P/teams/:id/environment-types、GET T/environment-types | 自定义类型创建和编辑传 scope=teams、team_ids、name、note，创建另传 slug；内置类型只能按 scope=global 且 team_ids 为空编辑。兼容旧的全局自定义类型，保存时改为显式授权。团队只列可用类型及占用状态。 |
| 06 | POST T/delivery/environments、DELETE T/delivery/environments/:id | 创建只传 type_id、note；服务端从团队和类型生成名称，拒绝客户端 Namespace、凭证、连接覆盖。删除须核对版本和确认名称。禁止手工绑定或重绑环境。 |
| 06+ | GET P/namespaces、PUT/DELETE P/namespace-grants/:namespace | 仅平台管理员。GET 可按 name 精确查询，返回 items 和 discovery；每行 grants[] 含 team_id、team_name，独立授权另有 revision。顶层 team_id、environment_id 仅表示环境归属。PUT 只传 uid、team_id，按当前 UID 追加一个团队，不覆盖现有授权。DELETE 只传 revision，逐条解除独立授权。写入要求 Idempotency-Key，记录差异和审计事件。 |
| 06 | GET P/reclaims、POST P/reclaims/:id/preflight、POST P/reclaims/:id/confirm | 目标只接受记录 ID。预检返回 plan_id、过期时间、名称、种类计数、持久化风险；确认传 plan_id、confirm_name。平台域查询操作结果，不需要原团队成员身份。 |
| 08 | GET P/overview | data 含整数 users、teams、projects、applications、environments，以及 builds_succeeded_24h、builds_failed_24h、deployments_succeeded_24h、deployments_failed_24h。按服务端 UTC 时间，统计 updated_at 位于 (now-24h, now] 的项目 CI 和部署终态记录；取消、执行中、结果不确定不计入成败。仅聚合；不发邮箱、团队名、项目名、连接或业务明细。加载失败显示未知，不能将缺失值算作零。 |
| 09 | GET/PUT P/settings/{general,security,retention}、GET /branding | 分区、版本化写入。保留 settings/argo、settings/resource-history、settings/project-quotas/:team_id 现有契约；品牌公开响应仅白名单字段。 |
| 10 | GET P/status、P/status/tasks、P/status/permissions、P/status/logs/:container | 分项带结果、时间和原因码；日志复用有界 SSE，按容器白名单校验。健康探针不依赖可选服务；诊断接口不暴露环境变量。 |
| 11 | GET P/audit、P/logins、T/audit、M/logins | 按时间 + ID 倒序游标分页，默认 50、最大 100。游标绑定范围和筛选。详情再鉴权，跨团队对象不可通过 ID 穿透。 |

## 平台 OCI 仓库

`0.5.0-dev.4` 的迁移 66 新增 `platform_registries`、`platform_registry_grants`、`platform_image_copies`，不导入团队仓库。下表的 P、T 各追加 `/platform-registries`。写操作传 `Idempotency-Key`。

| 范围 | 方法与相对路径 | 约束 |
| --- | --- | --- |
| P、T | `GET /`（无末尾斜杠） | `registries`、`grants`、最近 100 条 `copies`。团队仅见本团队范围，凭证不下发。 |
| P | `POST /`（无末尾斜杠）、`PUT /:key`、`DELETE /:key`、`POST /:key/check` | 新增传名称、地址、分类 `category=image\|helm` 和可选凭证，`expected_version=0`。同一主机和端口每类只登记一次；`key` 独立关联授权和凭证。编辑、删除传当前版本。地址、类型不可修改；同账号密码留空沿用原密文。删除前须撤销授权。 |
| P | `PATCH /:key/grants` | 按 `team_id` 批量新增 `namespaces`、撤销 `revoke_ids`，各最多 128 项，原子生效。所有授权均允许作为复制来源和目标，旧字段 `writable`、`permissions[].copy` 不再决定权限。 |
| P | `POST /:key/grants`、`DELETE /:key/grants/:grant_id` | 按 `team_id`、`namespace` 授权或按授权 ID 撤销。删除团队前须解除授权并结束相关任务。 |
| P、T | `GET /:key/snapshot` | 本地快照 `items[{repository,tags,pending?}]`、`synced_at`、`syncing`、`sync_error`。统计以匹配类型的标签为准。P 读取全仓，T 按当前授权取并集。旧 `GET /:key/content` 也仅读快照。 |
| P | `POST /:key/sync` | 手动同步返回 202，与在途请求合并；弹窗轮询快照直到完成。 |

`0.5.0-dev.7` 迁移 69 拆分镜像和 Helm Charts（仅 OCI）连接。旧平台连接保持 image，清空未分类的本地缓存并重新探测。两类连接的健康、账号、同步范围、快照和团队授权互不继承。Harbor 按每个 artifact 的类型匹配其 Tags，缺少依据时回查 manifest；其他 OCI 和团队自建仓库按 Tag 检查 manifest。未知类型不进入镜像或 Chart 目录。团队 `GET /artifact-registry/content?view=inventory&registry_key=...` 返回分类后的 `[{repository,tags}]`。现有异步镜像复制仅使用 image 连接。

`0.5.0-dev.5` 迁移 67 增加异常起始时间 `unhealthy_since`、同步调度信息及 `platform_registry_images`。首轮或手动请求立即排队，每仓库每 180 秒重新同步。每进程最多同时同步两个目录。普通 OCI 仓库在远端 `_catalog` 和标签全部成功后，再以事务更新快照。同步失败不覆盖上次成功时间；更换凭证时清除旧快照。每 60 秒独立检查健康状态，首次异常记录时间，恢复后清零。

Harbor 的 `/v2/` 认证声明为 `service="harbor-registry"` 时，使用同源 `/api/v2.0/repositories` 分页同步账号可见的路径。以仓库 ID、更新时间、制品数识别变化。优先读取最近更新的 100 个待同步路径的标签，其余由后台按每秒最多 10 个路径继续补齐。目录成功与标签补齐分开计时，`pending=true` 表示标签尚未同步完成，有旧标签时保留旧值；不等于无标签。手动同步也按此策略执行。

`0.5.0-dev.6` 迁移 68 增加可选的 `sync_namespaces` 字符串数组。新增省略或传空数组同步全部；更新省略时保留原配置，显式传 `[]` 恢复全部。每个值是一个单段、最长 200 字符的 OCI 路径段，最多 128 个，服务端去重。非空时 Harbor 仅分页请求各选中项目的 `/api/v2.0/projects/{project}/repositories`。普通 OCI 仓库只支持全量列出路径，按首段精确过滤后再取标签。保存范围变化立即作废在途同步，在同一事务内移除超出范围的本地快照，安排新一轮同步。授权、复制权限和远端镜像不随同步范围改变。
| T | `POST /copies`、`GET /copies/:id` | `source` 支持显式标签或 SHA-256 摘要，`target` 必须带标签，`overwrite` 默认 false。提交返回 202 和任务记录，不等待网络传输。 |
| T | `POST /copies/:id/cancel`、`POST /copies/:id/retry` | 取消不回滚已写入的层或标签。重试创建新任务，关联原任务，并复用已解析的源摘要。 |

源与目标都必须是平台登记且团队获授权的路径。有凭证时仅支持受信任的 HTTPS 证书、同源认证和上传。显式 HTTP 仅允许匿名访问，HTTPS 不自动降级。不支持外部令牌服务、重定向、外部层 URL 或任意文件上传。仓库密码由 Rock 凭证密钥环加密。

每个 `rock-server` 进程一次执行一个复制任务，不需要独立 Worker、Argo 或 Kubernetes Job。数据库锁定活跃目标，轮询领取任务；执行时绑定原授权和仓库版本，每 3 秒复核权限并续租，任务最长 2 小时。租约超时标记 `INTERRUPTED`，不自动重放。复制前锁定源摘要，提交标签前再检查目标摘要，完成后核对远端摘要。若仓库不支持条件写入，不能保证与外部并发推送互斥。

401 会话失效；403 身份或操作不允许；404 对象不在可见范围；409 重名、状态/版本冲突或确认失效；422 非法输入；503 无法核实依赖时拒绝写入。异步操作受理返回 202 和 operation_id，不等于完成。同身份、作用域、命令、幂等键和规范化请求返回同一操作；不同请求复用键拒绝。禁止将敏感输入写入命令回执。

## 数据演进

以下为逻辑模型；迁移在各任务实现时顺序分配编号，不能只改 Chart schema。逐步扩展、回填、切读写、最后清理，兼容期保留旧主键和外键。MariaDB 和 Go 测试模型都要覆盖。

| 数据 | 约束及迁移 |
| --- | --- |
| users / platform_role_bindings | 平台权限来自有效绑定而非 team_memberships。锁定全局管理员变更的同一行后再次核对最后管理员。users.default_membership_id 可空，撤权事务清空对应偏好。 |
| teams / team_memberships | 保留唯一有效关系和版本检查，角色集合适配旧 role。销户/团队删除为逻辑状态，保留历史关联；过期/撤销立即失权。禁用与删除区分，新增 deleted_at，不复用 slug。 |
| browser_sessions | 复用会话撤销机制，补非秘密设备 ID、客户端摘要、活动时间索引；不持久化原始 cookie，限频更新活动时间。密码变更、撤销与账号状态同事务。 |
| environment_types / environment_type_teams | slug 唯一；内置标识、范围、版本；授权表主键 (type_id,team_id)。授权与创建锁相同团队和类型行防竞态。不能借自定义类型放开原有受保护部署。 |
| team_delivery_environments | 保留 id，补 type_id、生命周期状态、deleted_at。活动标记可空唯一 (team_id,type_id,active_marker)，覆盖创建中。替换旧 (team_id,name) 唯一约束，确保回收后可重建，旧交付历史仍指向旧 ID。不是 development_environments。 |
| namespace_grants / namespace_lifecycle | 前者按 (namespace, team_id) 存储，每条 revision、(uid, team_id) 及非空 environment_id 唯一；创建和分配通过同一事务锁检查 UID、名称与生命周期，禁止跨 UID 共享；后者保存 operation_id、创建来源、原团队/环境 ID、名称、不可变 UID、状态、版本、操作者及时间。UID 唯一，名称只在未完成生命周期唯一，删除环境不能删除回收依据。 |
| team_deployment_targets | 保留历史 ID 与版本。同集群目标经核实后改用 SA，旧 endpoint/密文不可作为运行回退；外部目标不得自动改派到本集群。 |
| 配置、审计 | 分区版本化配置、品牌二进制与元数据、append-only 事件（范围、主体、动作、对象、安全差异、结果、request_id、operation_id、时间）。索引 (team_id,time,id)、(actor_id,time,id)。不可清理的组织生命周期账本与可到期展示日志分离。 |

## 一致性与风险边界

1. **创建。** 校验角色、团队状态、类型授权、名称合法及总长不超过 63，禁止截断。事务预留 (团队,类型) 与完整名称、创建意图和 outbox；提交后再调用集群。只发 Create，绝不以 Apply 接管。成功时持久化返回 UID 再在同一事务激活授权和环境。普通 AlreadyExists 进入冲突，不自动绑定。请求超时、写后崩溃先核对操作号与可信创建回执；只有可证实原 UID 的本次操作才能续办，标签单独不足为证。无法证明则记录异常、封锁访问并提示管理员，禁止猜测归属或补偿删除。
2. **删除环境。** 与部署受理共用团队/环境锁及版本，校验零活跃部署、绑定和在途任务。原子撤销 grant、终止访问与监听、逻辑删除、写回收记录及审计。后续消费者复核授权版本和 UID。不能因删除而允许旧部署继续写入。同名重建产生新 ID 和新授权。
3. **回收。** 仅可信 Rock 来源、环境已删、无新引用、非系统及非平台安装空间。预检访问失败、清单不完整、UID 不符均阻断。检查受支持资源和其他可列举的命名空间资源，特别提示 PVC 及无法保证保留的数据，禁止输出正文。5 分钟一次性确认绑定操作者、操作 ID、名称、UID、记录版本和清单摘要。提交前重新授权并重算，变化要求重新预检。通过 CAS 抢占后发送 DeleteOptions.preconditions.uid（[Kubernetes API](https://kubernetes.io/docs/reference/kubernetes-api/common-definitions/delete-options/)）。检查与删除不是跨资源原子事务，提示期间外部新增对象也可能被删除。请求受理记 Reclaiming，只有确认不存在才完成；同名新 UID 标异常绝不重删。403、超时非 404，长时间 Terminating 人工排查，不移除 finalizer。重复确认不能重复写集群。
4. **审计。** 业务写与结果事件同事务；外部操作先落意图，失败/拒绝独立留痕；按 operation_id 与阶段去重，崩溃可核对。授权失效停止 SSE 和轮询，切换账号清空缓存。平台管理员只能通过业务成员路径取业务详情。
