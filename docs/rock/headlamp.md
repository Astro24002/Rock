# Kubernetes 资源管理：从 Headlamp 到 Rock 原生页面

2026-12-22 · [REQ-15、REQ-16](product.md#需求目录) · [ADR-12](architecture.md#决策记录) · 目标设计，非上线记录。任务、依赖与验收状态以 [backlog.json](backlog.json) 为准。

| 版本 | 用户在「运行环境 → 资源管理」看到什么 | 完成标志 |
| --- | --- | --- |
| v0.2.0 | 以现有 `rock-server`、Helm 和 D4 观测为升级基线 | [R2-05 候选记录](evidence/R2-05.md)，不追加功能 |
| v0.3.0 / R3 | 登录 Rock 后直接使用嵌入的 Headlamp，单集群、受信任内部试用 | 在真实隔离 K3s 上完成下方排障，不以页面能打开为准 |
| v0.4.0 / R4 | 同一入口改为受 Rock 授权的原生页面，面向当前团队和环境 | 无 Headlamp 服务、API 或临时管理员凭证，仍能完成同一排障 |

两个版本都不扩展 CI、CD、Sandbox、多集群或通用集群管理。只为本线做必要的兼容修复、权限、测试与升级工作。既有发布和回滚仍走 Rock，生产执行保持关闭。没有预排后续版本。

## v0.3.2-rc.3：入口与授权分离

自 v0.4.0-rc.2 起，原生「运行环境 → 资源管理」固定为 `/runtime/resources`，默认另行显示「Headlamp」兼容入口 `/runtime/headlamp`。无 Secret 引用时仅展示提示，不加载 iframe，不部署上游，不注册代理。仅为可信用户显式配置 `headlamp.trustedUsersOnly=true` 和 `headlamp.existingSecret` 后才部署上游并关闭注册；Token 文件缺失时代理返回 503，不回退到其他身份。设置 `headlamp.enabled=false` 可隐藏入口并移除代理。

Rock 主容器单独挂载 ServiceAccount 的短期 Token、CA 和命名空间。原生功能校验团队和 Namespace 授权后使用此身份访问 Kubernetes。默认不附加 RBAC 角色，不向 Headlamp 或浏览器传递这组凭证。

## v0.3.0：嵌入可用

1. **先验证接入条件。** 对固定上游版本做最小可复现实验，记录镜像摘要、许可、认证方式和必需配置。实测嵌入响应头、静态资源子路径、深链、重定向、HTTP 和日志长连接。不得用关闭全站安全策略、浏览器保存管理员 Token 或开放独立入口来绕过不兼容。
2. **安装可选。** Chart 默认关闭；启用后增加 `rock-headlamp` 工作负载和仅集群内可达的 Service。限制入站来源为代理，不新增公网入口、NGINX 或管理员绑定。只引用预置 Secret，不将密钥写入 values、仓库或 Helm 发布记录。停用后清理受 Chart 管理的临时资源，不删除用户持有的 Secret。
3. **共用登录，不伪称权限隔离。** `rock-server` 校验 Rock 会话，向固定上游代理请求。清除外来身份头，不转发 Rock Cookie，凭证只由服务端使用。校验请求来源、限制重定向、处理长连接撤销；退出及过期后不能继续访问。组件不可达时提供重试，不阻断 Rock 启动、登录和交付。
4. **入口稳定。** 沿用桌面外壳和全局团队选择，在右侧工作区嵌入，不新设一级导航。显示真实集群标识与共享管理员提示。切换团队不代表切换 Kubernetes 身份。禁用时隐藏入口并关闭代理，直接访问旧地址也不能进入。

**临时权限例外只适用于隔离试用集群。** 使用提供的集群管理员 Token，不映射团队角色。任何能登录该实例的人，包括只读成员，都可能读取整个集群的 Secret、修改资源或绕过审批。仅允许所有登录者都受信任且注册入口受控的专用实例；仅隔离 namespace 不足以限制管理员。不能把这一模式用于生产或真实多租户，不能将该凭证复用到 Rock 观测、交付或原生 API。条件不满足时保持关闭。停用时由凭证所有者撤销专用 Token 并复核失效。

## v0.4.0：原生核心可用

原生工作区展示当前团队授权 Namespace 中的全部受支持资源，不以应用绑定或 Rock 发布记录作为可见条件。平台管理员在 Rock 将每个 Namespace 独占分配给一个团队，团队管理员将其绑定到环境。团队和逻辑环境均可包含多个 Namespace。服务端校验成员、授权、Namespace UID 和资源范围，无授权时不回退到全局集群。

| 核心页面 | 必需能力 |
| --- | --- |
| 资源概览与详情 | Pod、Deployment、ReplicaSet、StatefulSet、DaemonSet、Job、CronJob；期望和实际镜像、就绪数、重启原因。列表与详情展示选定字段，YAML 单独读取集群当前对象。 |
| 网络、配置、存储 | Service、Ingress、ConfigMap、Secret、PVC。配置读取按[字段权限](resource-workspace.md#配置字段)执行。 |
| 实例排障 | 按 UID 读取事件、有界容器日志与刷新结果；沿用 [D4 日志与审计约束](operations.md#运行数据)。失联、过期、无权限和无数据分别展示。 |
| 应用关联 | 从应用版本定位工作负载和实例，回到发布记录；基础资源拓扑不冒充网络流量图。展示 CPU、内存，缺少指标源时明确不可用。 |
| 资源变更 | 团队管理员和开发人员在授权且未受保护的范围内预检后创建支持的资源，或[局部修改](resource-workspace.md#详情页局部变更) Deployment、ClusterIP Service、Ingress。History 可比较已采集的版本。 |

- Rock Web 只请求 Rock API；Go 后端使用本集群服务账号访问 Kubernetes，已有绑定和运行快照仅用于关联。按[四角色](resource-workspace.md#权限边界)和 Namespace 归属授权。平台身份不自动取得团队权限。拒绝时不能降级到共享凭证。
- 可以移植上游代码。按文件记录上游地址、Commit、路径、许可、版权及修改，保留必要声明并补回归测试。不得以 Headlamp API、服务、共享凭证或运行时作为原生模块依赖。
- 暂缓删除 Headlamp。原生页面不加载嵌入页。兼容代理不受原生策略约束，非可信环境须停用代理并撤销专用 Token；回退不得静默重新打开管理员入口。
- **不在 v0.4.0 范围内**：完整资源类型覆盖、Secret 批量明文导出、整对象覆盖、历史回退、终端、多集群、监控体系扩建、平台管理工作台和 Docker Compose。

### 工作区改版

RC.3 的[原生工作区](resource-workspace.md)已通过[联合验收](evidence/R4-13.md)。主导航只由用户控制，资源目录固定展开。ReplicaSet 退出菜单但保留查询和拓扑。已有的对象事件接口不变。

### 迁移期原生只读接口

配置和最小权限见 [Chart 说明](../../charts/rock/README.md#原生资源只读访问)。Schema 55 起由平台管理员在 Rock 分配 Namespace，使用当前登录会话和匹配路径的 `X-Active-Team-Id`。普通列表对四种有效团队角色开放，不接受额外查询参数。

- `GET /v1/teams/:team_id/resources/namespaces` 返回当前团队的已授权名称列表，不代表集群可达。空授权返回空数组。
- `GET /v1/teams/:team_id/resources/namespaces/:namespace/events`：四种团队角色可读，使用 Rock 服务账号的 `list events`。仅返回获授权的受支持非 Secret 对象事件。原生宽表含消息正文及来源主机，可能包含敏感信息。根据目标 UID 重新定位，拒绝同名替换。
- `GET /v1/teams/:team_id/resources/namespaces/:namespace/:kind` 返回 `items` 和 `observed_at`。支持 `pods`、`deployments`、`replicasets`、`statefulsets`、`daemonsets`、`jobs`、`cronjobs`、`services`、`ingresses`、`configmaps`、`secrets`、`persistentvolumeclaims`。查询前后校验 Namespace UID 和 Active 状态，返回前复核授权、会话和成员资格。只传允许字段，不含原始对象和凭证。
- 只读成员不能访问配置资源，发布负责人仅可访问 ConfigMap，团队管理员和开发人员可访问两类。列表使用 Kubernetes 元数据宽表，仅可回退到 `PartialObjectMetadataList`。详情单独 `get`，须评估服务账号能读取完整对象的风险。原生 Secret 字段值必须逐项验证，不得通过 YAML、拓扑等接口绕过。
- 请求 Kubernetes 最多 15 秒，每页请求 100 条、最多 25 页、每页上限 8 MiB。拒绝访问为 403，同名重建或游标失效为 409，超限为 413，配置或连接异常为 503；整次失败不返回半份列表。撤权提交后直接按数据库复核，不等待 ConfigMap 投射。

在列表路径后追加 `/:name/:uid/:action`，只允许以下只读动作：

- `yaml` 按名称和 UID 核对资源，统一省略 `metadata.managedFields`。非 Secret 保留明文环境变量与注解。Secret 遮挡所有数据值并移除注解。需要 Rock SA 对该类型的 `get` 权限。
- `events`、`topology` 面向七种工作负载。事件限定 `involvedObject.uid`，不回传消息原文。拓扑只沿控制器引用关联，应用映射须匹配团队、Namespace UID、当前代次与有效观测中的 Pod 名称和 UID。无绑定时只显示归属树，不创建应用。
- `metrics` 仅 Pod，读取 `metrics.k8s.io`。窗口不属于该实例或无样本时返回 503，不回填零值。
- `logs/:container` 仅 Pod，四种团队角色可读，要求 SA 有 `get pods/log`。[Pod 日志](resource-workspace.md#pod-日志跟随)默认末 200 行、不限时间，最多 5000 行。当前实例通过 SSE 自动跟随，上一次实例只读快照。按批复核资源与授权。独立表 `resource_log_access` 按连接或快照记录主体、成员关系、团队、Namespace、Pod UID、容器、时间和结果，`requested` 转 `read` 或 `denied`。写入失败拒绝返回日志，异常中断可能保留 `requested` 待检查。

## 两次验收使用同一故障

在获授权的隔离 K3s，用可恢复的测试应用制造一个容器启动后退出、输出已知非敏感日志的故障。记录集群、镜像、Chart、浏览器版本及资源 UID。由测试夹具恢复应用，不新增资源写入能力。

1. 从 Rock 登录进入资源管理，定位 Deployment、异常 Pod 和容器，核对就绪数、重启、事件及日志标记；刷新后仍定位正确资源。恢复后确认新实例就绪，旧日志不归入新 UID。
2. R3 走 Headlamp，验证无二次登录、退出断开、上游故障和禁用。验收新装与 v0.2.0 保留数据升级，另测关闭时的原有交付路径。
3. R4 要求全新安装和从启用状态的 v0.3.0 升级。确认临时工作负载、代理和凭证依赖不存在，浏览器请求及服务端访问均不经过 Headlamp。复跑排障，检查拓扑、指标缺失、四角色、跨团队和跨环境拒绝、撤权及日志审计。
4. 两次均需核对原账号、团队与交付记录，复跑既有交付回归，记录失败恢复及清理。模拟、截图或 Helm 渲染不能代替真实验收。候选通过不自动推送、发布或改动常驻集群。
