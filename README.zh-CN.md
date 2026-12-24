# Rock

[English](README.md) | **简体中文**

Rock 是面向研发团队的应用交付与运行管理平台。你可以从一次 Git 提交出发，查看 CI 构建和验证结果，确认 Kubernetes 中实际运行的镜像；也可以从异常实例反查最近一次发布，定位变更来源。

[正式版 v0.3.1](https://github.com/Astro24002/Rock/releases/tag/v0.3.1) · [Helm 安装手册](charts/rock/README.md) · [文档中心](docs/README.md) · [实施计划](docs/rock/implementation.md)

## 从代码提交到应用运行

Rock 接入团队已有的 Git 仓库、Argo Workflows 和镜像仓库。一个 Git 仓库对应一个工程项目，一个应用可以由多个工程项目产出的组件组成。

| 阶段 | 在 Rock 中可以做什么 |
| --- | --- |
| 构建 | 选择分支和提交，运行团队工作流，查看日志，重试失败的构建。 |
| 验证 | 从镜像摘要追溯源码和构建记录。只通过代码检查、没有产出镜像的 CI 不能用于部署。 |
| 发布 | 比较组件版本，核对目标环境，直接部署已验证的镜像，无需重新构建。 |
| 运行 | 对比预期镜像和实际运行的镜像，查看实例就绪状态与日志，回滚后确认服务是否恢复。 |

例如，一个应用包含 Web 和 API 两个组件。本次只更新 API 时，选择新的 API 镜像摘要，Web 沿用原镜像。发布记录会同时保留两个组件的版本，方便核对哪些内容发生了变化。

**部署范围：** 当前适用于隔离的非生产环境试用。直接部署、验证、运行状态采集和日志访问均需单独配置。生产环境执行能力仍然关闭。

## 本地快速体验

准备 Git、Make、Go 1.25+ 和带 Compose 的 Docker。本地启动命令会在 Docker 中构建前端，启动 MariaDB，执行数据库迁移，并创建初始管理员和团队。体验控制台不需要 Kubernetes 或 Argo。

```bash
git clone https://github.com/Astro24002/Rock.git
cd Rock
make controlplane-dev-up
```

1. 在桌面浏览器打开 [Rock 登录页](http://127.0.0.1:8090/login)。管理员邮箱见 `.local/controlplane-dev/bootstrap.json`，初始密码见 `.local/controlplane-dev/login-password.txt`。
2. 选择初始团队，进入 **研发中心 → 工程项目**，添加一个 Git 仓库，查看分支与最近提交。
3. 需要运行 CI 时，在平台管理后台配置 Argo，在 **团队管理 → 工作流管理** 添加[团队工作流](dev/argo/README.md)，然后在项目集成的 CI 配置中选择该工作流。

启动异常时，使用 `make controlplane-dev-status` 查看状态，使用 `make controlplane-dev-logs` 查看日志。`make controlplane-dev-down` 停止本地服务，保留数据库和凭据。端口修改和账号配置见[本地开发手册](dev/controlplane/README.md)。

## 使用 Helm 部署

`rock-server` 是一个 Go 服务，同时提供内嵌 Web 控制台、API 和后台控制器，无需独立部署前端或 NGINX。Chart 和 Linux amd64 镜像见 [v0.3.1 发布说明](docs/rock/releases/v0.3.1.md)。

以下命令只预览资源清单，不会修改集群：

```bash
helm template rock oci://ghcr.io/astro24002/charts/rock --version 0.3.1 --namespace rock
```

v0.3.1 Chart 新装默认部署 MariaDB；使用自有数据库或**从 v0.3.0 及更早版本升级**时，须设置 `mariadb.enabled=false`。按 [正式版安装手册](https://github.com/Astro24002/Rock/blob/v0.3.1/charts/rock/README.md)准备 Secret 和存储。仅空库首次安装时启用 bootstrap。

[v0.3.2-rc.2 预发布版](docs/rock/releases/v0.3.2-rc.2.md) 支持为可信测试网络显式配置内网 IPv4 HTTP `publicOrigin`，需同时更新 Chart 和服务镜像。生产环境请使用 HTTPS。内置 MariaDB 仍为 12.3.2。从 v0.3.1 内置的 13.1.2 迁移时，必须将逻辑备份恢复到**新卷**，禁止原地降级。

[v0.3.2-rc.3](docs/rock/releases/v0.3.2-rc.3.md) 的 Helm 空库安装默认创建 `admin`，无需管理员 Secret。首次改密前请只允许安装者访问。已有账户保持不变。服务自动挂载独立 ServiceAccount 的短期令牌，不附加 RBAC 授权。

[v0.3.2-rc.4](docs/rock/releases/v0.3.2-rc.4.md) 为 `kubectl` 指定默认容器，并修复回滚至 rc.2 时残留的 ServiceAccount 引用。

[v0.4.0-rc.2](docs/rock/releases/v0.4.0-rc.2.md) 在「运行环境」下并列显示「资源管理」和 Headlamp 兼容入口。原生工作区使用 Rock 的 ServiceAccount，未授权时展示配置提示。配置 [Namespace 授权和 RBAC](charts/rock/README.md#原生资源只读访问) 后可读取资源；Pod 日志和 Secret 元数据按命名空间单独开放。服务日志以带时间的 JSON 输出到标准输出，Helm `logLevel` 可选 `debug`、`info`（默认）、`warn`、`error`。

[v0.4.0-rc.3](docs/rock/releases/v0.4.0-rc.3.md) 新增固定的 Kubernetes 资源目录、按 UID 定位的 Namespace 事件筛选和按需加载的交付关联。主导航按用户记住展开状态。`publicOrigin` 默认留空，生产环境建议显式设置 HTTPS 地址。

> [!WARNING]
Schema 54 起关闭自助注册。平台管理员属于「平台管理」，创建用户时指定首个业务团队及角色。团队管理员可以按邮箱添加已有用户。用户可以在「个人设置 → 我的团队」设置默认团队，默认值仅影响登录落点，不授予权限。

[v0.4.0-rc.4](docs/rock/releases/v0.4.0-rc.4.md)（Schema 55）起，平台管理员在「平台管理后台 → 命名空间」分配 Namespace，团队管理员在「团队管理 → 环境管理」绑定环境。授权保存在 Rock 数据库，团队调整不修改 Kubernetes RBAC。已有授权首次升级时须保留[旧策略挂载](charts/rock/README.md#原生资源只读访问)。

**[v0.4.0-rc.5](docs/rock/releases/v0.4.0-rc.5.md)：** 新旧分配均按[团队角色](docs/rock/resource-workspace.md#权限边界)生效，取消命名空间操作开关。四种角色均可查看 Pod 日志。只读成员不能访问 Secret 和 ConfigMap，其他角色仅可读元数据。只有团队管理员和开发人员可预检、创建资源。升级前请复核命名空间归属与服务账号权限。

**[v0.4.0-rc.6](docs/rock/releases/v0.4.0-rc.6.md)：** 新增 Namespace 概览、资源全景图和独立详情。可沿 Deployment 定位关联 Pod，查看当前及上一次容器日志，支持搜索、筛选和每 5 秒跟随刷新。由 RC.5 升级无需数据库迁移。

**[v0.4.0-rc.7](docs/rock/releases/v0.4.0-rc.7.md)：** Pod 日志改为流式跟随，默认末 200 行，最多 5000 行。升级前请复核 Namespace 授权：非只读成员可读取 ConfigMap 原文；仅团队管理员和开发人员能看到 Secret 键名，逐字段验证登录密码和图形验证码后可查看和复制解码值。由 RC.6 升级无需数据库迁移。

**[v0.4.0-rc.8](docs/rock/releases/v0.4.0-rc.8.md)：** 资源列表对齐 `kubectl get -o wide`，Ingress 表单提供 Class、Service 和端口候选。升级前请复核授权：四种角色可查看获授权资源的事件正文与来源。资源 YAML 省略 `metadata.managedFields`，非 Secret 保留注解和明文环境变量，Secret 值仍遮挡。由 RC.7 升级无需数据库迁移。

**[v0.4.0-rc.9](docs/rock/releases/v0.4.0-rc.9.md)：** 支持资源历史双栏对比及 Deployment、ClusterIP Service、Ingress 详情页局部修改，保存前必须通过集群预检并确认。YAML 保持只读。Schema 从 56 升至 58，升级前备份数据库和凭证密钥环，复核 Namespace 授权。加密快照可能包含 ConfigMap 正文及明文环境变量。

> 自 v0.3.2-rc.3 起，「运行环境 → Headlamp」默认可见，未配置凭证时仅显示提示。兼容模式下**所有登录用户共用同一个 Kubernetes 身份**，仅限可信隔离集群试用。Headlamp 不使用 Rock 的 ServiceAccount 兜底。

## 可选的开发沙箱

你可以继续使用本地 IDE，也可以基于分支创建持久化开发空间（Workspace），通过 Web IDE 或 SSH 连接。暂停后再启动，工作文件仍然保留。CI 只使用已提交的代码，不读取开发空间中未提交的修改。

[本地开发空间](dev/controlplane/README.md#data-boundary)依赖独立的 Docker Worker 和网关，Helm Chart 不会安装这两个组件。Worker 需要访问宿主机的 Docker Socket，仅在受信任的开发机上启用。

## 开发与验证

在 Docker 之外构建还需要 Node.js 24 和 npm。以下 Make 命令会先构建内嵌前端资源。如果要在刚克隆的仓库中直接运行 Go 命令，请先执行 `make frontend-build`。

```bash
make controlplane-test
make controlplane-race
make controlplane-build
git diff --check
```

| 方向 | 相关资料 |
| --- | --- |
| 前端与 API | [Vue 与 TypeScript 工程](frontend/) · [页面路由](frontend/src/routes.json) · [Go 服务与 API 手册](backend/controlplane/README.md) |
| 交付与运行 | [架构设计](docs/rock/architecture.md) · [制品验证](docs/rock/artifact-plan.md) · [运行与治理](docs/rock/operations.md) · [K3s 演练](dev/k3s/README.md) |
| 项目维护 | [实施计划](docs/rock/implementation.md) · [任务校验工具](docs/rock/plan.py) · [GitHub Actions 自动发布](docs/rock/releases/README.md) |

GitHub Actions 用于发布 Rock 自身，平台内的工程项目仍由 Argo Workflows 执行 CI。

## 许可证

[MIT](LICENSE)
