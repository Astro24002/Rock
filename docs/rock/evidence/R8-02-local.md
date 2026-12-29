# R8-02 Git 快照与多目录构建试跑

2026-12-28 UTC，开发环境。验证受控导出、两个实际构建上下文及从工程生成应用草稿的交互，未完成 R8-02 持久化或 R8-06/07 自动执行与制品登记。本文不保存私有仓库地址、业务凭据或源文件。

## 实测范围

- 在 `rock-dev` 由临时可信检查进程复用 `RepositoryBrowserSource.SyncAccess` 读取已登记工程，使用进行同步时的团队凭证，不向构建器提供密钥、数据库连接或 Kubernetes 令牌。该检查是开发环境运维演练，不是用户请求授权入口。
- 指定 `dev` 分支和完整提交。试跑中分支发生变化，原提交不在可读取的分支历史内，导出拒绝，未自动改为 HEAD。重新选定提交后，两个方案共用一个快照。重复读取 591 个文件、3,990,954 字节，树摘要及两个独立构建上下文的摘要均一致。
- 两个子目录的原始 Dockerfile 由开发机 BuildKit 分别构建，推送到回环地址上的开发仓库。按标签回读清单 Digest，与 K3s 实际运行的两个镜像 ID 相符。目标环境和 Namespace UID 核对后执行 Kubernetes 服务端 dry-run，再直接创建开发资源；两个单副本 Deployment 就绪，ClusterIP 间 DNS 和 HTTP 正常，无外部 Ingress。未使用业务 Harbor、Argo 或 Rock 发布 API，不补写虚假 Run 和交付记录。
- 服务健康探针分别使用 `/health` 与 `/push/health`，均返回 200。后者的 Dockerfile 声明 `/health`，实测返回 404。构建方案不能把 Dockerfile 健康检查直接等同于运行探针。内部接口无服务凭据时拒绝，正常凭据可进入设备校验。推送服务使用内存存储，未验证持久化、真实设备推送、OAuth 和外部业务接口。

## 从工程识别应用组件

- 团队开发人员或管理员在代码仓库选择分支，点击「识别组件」，可从最近十条提交中选取一个。`GET /v1/teams/:team_id/projects/:project_id/repository/build-candidates?branch=...&commit=...` 按完整提交访问远端，读取前后都校验工程访问权限。普通仓库浏览仍读缓存。识别不执行源码，返回树摘要、Dockerfile 所在目录和文件名，仅在末阶段有明确的单一 TCP `EXPOSE` 时建议端口。
- 勾选组件后在应用中心生成内存草稿，校对组件标识、端口和依赖后手动保存。保存的是现有应用定义，包含组件所属工程，不持久化扫描时的分支、提交或目录，不接管已部署资源，不触发构建或发布。
- `node dev/controlplane/check-source-draft.cjs` 在 Chromium 中使用模拟接口验证分支切换、空结果、双组件草稿、依赖及保存请求；原有 `check-artifacts.cjs` 回归通过。未用真实用户会话写入应用。
- `rock-dev` Helm 修订版 57：上线后健康与就绪、13 个页面、49 个静态资源、5 个原有受保护接口与新增识别接口的匿名拒绝均通过。两个试跑服务仍各 1/1 就绪，HTTP 健康检查均返回 200。

## 回归与缺口

运行 `go -C backend test -race ./internal/controlplane/repobrowse ./internal/controlplane/projectci ./cmd/controlplane`。真实源检查 `TestDevGitSourceDrill` 默认跳过，仅限可信开发环境，须指定 `ROCK_SOURCE_DRILL=rock-dev`、Pod Namespace、数据库与密钥环配置、`DRILL_TEAM`、`DRILL_PROJECT`、`DRILL_BRANCH`、`DRILL_COMMIT` 和逗号分隔的 `DRILL_CONTEXTS`。仅回读并计算摘要，不触发构建和部署。

识别接口另运行 `go -C backend test -race ./internal/controlplane/httpapi`。本轮沿用仓库浏览器的 HTTPS、包体、解码、文件大小及最近 20 个第一父提交限制。尚未实现长期 Git 对象缓存、专用 PVC 和数据库元数据、异步导入与故障恢复、构建方案确认和执行器隔离。后续应通过持久化快照重跑，不依赖分支仍能访问旧提交；未成功导入时不得更换输入。
