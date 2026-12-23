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

| 业务团队角色 | Pod 日志 | Secret / ConfigMap 列表、详情、脱敏 YAML | 预检查与创建 |
| --- | --- | --- | --- |
| 团队管理员 | 可读 | 可读 | 允许 |
| 开发人员 | 可读 | 可读 | 允许 |
| 发布负责人 | 可读 | 可读 | 禁止 |
| 只读成员 | 可读 | 禁止 | 禁止 |

日志须有 `get pods/log` 权限且按次审计。配置类仅请求部分元数据，不返回键值、注解或原始清单。只读成员也不返回配置对象的事件。上述规则只约束原生资源管理，不改变应用日志、发布审批或 Headlamp 兼容模式。

## 新增资源

[RC.5](releases/v0.4.0-rc.5.md)（Schema 56）在「运行环境 → 资源管理」提供「新增资源」，默认打开 Form。类型列表的快捷入口预选对应模板，Pods 与 Events 页的通用入口默认 Deployment。另支持 YAML 多文档、JSON 单对象或数组、文件导入、格式化和预览。单文件上限 256 KiB，每批 1 至 10 项。列表中的已脱敏 YAML 不是可直接复制的备份。

Form 可切换本批次编辑的资源，直接修改原对象，不通过模板重建导入内容。未展示的字段继续参与提交；不兼容的清单留在代码编辑器。模式转换仅保留资源数据，不保留注释和排版。更换类型会替换当前对象，已编辑时要求确认。表单中的 Secret 默认遮蔽，切换至代码视图会显示输入的原文。

三种编辑模式均须手动预检查并确认创建。任意一项失败均不能提交整批。编辑内容、切换模式、导入文件、改变目标命名空间或凭证过期后必须重检。表单的必填项和数值校验不能替代 Kubernetes 预检。

- 只有团队管理员和开发人员能预检查和提交。请只授权独立业务开发 Namespace；创建工作负载意味着可以运行用户提供的代码。拒绝 `kube-` 前缀；未绑定环境可创建，已关联环境时要求开发、测试或预发且访问级别为 `normal`。SA 需能 `get` 目标 Namespace，并 `create` 对应类型。Rock 不自动修改集群授权。
- 仅允许 Deployment、StatefulSet、DaemonSet、Job、CronJob、ClusterIP 或无头 Service、Ingress、ConfigMap、Opaque Secret、新建 PVC。只接收受限字段，不支持注解、所有者引用、指定 SA、特权容器、Secret 引用挂载或已有卷。模板关闭 SA 令牌挂载，禁止容器提权并移除 Linux capabilities。集群仍须自行配置准入、网络和资源配额。
- `POST /v1/teams/:team_id/resources/namespaces/:namespace/preflight` 接收 `{documents:[...]}`，按所选 Namespace 补缺，冲突则拒绝。经 Kubernetes `dryRun=All` 严格预检全部通过后签发 5 分钟有效的一次性 `plan_id`。`POST` 同一路径下的 `create` 需重送清单与凭证。校验用户、成员、团队、Namespace UID、授权版本与规范化内容；每项写入前重新检查会话、授权和 UID。
- 仅执行创建，不覆盖同名资源。写入中途失败立即停止，不自动删除已创建项。结果未知时先核对列表，部分成功时仅保留缺失项再预检查。按新对象 UID 进入详情。`resource_submissions` 记录预检摘要、身份与逐项结果，不保存清单、Secret 值和集群原始错误。
- 本次不自动建立项目、应用或发布记录。后续更新应先按真实集群对象 UID 确认 Rock 归属，关联应用、制品和环境并遵守发布审批，不以名称推断或静默接管。

## 入口与布局

用户从「运行环境 → 资源管理」进入 `/runtime/resources`，先选范围，再找资源，最后在原处排障。借鉴 Headlamp 的左侧资源目录，保留 Rock 的团队上下文、权限和交付记录。独立的 [Headlamp 兼容入口](headlamp.md) 不变。

```text
Rock        当前团队                                      搜索     个人菜单
主导航       Kubernetes 资源目录         资源工作区
             工作负载                   Pods     Namespace [dev]   更新时间  刷新
研发中心       Pods                     搜索                       状态筛选
  …           Deployments              名称        就绪    状态    重启    时间
应用中心       StatefulSets              api-7d8     0/1    异常       3    …
  …           DaemonSets                 概览  事件  日志  指标  YAML  拓扑
运行环境       Jobs                      容器、镜像、异常原因、关联应用
  环境总览     CronJobs                  …
  资源管理   网络
  Headlamp     Services
  …           Ingresses
             配置 / 存储 / 诊断（下表所列入口常驻）
收起主导航
```

**主导航只由用户控制，资源目录始终展开。** 两者没有联动状态。右侧是一个列表及其行内详情，不再同时出现顶部资源标签、第四列详情或额外的集群选择器。

| 层级 | 布局与操作约定 |
| --- | --- |
| Rock 主导航 | 沿用深色左栏，默认展开，常规宽 208px、紧凑桌面 195px。底部固定一个图标按钮，收起后约 56px，只保留可访问入口的图标、选中态和悬停/聚焦提示。顶部不加开关。 |
| Kubernetes 资源目录 | 仅在原生资源页内显示。浅色底，建议宽 200px，分类为小标题，资源名左对齐，当前项有底色和 `aria-current`。没有箭头、折叠、隐藏、收藏或单独搜索。高度不足时目录独立滚动。 |
| 资源工作区 | 使用剩余宽度，保留宽页面上限。表头、过滤和列表对齐，超宽内容在表格内滚动。详情沿用行内展开，切换详情标签不改变左侧位置。 |

## 固定目录

共 **5 组、12 个入口**，按下表顺序排列。只请求选中的一种资源，不为目录预取数量。Namespace 是范围选择器，不是资源入口。

| 分类 | 英文菜单 | 内容 |
| --- | --- | --- |
| 工作负载 | Pods、Deployments、StatefulSets、DaemonSets、Jobs、CronJobs | 默认 Pods；保留状态、镜像、容器和异常原因筛选，按类型展示诊断。 |
| 网络 | Services、Ingresses | 端口、地址、访问规则及后端。 |
| 配置 | ConfigMaps、Secrets | 仅展示允许的元数据；只读成员不可见。 |
| 存储 | PersistentVolumeClaims | 可见名称过长时显示 PVC，完整名称通过提示及无障碍名称提供。 |
| 诊断 | Events | 当前 Namespace 的事件摘要，支持按类型、原因和对象筛选。 |

RC.2 的 12 种对象包含 ReplicaSet，不含独立 Events。新目录是 **11 种对象 + 1 个事件视图**。在 [目录定义](../../frontend/src/features/resources/catalog.ts) 区分菜单标签、REST 路径和拓扑用的对象类型；不要删除 ReplicaSet 查询、对象诊断或 `Deployment → ReplicaSet → Pod` 归属链。节点、集群存储、RBAC、CRD 等集群管理能力不在本轮范围。

## 导航与状态

1. **主导航偏好。** [Vue 外壳](../../frontend/src/app/Shell.vue) 与 [旧页面导航](../../backend/internal/controlplane/web/assets/navigation.js) 共用 `rock.nav.collapsed.v1.<user_id>` 布尔约定。确认登录身份后读取本浏览器偏好，仅点击或键盘触发底部按钮时写入。首次使用、偏好损坏或存储不可用时默认展开，存储失败时本页仍可操作。退出清空内存状态，不删除用户偏好；换账号不继承。切团队、进出资源页、刷新、改变窗口尺寸都不得改写偏好。窄屏临时遮罩单独处理。
2. **入口与链接。** 未选团队显示团队选择；已选团队先加载授权 Namespace，默认取首个。无授权展示团队 ID 和只读配置提示，禁止手输或查询全部 Namespace。保留 `/runtime/resources?team=…&namespace=…&pod_uid=…`。新增可选 `kind`，仅接受目录中的小写 REST 路径，缺省为 `pods`。`pod_uid` 仅适用于 Pods，其他可定位对象使用 `resource_uid`，Events 本身不接受 UID。参数只用于页面定位，不透传给资源 API。
3. **切换与返回。** 切类型保留 Namespace，切 Namespace 保留类型，均清空筛选、展开行、诊断结果和旧 UID。切团队先取消请求并清空旧数据和定位参数，再查询新团队授权。处理同路径参数变化和浏览器前进/后退；失效链接提示重新选择，不能静默打开另一团队、Namespace 或同名实例。
4. **读取与错误。** 沿用 [Resources.vue](../../frontend/src/features/Resources.vue) 的会话取消和请求序号，迟到响应不得覆盖新选择。刷新先复核授权。区分加载中、空列表、筛选无结果、权限不足、超限和暂时不可用。单一类型被拒仍可切换其他类型；失去团队或 Namespace 权限立即清空对应数据。禁止自动转入 Headlamp。

## Events 读取契约

RC.2 的[对象事件](../../backend/internal/controlplane/resources/diagnostics.go)依赖 `involvedObject.uid`，继续服务详情页。新增视图不遍历对象逐个拉事件，也不放宽现有 UID 校验。

- **接口：** `GET /v1/teams/:team_id/resources/namespaces/:namespace/events`。在[现有资源处理器](../../backend/internal/controlplane/httpapi/resources.go) 中仅当 `kind=events` 且 `action` 为空时分派至新增 `ResourceReader.ListEvents`。拒绝额外查询参数及事件对象的 YAML、日志、拓扑等操作。响应沿用 `items` 和 `observed_at`，禁止缓存。
- **身份：** 四种有效团队角色均可读取授权范围内的摘要。校验会话、`X-Active-Team-Id` 与路径、成员身份和角色；读取前后复核授权、Namespace UID 及 Active 状态。仅用 `rock-server` 挂载的 ServiceAccount 短期 Token 和 CA，在目标 Namespace 执行 `list events`。缺少权限报告 RBAC 错误，不扩大默认授权，不借用兼容凭证。
- **字段：** 每项仅返回事件 `uid`、`at`、`type`、`reason`、`count` 和 `object: {kind, name, uid}`。验证事件与目标引用属于当前 Namespace，校验目标 API 组、类型、名称与 UID。首版仅展示上述目录中的非 Secret 对象及 ReplicaSet 的事件，忽略未知、跨范围或无效引用。页面明确标识为「受支持资源事件」，不宣称完整审计历史。
- **脱敏：** 类型限定 Normal、Warning、Other；复用既有原因白名单、次数与时间回退规则。不输出原文消息、自由文本、额外元数据、凭证或来源字段。时间倒序，同时间按事件 UID 稳定排序，缺失时间排末尾。事件引用不证明对象仍存活；仅在重新验证目标 UID 后定位，已删除或重建时提示变化。ReplicaSet 仅展示事件引用，不增加菜单。
- **边界：** 沿用 15 秒、每页 100 条、最多 25 页、每页 8 MiB 限制，超限整次失败。复用 401、403、409、413、503 错误语义。筛选在前端本次结果内完成，手动刷新，不新增 watch、数据库、集群代理或事件持久化。

## Rock 交付信息

在工作负载详情内复用[拓扑关联](../../backend/internal/controlplane/persistence/resource_topology.go)和[关联应用组件](../../frontend/src/features/resources/ResourceTopology.vue)，按需读取，不为每一行请求拓扑。将观测到的容器及镜像与 Rock 记录中的应用、组件、版本和发布 ID 分开展示。保留进入「运行环境」「发布版本」的授权链接，多个匹配逐项列出。

只有团队、Namespace UID、当前绑定代次和有效观测中的 Pod 名称与 UID 一致时才展示关联。现有接口不区分未绑定和观测过期，两者都提示暂无可确认的关联；查询失败单独展示并可重试，不影响原生诊断。不根据镜像标签或名称推断所属项目、Commit、环境或发布时间。外部资源不触发接管或写操作。

## 实施与验收

按 [实施计划](implementation.md) 分批交付。浏览器排障在一次性 K3s 安装中完成；`rock-test` 额外核对 Argo 部署、服务账号权限及事件与实例的对应关系。

| 验收面 | 必须通过的场景 |
| --- | --- |
| [桌面导航](../../dev/controlplane/check-navigation.cjs) | 1280×720、1366×768、1440×900、1920×1080 验证展开和收起。两套外壳往返、刷新、切团队、重新登录、换账号、禁用存储；按钮有可访问名称和 `aria-expanded`，图标可区分，键盘可达，无整页横向溢出。 |
| [资源页面](../../frontend/resources.test.cjs) | 5 组 12 项顺序、无分类开关、只请求当前类型、旧 Pod 链接、返回导航、慢响应与撤权、Secret 拒绝、ReplicaSet 拓扑、外部资源及交付链接。 |
| 服务端 | 覆盖四角色、跨团队、Namespace 同名重建、分页中撤权、非法引用、恶意消息脱敏、超限失败；验证对象事件仍限 UID，四角色可读 Pod 日志并完成审计。 |
| [K3s 原生回归](../../dev/k3s/check-resources.mjs) | 在 `rock-test` 以 Rock SA 定位异常 Pod，从 Events 核对事件，查看详情和恢复结果。无 Headlamp 依赖时通过，再验证兼容入口按配置独立可用。保留桌面截图、测试输出和隔离证据；不自动打标签或发布。 |
