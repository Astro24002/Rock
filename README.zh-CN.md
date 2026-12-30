# Rock

**预发布版**：[v0.6.0-rc.3](docs/rock/releases/v0.6.0-rc.3.md) 修复 PostgreSQL 命名空间授权，新增强制改密后 24 小时只读保护。默认启用 PostgreSQL 18 和 MinIO，可选启用 Argo Workflows Chart 2.0.22。MariaDB 旧库须先[离线迁移](charts/rock/charts/postgresql/README.md)。正式版仍为 v0.5.0。

[English](README.md) | **简体中文**

Rock 是面向研发团队的应用交付与运行管理平台。你可以从一次 Git 提交出发，查看 CI 构建和验证结果，确认 Kubernetes 中实际运行的镜像；也可以从异常实例反查最近一次发布，定位变更来源。

[正式版 v0.5.0](https://github.com/Astro24002/Rock/releases/tag/v0.5.0) · [Helm 安装手册](charts/rock/README.md) · [文档中心](docs/README.md) · [实施计划](docs/rock/implementation.md)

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

准备 Git、Make、Go 1.25+ 和带 Compose 的 Docker。本地启动命令会在 Docker 中构建前端，启动 PostgreSQL，执行数据库迁移，并创建初始管理员和团队。体验控制台不需要 Kubernetes 或 Argo。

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

`rock-server` 是一个 Go 服务，同时提供内嵌 Web 控制台、API 和后台控制器，无需独立部署前端或 NGINX。Chart、Linux amd64 镜像和待验收的交付场景见 [v0.5.0 发布说明](docs/rock/releases/v0.5.0.md)。

以下命令只预览资源清单，不会修改集群：

```bash
helm template rock oci://ghcr.io/astro24002/charts/rock --version 0.5.0 --namespace rock
```

正式版 v0.5.0 新装默认内置 MariaDB 12.3.2，外部库设置 `mariadb.enabled=false`。按 [Helm 手册](https://github.com/Astro24002/Rock/blob/v0.5.0/charts/rock/README.md)准备 Secret、存储及 HTTPS 访问地址。仅在空库初始化管理员，首次改密前限制访问。

> [!WARNING]
> 升级到 Schema 69 前备份数据库、Helm 配置和凭证密钥环，按[升级手册](docs/rock/r5-acceptance.md)核对历史授权和部署目标。**禁止在 v0.3.1 内置 MariaDB 13.1.2 原卷上降级。** 请先[将逻辑备份恢复到新卷](https://github.com/Astro24002/Rock/blob/v0.5.0/charts/rock/README.md#从-v031-内置库迁移)。

## Kubernetes 资源管理

内置环境类型对全部团队可见，自定义类型由平台管理员显式授权。团队管理员创建环境时由 Rock 创建专属 Namespace。删除环境只撤销访问，平台管理员需另行预检并确认回收。

进入 **平台管理 → 平台服务 → 命名空间管理**，可将不属于环境的已有 Namespace 授权给多个团队。解除授权不会删除 Namespace 或其中的资源。

进入 **运行环境 → 资源管理** 查看命名空间全景图、宽表、工作负载详情、事件及容器日志。支持比较配置历史，对 Deployment、ClusterIP Service 或 Ingress 局部修改，执行 Kubernetes 预检后双栏确认。受管资源可能被其他控制器覆盖，Rock 记录观察到的变化，不自动改回。

团队角色和授权保存在 Rock，Headlamp 已移除。[服务账号默认权限](charts/rock/README.md#服务账号和权限)包含集群范围的 Namespace 删除和工作负载写入。仅在受控集群使用，并将安装空间与业务工作负载隔离。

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
