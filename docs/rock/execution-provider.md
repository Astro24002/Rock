# 统一执行接口与执行后端

**R8 计划，非当前行为**：[受控 CI](r8-source-ci.md) 优先复用现有接口，增加同集群 Workflow CRD 适配，不要求先完成 E2 至 E5。内置模式只接受平台版本化流程与团队方案参数，不把旧团队 YAML 当作可信模板。旧 Argo Server 连接仅用于既有路径的兼容与收尾，不作为新构建失败后的备用投递通道。

Rock 是应用交付与运行管理控制面，不是通用 CI 引擎。Project、Artifact、Release、Deployment、Verification 和运行观测均由 Rock 管理；执行工具可按团队实际环境选择。Argo Workflows 是当前已实测的后端，不是未来安装 Rock 的必选组件。

## 资源与职责

| 对象 | 含义 |
| --- | --- |
| Execution Provider | 后端适配器类型，例如 Argo、Kubernetes Job、Jenkins、GitLab CI、GitHub Actions 或 Docker Runner |
| Execution Connection | 团队或平台可授权使用的连接，包含后端类型、作用域、凭证引用、版本和能力 |
| Execution Definition | 可复用的执行定义；属于具体后端，例如团队 Argo Workflow、Jenkins Job 或容器执行模板 |
| Execution Run | 某次构建或验证的不可变请求及实际执行记录；关联 Project、制品来源或 Deployment |

这些对象属于执行基础设施，不增加 Pipeline、Task 一级导航。用户仍从项目集成、项目验证和运行环境进入相应操作。团队管理员登记执行连接和团队定义；平台管理员可以提供共享连接授权。CI 构建和制品、部署验证必须使用独立授权与执行身份。一个团队可以有多个连接，项目配置只引用团队可用的连接及定义。

## 最小能力契约

统一接口描述异步运行的生命周期，不规定所有后端支持相同的脚本、DAG 或参数。以下是概念契约，实施时沿用现有 Go 模块和存储惯例，先抽离现有实现，不提前创建全部数据表。

```go
type Provider interface {
    Capabilities() Capabilities
    Ensure(ctx context.Context, request Request) (Handle, error)
    Observe(ctx context.Context, handle Handle) (Observation, error)
    Cancel(ctx context.Context, handle Handle) error
    Logs(ctx context.Context, handle Handle, query LogQuery) (LogPage, error)
}
```

- `Request`：Rock 运行 ID、团队与主体、执行用途（CI、制品验证或部署联合验证）、连接和定义版本、不可变输入、截止时间。凭证通过受信适配器解析，不作为普通参数注入业务环境。
- `Handle`：凭连接标识和版本、远端 ID、实际执行身份或 UID 定位一次运行。后端切换不得影响已受理的记录。
- `Observation`：排队、运行、成功、失败、取消；外部暂时不可达或结果丢失与失败分开表达。携带开始和完成时间、可选步骤及有界结构化输出。原始错误日志不得进入公开结果。
- `Ensure`：按 Rock Run ID 幂等确保执行，先查后建。只有确认未提交才允许新建；不具备可靠幂等或回读能力的后端在提交结果未知时停止自动重发。取消不等于确认远端已停止；重复运行产生新的 Rock Run ID。
- `Capabilities`：显式声明可触发、可取消、日志、步骤、结构化输出等能力。仅支持外部 CI 导入时不展示触发按钮；不能产生可信输出时仅作为检查运行。外部通知必须认证并与连接、项目、Commit、远端运行匹配，回读事实后才入账。

## 交付与执行解耦

三种执行用途不改变已有交付约束：

1. CI：固定仓库、分支、Commit、目标 Registry 与定义版本。成功运行不等于有制品；以结构化 `artifact_reference`、`artifact_digest` 声明，Rock 再独立确认仓库归属和摘要。
2. 项目验证：输入固定镜像摘要、可信策略和固定验证器身份。仅可信执行证据与主体匹配且成功时才通过，不能将 CI 自报成功当成验证。
3. 部署后验证：输入确定的部署计划及环境，执行实际业务检查，证明计划哈希；观测中断、版本漂移、权限及策略变化仍使证据失效。

Release 冻结、审批、晋级、恢复、部署互斥以及实际运行观测均归 Rock 所有，不放入执行适配器。Direct 与 GitOps 继续采用独立的部署接口及单写者约束。Sandbox 是长生命周期开发资源，也不纳入短任务执行接口。

## 演进选项与验收

[E1 已回归](evidence/E1-01.md)，保留现有 Argo 路径。E2 至 E5 是按需选项，不连续排期。试点团队需要第二种执行方式时再确定通用配置范围，优先评估原生 Job。已有 CI 按实际接入需求选择，Docker Runner 暂缓。首版试用不要求新增执行后端。

[构建控制器](../../backend/internal/controlplane/projectci/controller.go) 使用 `BuildExecutor`，已知 UID 只回读，取消前核对身份；日志接口独立注入 `LogReader`。[验证控制器](../../backend/internal/controlplane/projectci/verification_controller.go) 使用 `VerificationExecutor`，只接收状态与远端标识，主体及租约由 Rock 保管。Argo 适配器核对实际执行参数及验证输出。配置检查、预览、平台连接、错误码和历史快照仍有 Argo 专用字段，采用增量兼容而非迁移所有历史数据：

| 顺序 | 实施目标 | 验收 |
| --- | --- | --- |
| E1 | 把 CI 与验证控制器的远端调用提取成窄接口，保留现有 Argo 适配和持久化 | 原 K3s 全链路、失败验证、取消与恢复回归通过；无 API 或历史行为退化 |
| E2 | 增加可版本化的连接/定义及通用远端身份，兼容旧 Argo 配置、记录与 UID | 旧记录可读、执行归属不可更改；连接撤权、后端不可达、未知提交不能越权或重复运行 |
| E3 | 原生 Kubernetes Job 执行器，先支持固定镜像验证，再支持固定构建容器 | 不经过 Argo API 分别完成 CI、制品及联合验证；超时、取消、日志及严格结果证据实测；构建不挂载宿主 Docker socket，不默认特权 |
| E4 | 接入现有 Jenkins、GitLab CI 或 GitHub Actions；优先按首批团队已有工具选择一种 | 触发/导入固定 Commit 执行、状态和摘要、失败不放行；无需改写团队现有流水线 |
| E5 | 如需无 K8s 的执行环境，再实现专用 Docker Runner | 远程 Runner 有独立信任、资源隔离、租约、撤权与可回收执行资源，不允许控制面任意运行宿主命令 |

E2 至 E5 是后续设计，不重置现有 D1 至 D5 验收记录。正式开始对应任务前更新 backlog 与迁移计划。无 Argo 的首版验收必须在 Argo 不可用或未安装的隔离环境完整重跑交付链路；不能只验证 UI 可选择新后端。无 K8s 的执行支持与非 K8s 的部署能力是不同目标。
