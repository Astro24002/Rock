# Rock Pulse 实施与验收

[设计与边界](pulse-design.md) · [REQ-23](product.md) · [ADR-13](architecture.md) · [实施规则](implementation.md) · [机器任务表](backlog.json)

R6 是预留的实施阶段，未指定发布版本。当前 R5 范围与验收不变。任务状态、优先级和依赖只维护在 `backlog.json`。本文给出每项的变更位置、失败用例、验收和退出方式。以下新增路径、配置与 API 均为规划。

**首次可用目标**：在没有 Prometheus、浏览器关闭的条件下，后台仍能采集全群核心资源。用户打开仪表盘，看到授权对象最近一次就绪数下降，沿拓扑或全景定位到实例，跳到资源管理时复核身份。再验证接入 Prometheus 后同一条路径能看到更长历史，断开后仍能查看本地覆盖的区间。

## 实施基线

- 以 `896fec1` 核对现状。开工时重新检查 [Chart](../../charts/rock/Chart.yaml)、[RBAC](../../charts/rock/templates/rbac.yaml)、[路由](../../frontend/src/routes.json)、[现有运行和观测契约](operations.md)。不更改 R5 的发布门槛或 D6 已有试验记录。
- 沿用 [Go 模块](../../backend/go.mod)。Server 增量扩展 `backend/internal/controlplane/monitoring/`、`pulseclient/` 和 `backend/controlplane/migrations/`。Pulse 新增 `backend/cmd/pulse/`、`backend/internal/pulse/`、`backend/Dockerfile.pulse`。Web 继续嵌入 Server。入口和菜单按已确认的[页面与导航](pulse-design.md#页面与导航)实施。
- 建立固定测试数据。团队甲拥有环境 Namespace A 和独立授权 Namespace B，团队乙拥有 C。另建未绑定的工作负载和系统组件样本。两个 Namespace 内有同名 Pod，同一 Namespace 内再做一次同名换 UID。保留只有平台身份、只有团队身份、双身份、被撤权四类会话。使用隔离集群和合成数据，不修改真实业务。

## R6-01 原生观测与外部查询契约

先按[职责设计](pulse-design.md)建立原生样本、来源目录、配置版本、查询范围及三视图响应的契约测试。现有 [资源读取](../../backend/internal/controlplane/resources/diagnostics.go)、配置 Watch、运行判定、业务关系和发布历史留在 Server。核对 Pulse 依赖中无业务仓储、采集调度或 Kubernetes 客户端初始化。

验证服务身份与凭证轮换、拒绝越界、配置过期及缺样响应。用调用计数验证指标查询期间没有同步回调。现有权限是约束基线，平台和团队的详细权限矩阵留待专题评审。

## R6-02 Pulse 默认部署与故障隔离

- 新增同版本独立 Deployment、ClusterIP、进程探针与资源限制，更新 [Chart](../../charts/rock/Chart.yaml)、[values](../../charts/rock/values.yaml)、[schema](../../charts/rock/values.schema.json)、构建和发布流程。独立身份不绑定资源角色，不挂载 Kubernetes API 令牌，无数据库连接、迁移或持久卷。
- Pulse 启动后异步同步配置。无数据源时报告空闲且正常就绪，不发外部查询。Server 不依赖 Pulse 启动，不将外部失联当作存活失败。无配置、服务启动次序颠倒、长期超时、断连与恢复均须验证。
- 对外部查询增加独立并发、超时与熔断预算。停止 Pulse 后检查登录、资源操作、构建、交付及基础监控。故障演练前后记录 Server 连接数与延迟。退出时关闭外部查询路径，保留本地采样和配置。

## R6-03 Server 全群原生采集与关系快照

在 Server 的 `internal/controlplane/monitoring` 中 实现每类资源一次分页遍历、有限并发、超时、退避和轮次互斥。复用 [Pod 指标校验](../../backend/internal/controlplane/resources/diagnostics.go) 与 [资源拓扑](../../backend/internal/controlplane/persistence/resource_topology.go) 中可分离的纯逻辑。禁止逐 Pod 发起查询。

验证两轮之间 Pod 换代、分页中断、缺 Metrics API、某类 403、乱序响应、进程重启及旧租约迟到写入。缺页不批量删除，空列表须有完整读取证据。断开浏览器后仍产生新样本。对比单用户和多用户刷新时的 Kubernetes 请求计数。退出时停止定时任务，保留上轮时间和状态。

## R6-04 可配置保留策略和基础异常识别

- 仅通过 Server 现有迁移链创建采样、聚合、策略与异常表，覆盖空库和带数据升级。`databaseRestore` 时停止后台写入。平台配置先校验范围、单位与精度。测试上下边界、越界、并发修改、缩短保留期确认、审计及生效时间。
- 用合成样本测试持续副本不足、重启频繁、内存接近限制、瞬时尖峰、缺少限制、采样中断、恢复及同名重建。异常按对象 UID 与规则去重，缺数据不得触发恢复。禁止新建 Alertmanager 依赖。
- 按[采样设计](pulse-design.md#5-周期采样与短期历史)建立批次、对象身份与关系区间、时间桶、状态变化及清理进度。以批次完成标记发布快照。为范围读取和过期扫描分别核对执行计划。
- 用可控时钟跨越保留边界。验证同一轮重放不重复、重启计数回退不产生负值、容器更换不跨代累加、分子分母与覆盖数正确、无用量仍保留状态。模拟清理中断并恢复，长期摘要不能依赖已淘汰的明细。
- 在共享实例记录样本行数、数据和索引体积、写入与清理耗时、连接占用、Server 请求延迟及磁盘余量。先验证 500 Pod 的设计样本，再按实测确定保留期。超预算时限制采集和清理，展示缺口，禁止清理业务表。

## R6-05 Server 查询与应用关联

在 [HTTP 路由](../../backend/internal/controlplane/httpapi/router.go) 增加分域只读查询。Server 在本地读取基础数据，组装已授权的资源关系与应用归属。查询前限制范围，返回前复核授权。对照 [现有应用查询](../../backend/internal/controlplane/httpapi/telemetry.go) 验证旧契约。

用延迟响应复现查询期间撤权、团队切换、同名 Namespace 重建、历史转授和当前绑定代次变化。逐项检查曲线、拓扑边、色块、排行总数、错误消息和缓存均无越权信息。没有可靠历史归属时禁止回填应用。禁用新查询时保留原有环境总览和应用观测入口。

## R6-06 内置及自定义仪表盘与异常列表

- 按 [桌面设计基线](web-design.md) 和已确认的浏览器原型接入 Vue 路由，保留旧 `/observability?team=…&binding=…` 深链。逐项接入真实数据后开放对应入口。结合 R6-07 验证业务侧七个入口的顺序、平台观测管理分域、异常下钻和返回定位。
- 交付内置看板与自定义看板。Server 保存名称、预置指标 ID、来源 ID 和面板配置。验证保存重开、动态权限校验、来源缺失、不可用指标和伪造 PromQL 被拒。接入 R6-08 后复测同屏多来源标记。
- 实现异常列表、时间、识别依据、来源、筛选和关联实例。浏览器验收无外部服务、零流量、缺样、过期、授权变更、切换团队和浏览器返回。关闭新增入口时保留既有应用观测。

## R6-07 资源拓扑与集群全景

参考 [资源图布局](../../frontend/src/features/resources/panorama.ts) 和 [资源详情](../../frontend/src/features/resources/ResourceDetail.vue)，共享布局、资源标识与定位能力。实现关系图、分组色块、图例、缩放、筛选、可访问列表与只读侧栏。明确当前拓扑和历史曲线的时间差异。

从单个异常 Pod 验证三视图的 UID、指标和时间窗一致。节点分组覆盖未调度、未知和零用量。验证大图截断可见，缩放筛选不显示隐藏资源。监测页面网络请求，确保没有资源写入或预检。跳转后由资源管理重新校验权限和 UID，返回恢复原视图。可单独撤下两个图形入口。

## R6-08 多 Prometheus 接入与来源展示

- Server 管理多条数据源记录，稳定 ID 与配置版本独立于名称。兼容旧 `telemetry.prometheusURL` 的单来源部署，避免重复登记或覆盖用户配置。Server 保存凭据引用，不向浏览器下发凭据。
- Pulse 将[现有客户端](../../backend/internal/controlplane/telemetry/prometheus.go)的查询范围、响应验证、超时和截断处理纳入契约测试。验证配置同步和失效、来源缓存隔离、认证轮换、查询预算和错误脱敏。应用级指标与基础设施标签分别校验。
- 使用两个同名指标、不同返回值的 Prometheus 替身。切换来源后核对 ID、时间、单位、图例和数据值，防止缓存串用。逐个模拟无样本、来源拒绝访问、超时、删除与撤销。显式选源失败不静默改源。原生数据仍可查询。退出时停增强查询，不影响其他来源的登记或既有应用遥测。

## R6-09 可选 Prometheus 子 Chart

在 [Chart.yaml](../../charts/rock/Chart.yaml)、`Chart.lock`、values、schema、打包流程和第三方许可清单中加入可选依赖。选定并锁定经验证的 Chart 版本，最小化采集对象与权限。检查子 Chart 各 SA，不能借默认 Exporter、宿主机挂载或宽泛发现规则扩大可见范围。记录开关对应的实际指标清单、采集目标、PVC 归属、资源限额及升级办法。

以下是目标开关。默认渲染 Pulse，未配置数据源时空闲。

```yaml
pulse:
  enabled: true
prometheus:
  enabled: false
```

将 `prometheus.enabled` 改为 `true` 后应自动连接内部服务并登记独立来源，读取一组可验证的预置指标。与已有来源同时启用时核对来源显示和配置归属。关闭内置实例保留本地历史与其他连接，核查 PVC 保留行为。

## R6-10 集成验收、升级与恢复

| 隔离演练 | 必须留下的证据 |
| --- | --- |
| 默认安装，Pulse 无源空闲，有和无 Metrics API | 浏览器关闭期间连续采样，跨系统及未纳管资源覆盖，三视图状态与实际对象核对，缺少用量时的明确提示 |
| 内置 Prometheus、已有集群内实例、已有外部实例 | 分别验证和同时登记，核对自定义看板和异常列表来源，存储和目标清单、实际采样点与单位、来源切换与失联记录 |
| 权限与只读性 | Pulse 无资源授权、Server 采集权限核验、业务与平台分域、撤权及重建负例，资源管理原有操作回归 |
| 升级、恢复与故障 | 从未部署 Pulse 的已有库升级，覆盖内置与外部数据库。验证中途失败、停采、重试、版本不兼容、回退和备份恢复 |
| 共享资源压力 | 对照开启前后 Server 可用性、查询延迟、采集请求数、库容量、清理积压及故障期间的数据缺口 |

先在仓库根目录验证任务、主程序与 Web 回归。新增包和 Chart 依赖落地后再执行对应的 Pulse、Helm 检查。

```bash
python3 docs/rock/plan.py
git diff --check
make controlplane-test controlplane-build
make controlplane-race
(cd backend && go test -race ./cmd/pulse/... ./internal/pulse/... ./internal/controlplane/pulseclient/...)
helm dependency build charts/rock
helm lint charts/rock
helm template rock charts/rock --namespace rock
helm template rock charts/rock --namespace rock --set prometheus.enabled=true
```

本地通过后在授权的隔离 K3s 上复验。按[交接模板](implementation.md#验收记录模板)记录镜像摘要、Chart、实际权限、业务库版本、脱敏截图、测试结果和未验证项，提交到对应任务证据文件。模板渲染不替代真实集群证据。

**回退顺序**：先停新入口和增强查询，停止采集与清理并核对在途任务。保留业务库备份、密钥和 PVC，恢复已验证的 Server、Chart 与兼容配置，检查旧应用观测、登录和交付。旧版本不能读取新结构时保持 Pulse 关闭，禁止自动删除库表。按相同范围重放验收后再启用。
