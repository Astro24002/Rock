# Workspace Docker 运行时首版

后续进展：2026-10-28 已增加独立 Web IDE 鉴权网关，连接字段与页面以 [网关设计](2026-10-28-workspace-web-ide-gateway-design.md) 为准。下文保留首次运行时交付时的边界。

本轮把 `workspace.requested` 从持久交接记录接到独立 Worker。默认 API 进程继续不持有 Docker 权限；本地开发通过 Compose 的 `workspace-runtime` profile 显式启用 Worker。运行时接口与 Docker 适配器独立，后续可接其他资源后端。

## 领取与一致性

Worker 只领取 `workspace.requested`，其他 Outbox 事件保持原状。MariaDB 使用 `FOR UPDATE SKIP LOCKED`；领取时写随机租约令牌、90 秒到期时间并递增尝试次数。30 秒续租，过期 processing 事件可重新领取。每次阶段回写与最终状态提交都在事务内检查令牌和到期时间，过期 Worker 不得写入结果。

命令 Operation 成功表示创建意图已被持久接受。运行成功或失败保存在 Workspace 与对应 Outbox 中，不改写原命令结果。领取时 requested 转 provisioning，最终仅在代码、持久卷、IDE HTTP 健康及 SSH 协议服务检查都通过时转 ready；准备错误转 failed，页面显示稳定错误码。

运行观察独立于备注。阶段更新不增加 Workspace 版本，状态变更增加版本；Worker 更新指定运行字段，不覆盖用户备注。进程退出保留未完成租约，后续 Worker 重新核对确定输入并复用已创建的资源。

## Docker 资源

每个 Workspace 创建一个独立 bridge 网络、一个挂载到 `/workspace` 的命名持久卷和一个非特权开发容器。容器、网络和卷均标记控制面 namespace 和 Workspace UUID；同名资源归属不匹配时拒绝接管。固定镜像引用必须包含 SHA-256 digest；没有本地镜像时按确定引用拉取。

代码准备由同一镜像的临时初始化容器完成，镜像需有 `/bin/sh`、Git、HTTPS CA 和 `chown`。初始化容器使用 root，仅增加卷权限调整需要的能力，不挂载 Docker socket；开发容器使用版本配置的运行用户，禁止提权、移除 Linux capabilities，默认限制 1 CPU、2 GiB 内存及 512 个进程，限制日志大小。初期资源限制固定在适配器，暂不提供团队配额调度。

初始化仅支持公开或无需凭据的 HTTPS Git 仓库。fetch 指定来源分支，校验指定完整 Commit 属于已获取的分支历史，再建立独立工作分支。凭据接入、子模块和 Git LFS 尚未实现。成功后在 `.git/rock-source-commit` 保存首次准备标记；重复执行检查固定输入并保留用户修改，不重置工作目录。初始化容器按租约尝试命名；重新领取后先清理归属匹配的旧尝试初始化容器，避免它继续修改同一卷；当前尝试完成后只清理自己的初始化容器。

开发容器按环境版本的参数数组启动，不经过 shell 拼接。Worker 把同架构的静态探测程序放入容器 `/tmp`，用配置的运行用户执行健康检查。IDE 路径要求 HTTP 2xx；SSH 端口要求有效 SSH-2.0 banner，不能用普通 TCP 开口冒充。IDE/SSH 就绪探测上限 90 秒，单次准备上限 10 分钟。检查失败会停止本次开发容器，保留卷和代码供检查及重试。

## API 与页面

Workspace GET 返回 `runtime`，包含阶段、稳定错误码、检查结果、后端与资源标识和观察时间。后续已接入独立鉴权 Web IDE、SSH 跳板和[持续健康检查](2026-10-29-workspace-health-design.md)：`ide_available` 与 `ssh_available` 分别表示当前用户是否可连接，`connections_available` 为任一入口可用。`ready` 是生命周期结果，顶层 `health` 独立反映运行状态与观察时效。

`POST /v1/teams/:team_id/projects/:project_id/workspaces/:workspace_id/retry` 使用 `expected_version` 和幂等键。仅 Owner、Team admin 或显式 platform admin 可以重试 failed Workspace；成功将其改为 requested，原子新增 Operation 与 `workspace.requested` Outbox。复用同一 Workspace、卷及固定代码/镜像输入，不自动跟随新项目默认版本。旧失败事件保留。

页面提供阶段与四项检查、稳定错误原因、失败重试按钮、可关闭的三秒自动刷新。编辑备注或标签页不可见时暂缓刷新。暂停、恢复、普通回收、鉴权连接和凭据服务仍是后续实现，当前不显示可用连接。

## 验证

普通测试覆盖租约争抢和过期接管、旧 Worker 回写拒绝、备注保留、Owner 权限复核、未完整就绪不能成功，以及重试的权限/状态/并发版本/幂等行为。独立 Docker 集成测试使用测试镜像和公开 Git 仓库验证固定检出、真实 HTTP/SSH 服务检查、重复准备保留文件、资源归属拒绝和就绪超时停止计算资源。

`dev/workspace-fixture` 仅供测试。它包含健康 HTTP 服务与拒绝用户登录的 SSH 服务，不是 Web IDE，也不预装 AI 工具。测试创建的资源有独立 namespace，不写入用户项目的数据。
