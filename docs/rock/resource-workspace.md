# R4 原生资源工作区实施设计

2026-12-23 · [REQ-16](product.md#需求目录) · 基线 [v0.4.0-rc.2](releases/v0.4.0-rc.2.md)。以下增量已通过[联合验收](evidence/R4-13.md)，随 [v0.4.0-rc.3](releases/v0.4.0-rc.3.md) 预发布。任务状态与依赖见 [backlog.json](backlog.json)。

## 权限边界

原生资源工作区采用共享服务身份，**不按 Rock 团队或用户创建 Kubernetes 身份、Role 或 RoleBinding**。两层授权回答不同问题：

1. [RC.5](releases/v0.4.0-rc.5.md) Chart 默认只为专用 `rock-server` ServiceAccount 在安装所在 Namespace 创建 `RoleBinding`，引用内置 `admin`。该角色包含本命名空间内写权限及 Secret 读取权限，不等同于只读。设 `rbac.create=false` 或指定已有服务账号时，管理员自行配置 RBAC。Chart 不提供集群级绑定。扩展受管范围由管理员在安装流程外操作，优先按实际资源、操作和命名空间授权。仅本机常驻开发环境有[临时例外与回收说明](../../dev/k3s/README.md#external-grants-on-the-development-host)，不作为测试或产品依赖。
2. 平台管理员在 Rock 内分配资源范围；一个 Namespace UID 只属于一个团队，团队可有多个环境，每个环境可绑定多个 Namespace。团队管理员只管理本团队的成员和角色，不得扩大团队资源范围。成员、角色和已覆盖范围内的 Namespace 归属变化均不改集群 RBAC。
3. 请求必须同时满足有效成员关系、角色允许该动作、资源属于当前团队、SA 允许访问。先在服务端授权，再按目标 Namespace 查询，不能先获取全量数据交给浏览器过滤。默认团队不授予权限。记录实际 Rock 用户、团队、动作、目标和结果，因为集群只看到共享 SA。

**Schema 55（RC.4）：** `namespace_grants` 是当前集群的授权来源。名称和 UID 各自唯一，业务团队与环境通过复合外键匹配。授权变更与 `namespace_grant_events` 的操作人、时间、前后快照一起提交。启动时仅一次导入旧策略，见[升级说明](../../charts/rock/README.md#原生资源只读访问)。未分配、UID 变化、权限不足或存储读取失败时拒绝访问。该边界不适用于临时 Headlamp 代理，也不代表将构建或部署的写权限合并到读取 SA。

- 平台管理员：`GET /v1/admin/namespaces` 发现 Active 命名空间。集群列表首请求被拒时，仅读取 Pod 挂载的命名空间名称并向 Kubernetes 查询该对象。传 `?name=demo` 精确查询时不回退。`GET /v1/admin/namespace-grants` 读取已有分配，不依赖集群在线。`PUT /v1/admin/namespace-grants/:namespace` 提交 `team_id`、`uid`。更新和 `DELETE` 撤销须提供当前 `revision`。转移或替换 UID 同时解除旧环境绑定。
- 团队管理员：`GET /v1/teams/:team_id/namespace-grants` 只列本团队分配；`PUT /v1/teams/:team_id/namespace-grants/:namespace` 只接受 `revision` 与 `environment_id`（`null` 解绑）。不能更改归属或 UID。绑定不是读取前提，绑定后直接创建受环境保护限制。

**R4-16（RC.5）**：以下规则适用于所有新旧分配。原 `logs`、`secret_metadata`、`allow_create` 不再参与判断，无须重存。升级前应复核已分配的 Namespace 和 SA 权限，尤其是未绑定环境的 Namespace。

[RC.7](releases/v0.4.0-rc.7.md) 起的配置读取规则如下：

| 业务团队角色 | Pod 日志 | ConfigMap 原文 | Secret 字段 | 预检查与创建 |
| --- | --- | --- | --- | --- |
| 团队管理员 | 可读 | 可读 | 按字段验证后查看值 | 允许 |
| 开发人员 | 可读 | 可读 | 按字段验证后查看值 | 允许 |
| 发布负责人 | 可读 | 可读 | 禁止 | 禁止 |
| 只读成员 | 可读 | 禁止 | 禁止 | 禁止 |

日志须有 `get pods/log` 权限且按次审计。配置类列表只请求宽表和元数据，详情按下述规则读取。无权访问的配置类型不展示在目录、概览、全景图或事件中。上述规则只约束原生资源管理，不改变应用日志、发布审批或 Headlamp 兼容模式。

## 资源变更历史

RC.9（Schema 58）。`rock-server` 使用现有 SA 在已授权 Namespace 内分页 List，再从列表的 `resourceVersion` 开始 Watch，不需要用户保持在线。每 15 秒复核授权；写入事务锁定并核对团队、Namespace UID 和授权修订。查询沿用当前成员、角色、Namespace UID 和 SA 列表权限。团队转移和同名重建不继承其他团队或旧 UID 的快照。

| 对象 | 留存内容 |
| --- | --- |
| Deployment、StatefulSet、DaemonSet、Job、CronJob、Service、Ingress、PVC、ConfigMap | 基线及后续配置变更。去掉 status、运行时元数据、last-applied 和 Deployment revision 注解，以规范化 JSON 摘要去重。 |
| Secret | 变更时间、类型及资源版本，不保存配置正文、注解、字段或值。 |
| Pod | 首次观察与删除，不为容器状态刷新创建快照。 |
| ReplicaSet、Event | 不采集配置历史。 |

资源详情 → History（变更历史）按采集时间倒序展示。`manager` 是 managedFields 中最近的非子资源管理器，仅是工具线索，不能证明是谁发起的。kubectl、Helm 或其他平台的变更走同一通道。断线优先续传；游标过期、进程重启等需要重新 List 时仅补采最后可见状态，标记「基线 / 补采」。完整列表确认缺失时才补记删除。不能恢复采集前或断线期间已消失的中间版本，不替代 Kubernetes Audit。

平台管理 → 系统配置 → Kubernetes 资源变更历史：`GET/PUT /v1/admin/settings/resource-history`，默认 `{"versions":10,"days":14,"deleted_days":7}`。每个 UID 最多 10 条（含基线），采集起最多 14 天，观察到删除后最多 7 天，取最早截止点。条数上限在写入时执行，读取立即过滤超限记录，启动和每小时清理到期数据。修改策略不恢复已清理版本。在线对象仅长期保留去重摘要及范围标识；清理不写集群。

「对比上一条」打开只读双栏视图：左侧是相邻旧版，右侧是选中版本。两侧标明采集时间和 `resourceVersion`，行号独立、滚动同步，增删行以空位对齐，支持跳转到上一处和下一处差异。单条 YAML 预览不加载其他版本。

RC.9 后开发版：History 按团队、Namespace UID、资源类型、名称、UID 和提交成功返回的 `resourceVersion` 关联编辑回执。匹配版本显示「Rock 提交」、提交人、变更字段及已确认的管理标记；无对应快照的近期成功回执单列，不伪造 YAML。其他版本的管理器名称仅标为推测来源。

在保留的快照中，按采集顺序比较 Rock 提交版本中变化的字段。后续首次发现这些字段值变化或缺失时显示「与提交值不一致」，不根据来源猜测原因。再次通过 Rock 明确修改同一字段时，以新提交为准。无关字段变化不算覆盖。Service 端口和 Ingress 路径按编辑时的数组位置比较，重排也可能导致该位置的值变化。旧回执缺字段清单、快照缺失或已过保留期时，不推断覆盖。读取历史不会触发写入。

`GET /v1/teams/:team_id/resources/namespaces/:namespace/:kind/:name/:uid/history` 不返回正文。按需用 `?version=<id>` 读取一份配置，浏览器动态对比相邻版本。已删除资源不在在线列表中，保留期内仍可用原 UID 访问该接口。快照 gzip 压缩后由 Rock 凭证密钥环加密，轮换须保留旧解密密钥。变更历史不执行更新或回退。

## 详情页局部变更

RC.9（R4-18 / R4-19）：**已有资源只在 Details（详情）修改。实时 YAML、历史 YAML、历史双栏对比永久只读。** 新增资源的清单输入不用于覆盖同名对象。详情页通过面包屑返回列表，移除重复的返回按钮。标题右侧从左到右为「修改配置」「刷新」。

点击「修改配置」直接在详情页原位编辑，未开放的字段仍然只读。可在同一对象的多个分区修改，切换容器保留草稿。编辑时标题操作固定在顶部，禁用刷新及其他标签。取消丢弃草稿，不写集群。点击「预检」后仅当集群接受变更时展示只读双栏确认，左侧为当前值，右侧为集群预检后的值，只列实际变化。返回修改保留草稿，须重新预检；「确认保存」一次写入，成功后自动刷新详情。

Deployment、Service 和 Ingress 的 Status（状态）始终只读。Deployment 当前副本 `status.replicas` 留在 Status。Spec（部署配置）中的 `spec.replicas` 支持左右按钮逐个增减和直接输入；到 0 时禁用减号。调整只修改草稿。

容器模板的 `IMAGE_NAME` 必填，包含仓库端口和路径。`IMAGE_TAG` 与 `IMAGE_DIGEST` 独立可选，分别填写标签和完整摘要（如 `sha256:…`），省略分隔符 `:` 和 `@`。只有摘要时标签显示 `-`，两者都没有时显示 `latest（默认）`，不自动写入标签。摘要默认缩略，可展开查看、编辑、清空，复制始终得到完整摘要。

修改 `IMAGE_TAG` 自动清空当前容器草稿的 `IMAGE_DIGEST`，不影响其他容器。可在选定标签后手动填写摘要重新锁定；再次修改标签会再次清空摘要。只改镜像名称或保持标签不变时保留摘要。取消编辑恢复原配置。预检按容器提示解除、保留或重新指定摘要，提交和双栏确认均使用完整的 `image` 引用。集群预检检查资源配置，不保证镜像存在或可拉取。

Resources 的 CPU、内存请求和限制分别选择单位。数值框仅接受非负数，不接受单位文本。CPU 可选 `m`（毫核）或 `Core`（核，提交时无后缀），最小精度为 1 毫核；内存默认只提供 `Mi`、`Gi`、`Ti`。已有值使用其他单位时，仅在该字段保留其原单位选项。空项默认选择 `m` 或 `Mi`。切换单位保留输入的数字，不自动换算；只选单位而未填数字不新增配置，清空已有数值表示删除。预检以完整资源量提交，仅发送已改动的字段。

| 样板 | 单次可改内容 | 边界 |
| --- | --- | --- |
| Deployment | `spec.replicas`、普通容器的 `image` 或 CPU/内存 `requests`、`limits` | HPA 接管时须确认自动调节可能覆盖本次修改。镜像变更需独立确认继承权限和数据访问风险。清空已配置的资源项表示删除该值。 |
| Service | 一个现有 ClusterIP 服务端口的 `port`、`targetPort` | 保留协议、端口名、选择器和分配地址。目标端口支持数字和名称。不会级联更新调用方。 |
| Ingress | 一个现有 HTTP Path 的 `path`、`pathType` 和 `backend.service` 名称与端口 | 后端候选来自同一 Namespace；核验 TCP 服务端口号或名称，不接受 ExternalName。保留 Host、TLS、Class、默认后端和其他路径。 |

镜像预检合并当前 Pod 模板与集群准入结果的风险类别（`image_risks`）。Secret 引用、PVC、其他卷、服务账号、宿主命名空间和额外权限不再单独阻断变更。镜像仓库或路径变化时额外提示 `image_source`。不返回凭证名、凭证值或卷名。允许修改镜像的成员可使新代码在原权限下运行，应通过集群准入策略限制可信来源。

只允许业务团队管理员和开发人员，环境保护与新增资源一致。只在隔离的业务 Namespace 授予操作权。SA 需 `get` Namespace，`get/patch` 目标类型；副本预检还需 `list horizontalpodautoscalers.autoscaling`，Ingress 需 `get services`，候选列表需 `list services`。不自动扩展 RBAC。

RC.9 后开发版：管理归属不再阻止编辑。资源及 Pod 模板上的 Rock、Helm、Argo CD、其他 `managed-by`、`ownerReferences`，以及交付认领、修改副本时的 HPA 都列入预检风险。保存前需单独确认。只提交一次，不修改 Git、Helm values 或交付声明，不轮询或自动重施补丁。Rock 本身也在范围内，修改副本或端口可能中断平台访问。此规则仅适用于资源详情页，不改变交付和维护流程的保护策略。

接口基址 `/v1/teams/:team_id/resources/namespaces/:namespace/:kind/:name/:uid`：

1. `GET .../edit` 实时读取 UID 和 `resourceVersion`，仅投影可修改的分区和值。禁止浏览器传入原始 PATCH、清单、任意 JSON 路径或不属于该分区的字段。
2. `POST .../changes/preflight` 使用 `{resourceVersion,changes:[{section,values}]}`，仅提交修改字段，单对象最多 32 个不同分区。兼容单项 `{resourceVersion,section,values}`，两种结构不可混用。后端按当前对象生成一个 JSON Patch，对 UID 与资源版本执行 `test`，集群 `dryRun=All` 成功且存在实际差异才签发一次性凭证。
3. `POST .../changes/apply` 重送原请求并附 `plan_id`。有镜像差异时需提交 `acknowledge_image_identity:true`，否则返回 409 `EDIT_CONFIRM_IMAGE`；风险类别或差异变化需重新预检。预检返回非空 `managers` 时还须提交 `acknowledge_overwrite:true`，否则返回 409 `EDIT_CONFIRM_OVERWRITE`。重新读取、预检，核对目标、管理标记、差异、用户、成员、团队、Namespace UID、授权修订及 5 min 时效后原子消费凭证，写前复查权限。版本冲突须重新读取，不强制覆盖。请求结果不明时先刷新核对，不自动重试。
4. `resource_submissions` 记录身份、资源、分区、版本、镜像风险类别与结果，不存字段原文；配置历史通过独立 Watch 采集。成功表示 API Server 接受变更，不代表滚动发布完成或流量已通。需要回退时从 History 核对原镜像引用，在详情页重新填写并预检确认；不自动回退整对象。

## 新增资源

[RC.5](releases/v0.4.0-rc.5.md)（Schema 56）在「运行环境 → 资源管理」提供「新增资源」，默认打开 Form。类型列表的快捷入口预选对应模板，Pods 与 Events 页的通用入口默认 Deployment。另支持 YAML 多文档、JSON 单对象或数组、文件导入、格式化和预览。单文件上限 256 KiB，每批 1 至 10 项。

Form 可切换本批次编辑的资源，直接修改原对象，不通过模板重建导入内容。未展示的字段继续参与提交；不兼容的清单留在代码编辑器。模式转换仅保留资源数据，不保留注释和排版。更换类型会替换当前对象，已编辑时要求确认。表单中的 Secret 默认遮蔽，切换至代码视图会显示输入的原文。

Ingress 新路径不预填域名、Class、后端服务和端口。Class 留空则省略 `spec.ingressClassName`。`GET /v1/teams/:team_id/resources/namespaces/:namespace/ingressclasses` 只向有开发权限的成员返回集群中的类名。服务候选来自目标 Namespace，端口按路径提供所选 Service 的 `port` 和 `name`，不使用 `targetPort`。三项均可手填；选择其他服务会清空原端口。使用 Service 后端时必须指定服务名与端口号或端口名。Ingress 名称可用 `rock.check`，Service 名称不能含 `.`，不能用跨命名空间域名作为后端服务名。

三种编辑模式均须手动预检查并确认创建。任意一项失败均不能提交整批。编辑内容、切换模式、导入文件、改变目标命名空间或凭证过期后必须重检。表单的必填项和数值校验不能替代 Kubernetes 预检。预检成功不代表路由已生效或后端可达。

从 v0.4.1 起，创建预检保留左侧 Form、YAML 或 JSON 原稿，整批通过后右侧显示只读「待提交 YAML」。预览来自 Rock 送往 Kubernetes 的规范化请求，不是准入控制器返回的对象，也不包含由集群分配的字段。仅点击「确认创建」才会写入。

- 仅清理顶层 `status`，`metadata` 下的 `uid`、`resourceVersion`、`generation`、`creationTimestamp`、`managedFields`、`selfLink`、`deletionTimestamp`、`deletionGracePeriodSeconds` 以及 `kubectl.kubernetes.io/last-applied-configuration`、`deployment.kubernetes.io/revision` 两个历史注解。不按键名递归删除，保留 ConfigMap 数据和标签中的同名键。其他注解、`ownerReferences` 和 `finalizers` 必须手动核对，错误提示具体字段。
- 预检响应逐项以 `items[].removed` 列出清理路径，仅整批通过才返回与输入同序的 `preview` 数组。包括补全的命名空间和工作负载安全策略。Secret 值以 `[redacted]` 展示，确认时从当前原稿取回原值。预览不写入回执或审计，缺失或资源身份不匹配时前端禁止确认。规范化后的请求仍受同一预检摘要约束。

- 只有团队管理员和开发人员能预检查和提交。请只授权独立业务开发 Namespace；创建工作负载意味着可以运行用户提供的代码。拒绝 `kube-` 前缀；未绑定环境可创建，已关联环境时要求开发、测试或预发且访问级别为 `normal`。SA 需能 `get` 目标 Namespace，并 `create` 对应类型。Rock 不自动修改集群授权。
- 仅允许 Deployment、StatefulSet、DaemonSet、Job、CronJob、ClusterIP 或无头 Service、Ingress、ConfigMap、Opaque Secret、新建 PVC。只接收受限字段，不支持注解、所有者引用、指定 SA、特权容器、Secret 引用挂载或已有卷。模板关闭 SA 令牌挂载，禁止容器提权并移除 Linux capabilities。集群仍须自行配置准入、网络和资源配额。
- `POST /v1/teams/:team_id/resources/namespaces/:namespace/preflight` 接收 `{documents:[...]}`，按所选 Namespace 补缺，冲突则拒绝。经 Kubernetes `dryRun=All` 严格预检全部通过后签发 5 分钟有效的一次性 `plan_id`。`POST` 同一路径下的 `create` 需重送清单与凭证。校验用户、成员、团队、Namespace UID、授权版本与规范化内容；每项写入前重新检查会话、授权和 UID。
- 仅执行创建，不覆盖同名资源。写入中途失败立即停止，不自动删除已创建项。结果未知时先核对列表，部分成功时仅保留缺失项再预检查。按新对象 UID 进入详情。`resource_submissions` 记录预检摘要、身份与逐项结果，不保存清单、Secret 值和集群原始错误。
- 本次不自动建立项目、应用或发布记录。后续更新应先按真实集群对象 UID 确认 Rock 归属，关联应用、制品和环境并遵守发布审批，不以名称推断或静默接管。

## 入口与布局

用户从「运行环境 → 资源管理」进入 `/runtime/resources`，先选范围，再找资源，最后在原处排障。页面标题始终为「资源管理」，与工程项目等页面对齐。标题下方的白色内容容器同时承载左侧资源目录与右侧业务内容，中间以竖线分隔。

```text
Rock        当前团队                                      搜索     个人菜单
主导航       资源管理
             Kubernetes 资源目录         资源工作区
             概览                       Pod 状态、异常、重启与资源分布
             资源全景图                 控制、路由与挂载关系
             工作负载                   Pods     Namespace [dev]   更新时间  刷新
研发中心       Pods                     搜索                       状态筛选
  …           Deployments              名称        就绪    状态    重启    时间
应用中心       StatefulSets              api-7d8     0/1    异常       3    …
  …           DaemonSets                 概览  事件  日志  指标  YAML  拓扑
运行环境       Jobs                      容器、镜像、异常原因、关联应用
  环境总览     CronJobs                  …
  资源管理   网络
               Services
  …           Ingresses
             配置 / 存储 / 诊断（下表所列入口常驻）
收起主导航
```

**主导航只由用户控制，资源目录始终展开。** 两者没有联动状态。右侧按选择展示概览、全景图、资源列表或独立详情，不另设集群选择器。

| 层级 | 布局与操作约定 |
| --- | --- |
| Rock 主导航 | 沿用浅色左栏，默认展开，常规宽 208px、紧凑桌面 195px。底部固定一个收起按钮，收起后约 56px，只保留可访问入口的图标、选中态和悬停/聚焦提示。顶部不加开关。 |
| Kubernetes 资源目录 | 位于内容容器左侧，宽 196px，分类为小标题，资源名左对齐，当前项有底色和 `aria-current`。没有箭头、折叠、隐藏、收藏或单独搜索。高度不足时目录独立滚动。 |
| 资源工作区 | 内容容器填满标题下方可用空间，长内容自然延伸。右侧以资源类型、资源名或「新增资源」为二级标题，操作与数据在容器内。列表保持正常行高，右栏底部显示结果范围、总数、更新时间与分页操作。每页默认 20 项，可选 10、20、50、100 项，与页码按列表范围一起恢复。点击名称后详情替换右侧区域，切换标签不改变左侧位置。 |

## 固定目录

[RC.6](releases/v0.4.0-rc.6.md) 在顶部增加 **概览、资源全景图**，下面保留 **5 组、12 个入口**。普通列表只请求选中的一种资源，不为目录预取数量。Namespace 是范围选择器，不是资源入口。

| 分类 | 英文菜单 | 内容 |
| --- | --- | --- |
| 工作负载 | Pods、Deployments、StatefulSets、DaemonSets、Jobs、CronJobs | 默认 Pods；保留状态、镜像、容器和异常原因筛选，按类型展示诊断。 |
| 网络 | Services、Ingresses | 端口、地址、访问规则及后端。 |
| 配置 | ConfigMaps、Secrets | ConfigMap 直接展示；Secret 按字段验证。只读成员不可见。 |
| 存储 | PersistentVolumeClaims | 可见名称过长时显示 PVC，完整名称通过提示及无障碍名称提供。 |
| 诊断 | Events | 当前 Namespace 的资源事件，支持按类型、原因、对象、来源和消息筛选。 |

RC.2 的 12 种对象包含 ReplicaSet，不含独立 Events。新目录是 **11 种对象 + 1 个事件视图**。在 [目录定义](../../frontend/src/features/resources/catalog.ts) 区分菜单标签、REST 路径和拓扑用的对象类型；不要删除 ReplicaSet 查询、对象诊断或 `Deployment → ReplicaSet → Pod` 归属链。节点、集群存储、RBAC、CRD 等集群管理能力不在本轮范围。

## Namespace 概览与全景图

- `kind=overview` 展示 Pod 状态分布、目录内各资源数量、需要关注的状态和 Pod 累计重启数。没有权限读取的类型不计为零。只读成员不请求、不展示配置资源及其关联。点击资源名称按 UID 定位详情。
- `kind=panorama` 展示当前 Namespace 的关系图及未关联对象。默认隐藏 `Idle` 资源及其连线，包括已缩容到零的旧 ReplicaSet；勾选「显示 Idle」可恢复，不影响概览统计。搜索名称或类型可聚焦匹配对象及直接关联，支持缩放，每页最多 80 条关系。ReplicaSet 是中间节点，点击聚焦关系，不单设列表。顶部切换 Namespace 保持当前视图。
- 两个入口按需使用 `GET /v1/teams/:team_id/resources/namespaces/:namespace/panorama`，不逐对象读取拓扑。响应为 `items`、`unavailable` 和 `observed_at`，只返回节点摘要与已解析的 UID。服务端最多并发读 3 类，15 秒超时，最多 2500 个节点、10000 条非控制关系。各类列表并非同一时刻的事务快照。单类被拒标为不可读；授权撤销、Namespace UID 变化或读取超限则拒绝整次结果。
- 控制关系校验控制器种类、名称与 UID；Ingress 后端引用同 Namespace 的 Service，非空 Service 选择器匹配 Pod 标签；Pod 卷关联直接声明的 PVC、ConfigMap、Secret。连线表示声明或选择关系，不证明网络可达、端点就绪或挂载成功。标签和选择器不下发，不读取配置正文。

## 资源列表与独立详情

- 11 种资源共用[列表](../../frontend/src/features/resources/ResourceTable.vue)和[详情](../../frontend/src/features/resources/ResourceDetail.vue)。列表标题显示类型与总数，右侧放 Namespace、刷新和有权限的创建入口。工作负载和 PVC 按状态筛选，计数取自完整快照，搜索后每页最多 20 项。
- [宽表](../../frontend/src/features/resources/WideTable.vue)与 `kubectl get <资源> -o wide` 使用同一集群的 `meta.k8s.io/v1 Table`，含所有优先级的列。`items[].wide` 依次给出大写 `column` 和文本 `value`。搜索包括列值，悬停 AGE 显示创建时间。普通资源随表请求对象以校验身份、投影详情，不向前端透传对象。集群只返回普通列表时沿用摘要布局。概览、拓扑、对象事件不附加宽表。
- Deployments 典型列为 `NAME READY UP-TO-DATE AVAILABLE AGE CONTAINERS IMAGES SELECTOR`。Pods 在全部原生列后固定 `LOGS` 操作。列随集群版本变化；列表单行显示，长字段悬停查看，超宽仅在表内滚动。
- 详情页头展示名称、类型、Namespace、创建时间、可用状态、刷新及返回同类型列表。工作负载提供详情、事件、拓扑、YAML；Pod 另有日志、指标。网络、存储和配置类按类型展示属性和 YAML。
- `GET /v1/teams/:team_id/resources/namespaces/:namespace/:kind/:name/:uid/yaml` 读取集群当前对象，校验类型、版本、名称、Namespace 及 UID。所有资源统一省略 `metadata.managedFields`，不提供显示开关。非 Secret 保留其他字段，包括注解、命令、明文环境变量和状态。可查看该资源的成员都能看到这些信息，请勿在其中存放凭证。此视图包含其他系统字段，不能原样用于新增资源。
- Deployment 列表和详情分别展示 `ready/desired`、`updated`、`available`，详情补充 `strategy`，不由就绪数推算可用数。控制器详情打开时读取一次拓扑，关联 Pods 与拓扑标签共用结果。关联仅使用服务端校验过的控制器链；`nodes[].pod` 投影创建时间、节点、Pod IP、状态原因、就绪数、期望数与重启数，不逐个查询 Pod。Pods 宽表保留原生 IP 列，关联 Pods 无地址时显示「未分配」。拓扑失败不等价于没有关联 Pod。
- 点击关联 Pod 名称或「查看异常 Pod」按 UID 打开实例。展示 Pod IP、节点、所属资源、普通及初始化容器和实际镜像 ID。Pod 列表和关联表的日志入口打开默认业务容器；容器行的日志入口定位指定容器。仅打开详情不会读取日志，外部 UID 链接默认进入详情标签。

### 工作负载详情字段

打开「详情」标签时按 `GET /v1/teams/:team_id/resources/namespaces/:namespace/:kind/:name/:uid/details` 单独读取工作负载，使用 Rock SA 的对象 `get` 权限。服务端复核团队身份、Namespace 授权及 UID，按名称和 UID 核对对象。读取失败时提示并允许重试，不将失败解释为未配置。列表、日志不附带这份扩展数据。

- Pod：节点 IP、QoS、启动时间、调度器、DNS 与重启策略、终止宽限期；区分当前和上次退出记录。容器及控制器模板可按名称切换，展示 CPU/内存请求和限制、端口、拉取策略、探针方式与时序。请求和限制不是实时用量。
- Deployment：当前和不可用副本数、滚动策略的百分比或绝对数、最短就绪秒数、进度超时、历史版本上限、配置与观测代次。StatefulSet、DaemonSet 采用各自的更新策略；Job 和 CronJob 按类型提供并行与重试、调度策略、执行时间。
- [字段投影](../../backend/internal/controlplane/resources/details.go)仅展示选定的应用标识标签和标准状态条件、变化时间及允许的原因；不返回注解、环境变量、命令、探针内容、终止消息或状态消息。Service 补充 IP 协议族、会话亲和性和流量策略，Ingress 只补充 TLS 主机、不展示密钥名称，PVC 补充卷模式。

## 配置字段

- ConfigMap 与 Secret 列表的 Table 只携带元数据，允许 `NAME DATA AGE` 和 Secret 的 `TYPE`。`DATA` 只能是非负整数计数，不返回字段名和值。协商仅可回退到 `PartialObjectMetadataList`，不请求完整配置列表。
- Rock SA 需要对应类型的 `list`（列表）和 `get`（详情、YAML、验证及读取字段）权限。原生接口复核团队角色、Namespace 授权及资源 UID。Headlamp 使用独立身份，不受此处的字段验证约束。
- ConfigMap 的 `details` 和 `yaml` 直接返回 `data`，`binaryData` 保持 Kubernetes 的 Base64 表示。不会识别或隐藏敏感内容，请勿将口令放入 ConfigMap。
- Secret YAML 在服务端遮挡 `data` 和 `stringData` 的全部值，移除 `metadata.annotations` 和 `metadata.managedFields`，避免通过历史配置副本泄露字段值。
- Secret 的 `details` 和 `yaml` 仅返回字段名与固定占位符。点击字段的「已隐藏」标签后，向该对象的 `POST .../challenge` 申请图形验证码，填写当前用户登录密码和验证码后通过 `POST .../reveal` 读取单个值。验证码有效期 2 分钟，绑定会话、用户、团队成员关系、Namespace、对象名、UID、资源版本和字段名。每个会话仅保留最新验证，提交一次即失效。对象有变更须刷新后重新验证。
- 仅验证成功才展示和复制解码一次后的文本原文，非文本字节标注并以 HEX 展示和复制。一次只显示一个值，可手动隐藏；30 秒后或页面转入后台时自动隐藏。隐藏不会清除系统剪贴板。响应禁止缓存，服务日志不记录密码、验证码或字段值。部署时使用 HTTPS。

## Pod 日志跟随

详情页选择普通或初始化容器、当前或上一次实例、末尾行数与时间范围。当前实例停在底部时自动跟随，无跟随开关。上滚、搜索或筛选时保留当前阅读位置，继续接收更新；有新内容时底栏提供「有新日志，直达最新」，有筛选时明确提示会清除筛选。无筛选时滚回底部也能恢复跟随。隐藏页面时断开连接，返回后重新查询。切换容器重置为当前实例，变更读取范围清空旧内容，失败清空结果并等待手动重试。

`logs/:container` 仅允许单值 `sinceSeconds`（300、900、3600、21600、86400）、`tailLines`（200、500、1000、2000、5000）、`previous`（true、false）。默认末 200 行，不限制时间，手动选择时间范围后才发送 `sinceSeconds`。仅展示最近所选行数，不分页、不向前续读。满 5000 行时在首行上方提示「Rock 仅展示最近 5000 行日志。如需更早的日志，请联系运维人员。」快照和流式批次另有字节保护，默认 64 KiB，5000 行档为 2 MiB，长行可能导致实际返回行数减少。

普通 GET 返回 JSON 快照。当前实例请求使用 `Accept: text/event-stream` 和团队请求头，后端以 `follow=true` 读取 Kubernetes 同一条流的初始尾部与后续内容。按批脱敏、复核 Namespace 和 Pod UID、团队成员与会话；空闲约 5 秒发一次心跳。每条连接在下发首批数据前完成读取审计；失败或撤权停止下发。单次连接最长两分钟，正常结束后 5 秒重新读取最新窗口，不跨连接拼接。反向代理需允许流式响应并关闭缓冲。

「上一次实例」通过 Kubernetes Pod 日志接口的 `previous=true` 读取同一 Pod UID、同一容器名上一次退出的日志，等价于 `kubectl logs -p`。不限定异常退出，也不包括滚动发布替换掉的 Pod。只读快照，不跟随。Rock 不持久化日志，不保证重连或高频输出时历史完整。

日志区提供行号、本地时间戳、自动换行、放大和首末行跳转。正文按字面量忽略大小写搜索，按行定位，默认保留上下文，可只显示匹配行；级别按常见文本标记推断，堆栈续行未必带有级别。搜索词不发往服务端。复制和下载仅处理当前显示行的脱敏文本，保留原始时间戳或按开关隐藏，不包含界面行号。应用仍应在输出前自行过滤敏感信息。

## 导航与状态

[面包屑](../../frontend/src/features/resources/ResourceBreadcrumb.vue)从「资源管理」起，不重复左侧分组「运行环境」。例如 `资源管理 > Deployments > db > Pods > db-755948656d-9lr4z`：

- `资源管理` 打开当前团队和 Namespace 的概览；`Deployments` 返回该 Namespace 的 Deployment 列表。`db` 打开 Deployment 详情，名称旁的下拉按钮切换 Deployment；在下属列表切换时保留列表视图。
- `db > Pods` 和该 Pod 详情的返回按钮打开 `db` 的 Pod 列表；左侧 `Pods` 仍展示整个 Namespace。下属列表通过 `owner_kind`、`owner_name`、`owner_uid` 定位控制器，刷新时重新校验拓扑，按资源 UID 和直接属主 UID 与列表取交集。滚动发布包含同一 Deployment 的多个 ReplicaSet，不按名称或标签猜测；上级失效不退回全量。列表筛选与分页按上级 UID 隔离。
- 详情页末项为当前资源名，可搜索切换同级对象；在日志中切换 Pod 仍打开日志。受控 Pod 的详情与拓扑标签共用查询，沿已验证的 UID 链展示上级，跳过没有列表的 ReplicaSet。展开切换器时才请求上级拓扑，未确认归属的受控对象不开放跨范围切换。

1. **主导航偏好。** [Vue 外壳](../../frontend/src/app/Shell.vue) 与 [旧页面导航](../../backend/internal/controlplane/web/assets/navigation.js) 共用 `rock.nav.collapsed.v1.<user_id>` 布尔约定。确认登录身份后读取本浏览器偏好，仅点击或键盘触发底部按钮时写入。首次使用、偏好损坏或存储不可用时默认展开，存储失败时本页仍可操作。退出清空内存状态，不删除用户偏好；换账号不继承。切团队、进出资源页、刷新、改变窗口尺寸都不得改写偏好。窄屏临时遮罩单独处理。
2. **入口与链接。** 未选团队显示团队选择；已选团队先加载授权 Namespace，默认取首个。无授权展示团队 ID 和只读配置提示，禁止手输或查询全部 Namespace。保留 `/runtime/resources?team=…&namespace=…&pod_uid=…`。可选 `kind` 接受目录中的小写 REST 路径以及 `overview`、`panorama`，缺省为 `pods`。`pod_uid` 仅适用于 Pods，其他可定位对象使用 `resource_uid`，Events、概览与全景图不接受 UID。参数只用于页面定位，不透传给资源 API。
3. **切换与返回。** 切类型保留 Namespace，切 Namespace 保留类型，离开详情清空诊断结果和旧 UID。工作区内按 Namespace 和类型分别在内存中保留资源列表的搜索、状态、页码和滚动位置；返回时重新读取列表，页码超限时回到最后一页。整页刷新按 URL 重新定位，筛选不持久化。切团队先取消请求并清空旧数据和定位参数，再查询新团队授权。处理同路径参数变化和浏览器前进/后退；失效链接提示重新选择，不能静默打开另一团队、Namespace 或同名实例。
4. **读取与错误。** 沿用 [Resources.vue](../../frontend/src/features/Resources.vue) 的会话取消和请求序号，迟到响应不得覆盖新选择。刷新先复核授权。区分加载中、空列表、筛选无结果、权限不足、超限和暂时不可用。单一类型被拒仍可切换其他类型；失去团队或 Namespace 权限立即清空对应数据。禁止自动转入 Headlamp。

## Events 读取契约

RC.2 的[对象事件](../../backend/internal/controlplane/resources/diagnostics.go)依赖 `involvedObject.uid`，继续服务详情页。新增视图不遍历对象逐个拉事件，也不放宽现有 UID 校验。

- **接口：** `GET /v1/teams/:team_id/resources/namespaces/:namespace/events`。在[现有资源处理器](../../backend/internal/controlplane/httpapi/resources.go) 中仅当 `kind=events` 且 `action` 为空时分派至新增 `ResourceReader.ListEvents`。拒绝额外查询参数及事件对象的 YAML、日志、拓扑等操作。响应沿用 `items` 和 `observed_at`，禁止缓存。
- **身份：** 四种有效团队角色均可读取授权范围内的摘要。校验会话、`X-Active-Team-Id` 与路径、成员身份和角色；读取前后复核授权、Namespace UID 及 Active 状态。仅用 `rock-server` 挂载的 ServiceAccount 短期 Token 和 CA，在目标 Namespace 执行 `list events`。缺少权限报告 RBAC 错误，不扩大默认授权，不借用兼容凭证。
- **字段：** 每项返回事件 `uid`、`at`、`type`、`reason`、`count`、`object: {kind, name, uid}` 及集群提供的 `wide`。校验事件与目标的 Namespace、目标 API 组、类型、名称与 UID。仅展示有读取权限的受支持非 Secret 对象及 ReplicaSet 的事件，忽略未知、跨范围或无效引用。页面不是完整审计历史。
- **原文可见性：** 授权范围内四种团队角色都可查看宽表的 `MESSAGE` 原文及 `SOURCE`（可能含来源主机）。消息按纯文本显示，点击展开，可能包含敏感信息。工作负载详情中的对象事件仍仅返回摘要，不附带原文或来源。
- **定位：** 时间倒序，同时间按事件 UID 稳定排序，缺失时间排末尾。事件引用不证明对象仍存活；仅在重新验证目标 UID 后定位，已删除或重建时提示变化。ReplicaSet 仅展示事件引用，不增加菜单。
- **边界：** 沿用 15 秒、每页 100 条、最多 25 页、每页 8 MiB 限制，超限整次失败。复用 401、403、409、413、503 错误语义。筛选在前端本次结果内完成，手动刷新，不新增 watch、数据库、集群代理或事件持久化。

## Rock 交付信息

在工作负载详情内复用[拓扑关联](../../backend/internal/controlplane/persistence/resource_topology.go)和[关联应用组件](../../frontend/src/features/resources/ResourceTopology.vue)，按需读取，不为每一行请求拓扑。将观测到的容器及镜像与 Rock 记录中的应用、组件、版本和发布 ID 分开展示。保留进入「运行环境」「发布版本」的授权链接，多个匹配逐项列出。

只有团队、Namespace UID、当前绑定代次和有效观测中的 Pod 名称与 UID 一致时才展示关联。现有接口不区分未绑定和观测过期，两者都提示暂无可确认的关联；查询失败单独展示并可重试，不影响原生诊断。不根据镜像标签或名称推断所属项目、Commit、环境或发布时间。外部资源不触发接管或写操作。

## 实施与验收

按 [实施计划](implementation.md) 分批交付。浏览器排障在一次性 K3s 安装中完成；`rock-test` 额外核对 Argo 部署、服务账号权限及事件与实例的对应关系。

| 验收面 | 必须通过的场景 |
| --- | --- |
| [桌面导航](../../dev/controlplane/check-navigation.cjs) | 1280×720、1366×768、1440×900、1920×1080 验证展开和收起。两套外壳往返、刷新、切团队、重新登录、换账号、禁用存储；按钮有可访问名称和 `aria-expanded`，图标可区分，键盘可达，无整页横向溢出。 |
| [资源页面](../../frontend/resources.test.cjs) | 概览、关系图、5 组 12 项顺序、无分类开关、按需读取、旧 Pod 链接、返回导航、慢响应与撤权、Secret 拒绝、ReplicaSet 拓扑、日志长行与跟随暂停、外部资源及交付链接。 |
| [资源面包屑](../../dev/k3s/check-resources.mjs) | 在隔离 K3s 安装中，从 `rock-fault` 进入 Pod 详情，核对实例选择器和上级 UID；点击 `Pods` 并刷新后仍只显示该 Deployment 的副本。切换到零副本 `external-demo` 应显示空列表，连续后退恢复原列表和详情。在故障与恢复两种状态下分别验证。 |
| 服务端 | 覆盖四角色、跨团队、Namespace 同名重建、分页中撤权、非法引用、宽表原文与对象摘要隔离、超限失败；验证对象事件仍限 UID，四角色可读 Pod 日志并完成审计。 |
| [K3s 原生回归](../../dev/k3s/check-resources.mjs) | 在 `rock-test` 以 Rock SA 定位异常 Pod，从 Events 核对事件，查看详情和恢复结果。无 Headlamp 依赖时通过，再验证兼容入口按配置独立可用。保留桌面截图、测试输出和隔离证据；不自动打标签或发布。 |
