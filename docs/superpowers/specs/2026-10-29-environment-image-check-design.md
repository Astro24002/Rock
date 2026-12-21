# 开发环境镜像契约检查

## 范围

已实现独立的环境版本检查：登记不可变镜像版本后，在开发环境页面发起检查，Worker 使用固定 digest 和启动配置创建临时环境，保存分项结果与执行历史。

检查不检出项目代码，不创建 Workspace 权威记录，不执行项目 CI 或制品验证，也不修改已有 Workspace。结果表示该版本在当前 Docker 节点的一次契约检查通过，不保证其他节点可拉取，也不代表模型供应商可调用。

显式镜像构建与版本保存、私有 Registry 拉取已实现，分别见[镜像构建设计](2026-10-30-environment-image-build-design.md)与[私有 Registry 设计](2026-10-30-private-registry-design.md)。契约检查为这些能力提供验收环节，不隐式导出运行中的用户目录或制作容器快照。

## API 与权限

| API | 用途 |
| --- | --- |
| POST `/v1/development-environment-versions/:version_id/checks` | platform_admin 检查平台预置版本 |
| POST `/v1/teams/:team_id/development-environment-versions/:version_id/checks` | 环境创建者、Team admin 或显式 platform_admin 检查所属团队版本 |
| GET `/v1/teams/:team_id/development-environment-versions/:version_id/checks` | 有效团队成员读取可见环境版本最近十次检查 |

POST body 为 `{}`，使用现有 Bearer 身份、作用域、Idempotency-Key、Operation 与事务 Outbox。重复幂等键返回同一 Operation；同一版本同时最多一个 pending/running 检查，其他请求返回 409 `ENVIRONMENT_CHECK_IN_PROGRESS`。Operation 成功表示受理，执行结果保存在独立记录中。检查 ID 与发起 Operation ID 相同。

版本配置保持不可变，检查失败后使用新幂等键重新检查，保留历史。执行前再次核对发起用户状态、当前平台角色或团队成员与环境归属。权限失效时停止执行新检查，仍清理同一检查的历史临时资源。

## 执行与隔离

迁移 `000011_environment_checks` 新增检查表，状态为 pending、running、passed、failed，保存固定镜像、版本、发起人、阶段、结果和稳定错误码；活动版本唯一约束避免并发重复。Outbox 记录租约，Worker 续租并按 token 与到期时间限制观察及最终写入。

检查和 Workspace 事件共用 Docker Worker，优先处理 Workspace 请求。`-once` 在没有 Workspace 事件时执行一次检查。长时间运行的检查不会阻塞独立的 Workspace 健康监测循环。

每次检查使用 `rock-check-{check-id}` 资源名和独立标签，创建空持久卷，使用 `network=none`，不挂载宿主机目录、Docker socket、用户工作区或平台凭据，也不发布端口或接入 IDE/SSH 网关。计算限制沿用 Worker 的能力、CPU、内存和进程数限制；临时容器不保存日志。

检查步骤：

1. 清理该检查上次中断后遗留的归属匹配资源，准备固定 digest。
2. 验证 `/bin/sh`、Git、chown 和 CA 证书；只在空卷初始化 `.git` 并分配运行用户权限。
3. 按环境版本启动，探测 IDE 健康 HTTP 与 SSH 协议 banner。
4. 验证运行用户可写 `/workspace` 并使用 Git；声明 SSH 用户时验证该用户存在；声明 Claude Code/Codex 时验证 `claude`/`codex` 在运行用户 PATH 中。
5. 回收临时容器、匿名卷和检查卷。资源回收也是通过条件。

SSH 检查不登录，不生成用户密钥；AI 工具检查不调用模型，不声明认证、工具调用或流式能力已验证。代码目录来自空卷；需要外网才能启动的镜像可能在此检查失败，需要把启动依赖纳入镜像。

准备与启动使用五分钟总超时，服务等待沿用 Worker 就绪上限。取消和错误也执行限时清理。重试使用同一检查 ID 清理遗留资源；外部操作通过检查 ID 的执行锁串行，防止旧租约执行者和接管者同时清理。只删除 namespace、检查 ID、角色、镜像匹配的容器，以及归属匹配的卷。清理失败显示明确错误，需要重新检查或管理员处理，不标记 passed。

## 页面与验证

环境版本下显示检查按钮、当前阶段、分项结果、时间与历史。运行时自动刷新检查记录，保留当前手动查看的 API 响应；切换团队/版本或退出身份后丢弃旧请求结果。检查结果不改变版本的 registered 状态，不强制阻止创建 Workspace。

验证包含权限与跨团队访问、幂等和重复执行、不可变输入、执行时撤权、租约接管和过期写入拒绝、缺少回收结果不能通过、非本检查资源不删除。真实 Docker/MariaDB/浏览器验证正常 code-server 镜像、声明不存在 Codex 的失败、临时资源回收，以及检查期间原 Workspace 实例保持不变。覆盖迁移 1-11 和 10/11 回滚重放、桌面与手机显示。
