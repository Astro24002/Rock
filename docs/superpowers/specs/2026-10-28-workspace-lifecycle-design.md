# Workspace 暂停、恢复与回收

此纵切在现有 Docker Worker 和 Web IDE 网关上实现 Workspace 生命周期。API 接受命令、记录 Operation 和事务 Outbox；Worker 执行实际资源操作。Operation 成功表示请求已受理，最终结果以 Workspace 状态和 `runtime` 为准。

## 状态与命令

| 命令 | 允许起点 | 处理中 | 成功结果 |
| --- | --- | --- | --- |
| pause | ready | pausing | paused |
| resume | paused | resuming | ready |
| recycle | ready / paused / failed | recycling | recycled |
| retry | failed | 上次失败操作的处理中状态 | 该操作的成功结果 |

接口为 `POST /v1/teams/:team_id/projects/:project_id/workspaces/:workspace_id/{pause,resume,recycle}`，请求体为 `{"expected_version":3}`。沿用身份 Bearer、显式 Team header 和 `Idempotency-Key`。仅 Owner 或管理员可以提交；有效 Team、角色与目标范围在命令事务中复核。同一幂等键重放不追加事件，旧版本返回 `409 CONCURRENT_MODIFICATION`，不允许的起点返回 `409 WORKSPACE_STATE_CONFLICT`。处理中不叠加其他生命周期命令。

失败保存 `runtime.action` 和稳定错误码，`retry` 重试原操作。例如恢复失败后重试恢复，不会重新检出代码或创建一个替代容器。既有创建失败记录没有 action 时按创建重试。

## 资源行为

暂停通过 Docker graceful stop 停止计算进程，保留同一容器和 `/workspace` 持久卷，不是内存快照。终端进程不会在恢复后续跑，未保存的编辑器缓冲不属于文件持久化保证。

恢复核对容器归属、实例 ID、镜像和持久卷，启动原实例并重新检查 IDE / SSH 服务。它不拉取新镜像、不重新运行 Git 准备、不 reset 文件、不重建容器或卷。容器缺失时报告 `WORKSPACE_INSTANCE_MISSING`，不悄悄替换实例。

回收停止并删除本 Workspace 的容器、遗留准备容器和独立网络，仅断开同 namespace 的受管网关。所有资源均校验 namespace、Workspace 和固定输入；外来同名资源拒绝操作。删除容器不带删除卷选项。

普通回收保留持久卷、仓库文件（含未提交内容）、固定环境版本、来源 Commit 和数据库备注。容器可写层中的临时定制会随实例删除；需保留的定制应进入镜像或持久卷。回收完成后释放工作分支占用，允许新建 Workspace 使用该分支。`recycled` 为此版本的终态；从保留卷恢复为新空间、卷删除、快照和主动替换环境版本尚未实现。

## 连接撤销

命令受理事务立即将 Workspace 改为处理中、轮换 `runtime.access_generation`，删除现有票据和会话。票据与会话绑定此代次及实例 ID，每次 HTTP 请求和 WebSocket 定期复核。暂停、恢复、回收期间不签发 IDE 票据。

即使某个票据签发或会话交换在撤销之后才提交，旧代次也不能在恢复后重新获得访问。同一容器 ID 不会复活旧连接；恢复 ready 后必须重新从控制台打开 Web IDE。已建立 WebSocket 依照网关最多 10 秒的复核周期撤销，暂停同时终止上游进程。

## Worker 并发与故障

Outbox 使用租约、心跳和写入令牌校验。每个 Workspace 的外部执行还通过独占锁串行化，避免旧租约尚未退出时，新 Worker 执行后续资源操作。MySQL / MariaDB 使用独立数据库连接持有 `GET_LOCK`，获取后再次核对当前租约；执行和最终结果写入完成后释放。释放失败丢弃连接。Worker 连接池至少需要三条连接，分别容纳执行锁、工作查询和租约续约。

暂停与回收属于清理操作，受理后即使 Owner 被停用也可执行；创建和恢复仍复核 Owner 的有效团队开发权限。Worker 停止或租约失效不写业务失败，事件留待重领。重复执行复用实际资源状态；回收允许实例或网络已经不存在，但不会删除持久卷。

网关网络核对只恢复仍有受管 Workspace 容器的网络，避免在回收过程中重新连接已经只剩网关的网络。

## 数据与界面

迁移 9 扩展 Workspace / Operation / Outbox 类型约束，并为 ticket/session 表添加 `access_generation`。既有会话默认空代次，下一次生命周期命令会撤销。向下迁移仅适用于没有新增生命周期状态、Operation 或事件的数据库，不能为回滚删除审计历史。

Web 验证台按状态与权限显示暂停、恢复、回收和相应重试按钮，处理中自动刷新。回收先确认计算实例和临时定制的影响。状态反馈区分请求受理和 Worker 执行结果，已停止的 IDE / SSH 检查不显示为可连接。

## 验证

Go 测试覆盖命令权限、范围、CAS、幂等重放、失败动作重试、Worker 状态落库、备注与镜像保留、旧租约串行接管，以及同实例恢复后迟到凭据失效。

`dev/controlplane/check-workspace-ide.cjs` 在独立 MariaDB schema 中验证迁移 1–10、迁移 10 down/up，使用真实 code-server、API、Gateway、两个 Worker、OpenSSH 和 Playwright。检查编辑与终端文件跨暂停恢复保留、旧会话不复活、新会话可连接、回收确认、容器及网络删除、持久卷保留、工作分支释放和桌面/手机布局。SSH 可选检查由 ROCK_IDE_TEST_SSH=1 启用。测试只清理其独立 schema 与 namespace，不写入正常开发数据库的示例项目。
