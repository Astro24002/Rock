# 目标架构与关键决策

适用范围：[REQ-01 至 REQ-28](product.md)。v0.5.0 以 [R5 决策](r5-platform.md)、[HTTP 与迁移模型](r5-contracts.md) 和 [部署验收](r5-acceptance.md) 为准。原有业务读写见[交付契约](contracts.md)，故障处理见[运行与治理](operations.md)。

v0.6.0 的[源码与 CI 设计](r8-source-ci.md)扩展下图的 Git → ProjectCI 路径：Git 和压缩包都生成不可变快照，一次运行只组合一个快照和一个方案版本。Controller 负责调度，Rock 保留业务状态、权限和证据。此设计不改变 R5 的执行方式。

## 当前实现与演进起点

2026-12-17 工作树快照。这里的“已有”指有代码路径，不代表已通过生产集群验收。

| 已有基础 | 下一步复用点 | 缺口 |
| --- | --- | --- |
| [HTTP 路由](../../backend/internal/controlplane/httpapi/router.go)、[命令](../../backend/internal/controlplane/command/service.go) | 会话、团队作用域、幂等、Operation、Outbox、应用与不可变发布版本 | 部署进度和实际运行状态 |
| [Argo 适配](../../backend/internal/controlplane/projectci/argo.go)、[执行存储](../../backend/internal/controlplane/persistence/project_ci.go) | CI 终态事务登记来源，按摘要核验仓库，按项目策略验证并检查发布资格 | [真实 Argo 验收](evidence/D1-05.md) |
| [仓库浏览](../../backend/internal/controlplane/httpapi/registry_packages.go)、[团队仓库](../../backend/internal/controlplane/persistence/team_registry.go) | 已有多仓库、分类、凭证 | 仓库中的可变标签列表不等于可信制品账本 |
| [环境绑定](../../backend/controlplane/migrations/000040_delivery_bindings.up.sql)、[直接部署](../../backend/internal/controlplane/delivery/controller.go) | 动态环境、资源认领、配置版本、只读预演、受理与审计、默认关闭的非生产执行器 | [本地测试](evidence/delivery-local.md)尚未覆盖真实部署和回滚 |
| [运行观测](../../backend/internal/controlplane/persistence/observations.go) | 默认关闭的 Kubernetes 只读采样、运行概览、历史快照与受控日志 | [本地测试](evidence/runtime-local.md)；真实集群、凭证隔离和跨副本调度尚待验收 |
| [控制面入口](../../backend/cmd/controlplane/main.go)、[Chart](../../charts/rock/README.md) | Web、API、仓库同步与 CI 控制器；独立 Docker Worker/Gateway | 安装控制面不会部署业务；Workspace 迁移到 Kubernetes 另行实施 |

## 系统边界

```mermaid
flowchart LR
  Local[本地 IDE] --> Git
  Sandbox[可选分支开发 Sandbox] --> Git
  Git --> ProjectCI[项目 CI / 可替换执行后端]
  ProjectCI --> Registry[团队 Registry]
  ProjectCI --> Ledger[制品来源与验证]
  Registry --> Ledger
  Ledger --> Release[应用完整版本]
  Release --> Deploy[部署快照]
  Config[环境配置版本 + 目标] --> Deploy
  Deploy --> Direct[Direct]
  Deploy --> GitOps[GitOps]
  Direct --> Runtime[实际工作负载]
  GitOps --> Runtime
  Runtime --> Observer[只读观测控制器]
  Observer --> View[运行视图和时间线]
  Deploy --> View
  View --> Gate[联合验证与晋级判断]
```

图中 Direct 与 GitOps 是互斥选择。Rock 管理业务意图、授权、版本、操作记录和证据索引。Git 保存代码，Registry 保存内容，集群提供运行事实，遥测后端保管原始数据。浏览器只访问已鉴权的 Rock 接口。

## 执行后端

Rock 围绕团队日常应用交付与运行管理设计。[统一执行接口](execution-provider.md)描述 CI 与两类验证的执行生命周期、连接、定义及结果证据。首版沿用已实测的 Argo 路径，原生 Job 与外部 CI 由试点需求驱动。部署仍由 Direct/GitOps 领域接口负责，Sandbox 不纳入短任务模型。

## Sandbox 开发运行时

2026-12-20 确认：开发执行环境统一称为 Sandbox。Workspace（开发空间）是归属于项目、用户和分支的持久协作记录，Sandbox 是 Workspace 可创建、暂停、恢复和回收的隔离计算实例。持久存储独立于 Sandbox 实例。code-server 是可替换的 Web IDE 服务，SSH 是访问同一 Sandbox 的另一种方式，Codex、Claude Code 是可选开发工具。Rock 管理 Sandbox 的生命周期、资源和访问边界，不把 code-server 当成运行时本身。

现有 Workspace API、数据库记录和页面名称不因运行时术语变更而迁移。Sandbox 可使用 Kubernetes Pod 或 Docker 容器实现；具体隔离保证取决于运行后端及其安全配置。AI 工具自身的命令执行沙箱属于工具内部策略，不替代 Rock 的 Sandbox 边界。

## 模块与进程

保留 Go 模块化单体、Gin、MariaDB 和当前内嵌 Web。新增领域先放 `backend/internal/controlplane/`，通过窄接口调用适配器；写入沿用 `command`、`persistence`、`operation`、`outbox`。没有真实第二种实现之前不造通用插件框架。

| 模块 | 拥有的数据与写入权 | 不承担 |
| --- | --- | --- |
| projectci / artifact | 运行结果、制品、来源、项目验证 | 改变环境期望版本 |
| application / release | 组件定义、不可变组合、版本差异 | 保存凭证明文、调用集群 |
| delivery | 环境绑定、配置快照、环境保护、操作确认、部署尝试、变更审计 | 把请求受理当运行成功 |
| runtime / observability | 资源映射、实际状态、最近成功时间、查询与告警关联 | 自动把漂移写回期望版本 |
| workspace / preview | 用户持久空间、Sandbox 生命周期、短期预览租约和回收 | 作为正式发布前提或共享生产身份 |
| identity / governance | 角色、凭证、配额与策略 | 以平台权限隐式替代团队授权 |

API 负责校验与提交事务；异步执行器领取有租约的动作；观测控制器持续刷新事实。先按职责拆包，在并发、权限隔离或升级确有需要时拆二进制和 Deployment。观测与执行使用不同凭证。扩副本前验证每个循环的租约、分片或主选举，不能只调 `replicas`。

## 决策记录

| 决策 | 选择及代价 |
| --- | --- |
| ADR-01 双视角 | Project 对应一个仓库，Application 汇总多个组件，彼此通过 Artifact 相连。无项目的外部镜像必须保留独立来源。代价是需要来源关系表。 |
| ADR-02 不可变交付 | Release 固定组件、制品及部署模板版本，环境差异由配置版本表达。单组件改动生成完整快照，增加元数据，换取准确比较与恢复。 |
| ADR-03 先小后全 | D2 先提供最小完整快照，D3 才能部署；D5 增加晋级、审批与恢复。D3/4 仅允许隔离非生产环境，不交付无保障的生产入口。 |
| ADR-04 单写者 | 直接部署优先验证；GitOps 目标由 Argo CD 写集群，Rock 只改部署 Git。已有应用先观察，再关联，最后显式移交；未移交时禁止并行控制。 |
| ADR-05 运行事实独立 | 提交成功、部署收敛、应用健康、验证通过是四个不同事实。只读观测可独立运行，短暂不一致需展示采集时间。 |
| ADR-06 单集群 | R5 以安装所在 Kubernetes（含 K3s）为唯一运行目标，Helm 管理 SA。平台与业务按 Rock 身份和权限隔离，不依赖团队连接令牌。 |
| ADR-07 沿用现有工程 | 不恢复历史应用、固定环境、旧数据库或身份 Token；新表增量迁移。先增量扩展桌面 Web，不把前端框架重写列为交付依赖。 |
| ADR-08 Sandbox 运行时 | Workspace 保存协作身份与持久数据关联，Sandbox 承载可替换的开发执行环境。Web IDE、SSH 和 AI 工具共享开发空间，但不承担平台资源生命周期。 |
| ADR-09 执行可替换 | Rock 拥有交付事实、权限、制品验证和记录；CI/验证执行后端通过窄接口接入。先兼容 Argo，再验证无 Argo 路径；不建设通用 DAG 引擎。 |
| ADR-10 预发审批一次使用 | 仅 `staging + approval` 接受基于同一 Release 的晋级。双人审批冻结测试证据、预发绑定和配置；发布人另行预演集群差异并确认。消费、部署代次、事件与执行消息同事务，失败不重复使用已受理审批。观测核对消费关联，不沿用写入时限。生产仍关闭。 |
| ADR-11 单程序交付 | [v0.2.0 设计](server-web.md)细化 ADR-07：独立前端工程的产物嵌入 `rock-server`，Web、API 和控制器同进程同版本，Service 直连 Go，移除 Chart 内 NGINX。代价是页面变更也需发布主镜像；按路由迁移，不要求重写全部页面。升级沿用旧资源身份，避免双写。 |
| ADR-12 资源管理过渡 | [R3 / R4](headlamp.md) 保留 ADR-11 的默认部署。Headlamp 仅供受信任隔离试用，共享身份不提供团队隔离。v0.4.0 原生模式使用 Rock API、团队授权和本集群只读服务账号，不依赖 Headlamp API、凭证或运行时。RC.2 起两入口并列，身份独立，禁止自动回退。 |
| ADR-13 外部观测接入独立运行（规划） | [可视化观测](pulse-design.md) 沿用 ADR-06 单集群和 ADR-11 内嵌 Web。Server 负责原生采样、集群关系、唯一数据库访问及业务鉴权。Pulse 默认随同部署，独立进程、无状态、无 Kubernetes 资源权限，异步从 Server 同步配置，专管外部观测系统。额外成本是服务认证和版本同步。基础观测及交付不依赖 Pulse。 |
| ADR-14 团队治理（规划） | [受保护环境确认](team-governance.md) 在迁移后替代 ADR-10 和 ADR-03 中的业务审批。管理员继承发布能力，发布人本人确认具体变更。失去双人复核后，以受限角色、预检、一次性确认及完整审计控制误操作。生产禁令独立生效。 |

## 技术路线与选择门槛

| 能力 | 首选路径 | 引入条件与替代方案 |
| --- | --- | --- |
| Git、CI、Registry | 既有 go-git、Argo Workflows、团队 OCI 镜像仓库，可接 Harbor | [执行后端演进](execution-provider.md)先抽离 Argo 调用，按试用需求评估其他后端，不重写通用 DAG 调度 |
| Deployment / Runtime | Kubernetes `client-go`，受控 Deployment、Service 模板；复杂打包评估 Helm SDK | D3 先限定无状态组件；需要长生命周期协调再评估 controller-runtime。Compose 保留候选，未实现时不开放 |
| GitOps / 渐进式 | Argo CD、Argo Rollouts | 先通过单写者移交和失败恢复演练；各自可独立禁用 |
| Observability | Prometheus、Loki、OpenTelemetry、Tempo 或 Jaeger、Alertmanager；Grafana 深链 | 先用集群状态、日志和事件；按数据源独立启用。Rock 不保存全量遥测 |
| 桌面 Web | Vue 3、TypeScript、Vite、Vue Router、Pinia，按需使用 Element Plus 和 ECharts | 保持[已确认视觉规范](web-design.md)与同源会话；Node 仅用于开发与构建，不引入独立前端运行服务 |
| Sandbox | 现有 Docker 运行时与 Kubernetes 适配；按 [D7 施工设计](workspace-plan.md) 验证持久卷、Web IDE、SSH | code-server / OpenVSCode Server 作为可替换的 Web IDE；Web IDE 与 SSH 接入 |
| 策略与供应链 | 先实现明确的授权和验证门槛；后评估 Cosign、Kyverno 或 OPA | 先定义信任根、豁免和故障策略；签名不能取代内容校验 |

以上为选型意向，不要求预装整套依赖。新增组件前记录兼容版本、最低权限、失效行为、迁移与移除办法。每次变更产品边界，关联新的 ADR、需求与任务，明确替代哪一项。
