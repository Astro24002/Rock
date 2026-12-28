# Rock 产品与工程文档

基线日期：2026-12-17，桌面设计更新于 2026-12-20，单程序交付设计更新于 2026-12-21。产品方向已确认；未落地的数据结构、接口和技术选型均为目标设计。**Rock 以 CI/CD、应用交付和运行管理为核心，分支开发空间可选。**

| 我需要 | 入口 | 维护规则 |
| --- | --- | --- |
| 理解产品边界、用户旅程、导航与需求编号 | [产品需求](rock/product.md) | 改需求先更新 `REQ-*` |
| 评审 v0.6.0 研发中心 | [从源码到可核验镜像](rock/v0.6-design.md) | 设计与验收路径，不是 0.5 已上线能力 |
| 实现桌面页面、导航与布局 | [Web 设计基线](rock/web-design.md) | 沿用 2026-12-20 确认版 |
| 理解对象关系、控制面、技术取舍 | [架构与决策](rock/architecture.md) | 重大取舍新增决策与替代关系 |
| 了解 v0.2.0 前端工程化与 Helm 简化 | [rock-server 单程序交付设计](rock/server-web.md) · [候选说明](rock/releases/v0.2.0.md) | 区别新装与 v0.1.0 原地升级 |
| 对接执行后端、推进团队试用 | [执行接口](rock/execution-provider.md) · [试用工程化](rock/productization.md) | 执行后端演进与生产放行独立验收 |
| 设计数据库、HTTP、事件、状态机 | [交付契约](rock/contracts.md) | 目标契约，不能当作可调用接口 |
| 查看部署、观测、权限与异常处理 | [运行与治理](rock/operations.md) | 含上线门槛、故障演练 |
| 了解团队权限、受保护环境与审批迁移 | [团队治理设计](rock/team-governance.md) | REQ-24，目标设计，生产执行保持关闭 |
| 规划集群和应用的可视化观测 | [Rock Pulse 设计](rock/pulse-design.md) · [实施与验收](rock/pulse-plan.md) | REQ-23，R6 预留，未进入当前版本实施范围 |
| 排期、验收、交接 AI | [实施计划](rock/implementation.md) | 阶段完成以验收证据为准 |
| 获取当前可执行任务 | [机器可读任务表](rock/backlog.json) · [校验工具](rock/plan.py) | 唯一任务依赖、排序和状态来源 |
| 当前开发主线 | [研发中心：从源码到镜像制品](rock/r8-source-ci.md) | v0.6.0，R8，REQ-25 至 REQ-28 |
| 平台管理 | [R5 产品设计](rock/r5-platform.md) · [接口与数据](rock/r5-contracts.md) · [验收](rock/r5-acceptance.md) | v0.5.0 平台治理，[实施计划](rock/implementation.md) |
| 安装正式版 v0.5.0 | [发布说明](rock/releases/v0.5.0.md) · [Helm 安装与升级](https://github.com/Astro24002/Rock/blob/v0.5.0/charts/rock/README.md) · [升级前检查](rock/r5-acceptance.md) | Schema 69，先核对集群权限、旧团队和 Namespace 归属 |
| 发布工程 | [自动发布与验收记录](rock/releases/README.md) | GitHub Actions、GHCR、GitHub Release 和 K3s 复测 |
| 回查制品登记 | [D1 制品登记详细施工单](rock/artifact-plan.md) | 具体到文件、测试与回退 |
| 本地运行、已有 API、部署控制面 | [本地开发](../dev/controlplane/README.md) · [后端手册](../backend/controlplane/README.md) · [Helm](../charts/rock/README.md) | 部署 Rock 与用 Rock 部署业务是两件事 |

## AI 开工入口

在仓库根目录运行 `python3 docs/rock/plan.py`。按输出阅读任务对应的需求、设计、验收和依赖证据，再核对工作树。不要按文件日期、旧 Phase 编号或 JSON 中的第一条未完成记录盲选任务。只做文档评审时不要自动启动开发。

## 文档冲突处理

- **目标行为**以本目录索引的 `rock/` 文档为准；**已实现行为**以当前代码、迁移、测试及实测结果为准。有差异先记录缺口，不能仅凭设计宣称已上线。
- `superpowers/` 中的 [身份与团队](superpowers/specs/2026-08-17-control-plane-phase0-identity-team-scope-design.md)、[成员与事务](superpowers/specs/2026-08-19-control-plane-phase1-team-membership-operations-outbox-design.md)保留工程约束；登录以[邮箱会话](superpowers/specs/2026-11-02-user-login-team-administration-design.md)为准。早期身份 Token 方案不再使用。
- 2026-09-16 的 [Phase 2](superpowers/specs/2026-09-16-control-plane-phase2-service-environment-suite-design.md) 和 [Phase 3](superpowers/specs/2026-09-16-control-plane-phase3-service-deploy-design.md) 是历史提案。不要恢复 Service 中心、固定三环境或已删除的旧系统。
- [Workspace 设计](superpowers/specs/2026-10-10-ai-workspace-ide-model-provider-design.md)保留项目、分支、持久化和隔离约束；产品重心、版本及导航由新需求接替。[项目 CI 设计](superpowers/specs/2026-11-06-project-ci-argo-design.md)解释 Argo 执行机制；当前项目使用团队工作流，制品登记按 D1 扩展。原型和截图仅作交互参考。
