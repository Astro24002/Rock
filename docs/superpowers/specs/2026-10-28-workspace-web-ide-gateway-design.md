# Workspace Web IDE 鉴权网关

在 Docker 运行时之上增加浏览器连接。API、Worker、Gateway 为独立进程；仅 Worker 挂载 Docker socket。Gateway 读取权威数据库并代理 HTTP/WebSocket，不执行容器创建或 Git 操作。

## 入口与权限

`POST /v1/teams/:team_id/projects/:project_id/workspaces/:workspace_id/ide-ticket` 使用正常 Bearer 身份和显式 Team header，要求有效 Team developer/admin，且调用者为 Workspace Owner 或该 Team admin。平台角色本身不隐式获得开发文件访问权。Workspace 必须属于路径中的 Team/Project、处于 ready，并具有本 namespace 的网关网络准备记录。SSH 是否可以连接独立通过 `ssh_available` 表达，具备 SSH 镜像约定并完成公钥同步后可为 true。

票据接口属于短期访问凭据签发，不创建业务 Operation，不要求幂等键。返回固定网关 URL、随机 256 bit 票据和到期时间。票据最长 45 秒，数据库只保存 SHA-256 摘要。相同票据通过事务锁和条件删除保证只能交换一次；不把身份 JWT 传到 IDE。

浏览器在点击事件内打开空窗口，清除 opener，使用 POST 表单将票据提交到 `/_rock/connect`。票据不进入 URL、浏览器地址历史或控制台请求历史明文；后者显示隐藏标记。Gateway 只接受配置的控制台 Origin，并以 303 跳转到镜像版本的 IDEPath。

交换后生成新的随机会话，使用 HttpOnly、host-only、SameSite=Lax cookie。正式 HTTPS 配置启用 Secure 和 `__Host-` cookie 前缀；HTTP 仅允许本地开发域。会话上限 30 分钟，并受签发时身份 JWT 的剩余有效期限制。票据/会话绑定 User、Team、Project、Workspace、实际实例 ID 和访问代次，实例替换或生命周期命令受理后必须重新进入。下次签发清理已过期票据和会话；不依赖内存会话，网关普通重启不丢失会话。

每次代理请求重新检查用户状态、有效团队关系、角色、Workspace 状态和实例。WebSocket 在建立时检查，并每 10 秒复核；权限撤销、退出、实例或状态变化会终止连接，数据库不可用时拒绝访问。HTTP 流的最长寿命为会话剩余时间。`POST /_rock/logout` 要求当前 IDE Origin，删除当前会话并清除 cookie。关闭控制台标签页不会自动撤销已独立签发的 IDE 会话；其上限与上述复核仍然有效。

## 浏览器隔离与代理

每个 Workspace 使用独立 hostname，例如本地 `http://<workspace-uuid>.localhost:8093`。正式部署需为 Workspace 配置独立于控制台的域名和 wildcard DNS/TLS，例如控制台 `rock.example.com`，开发空间 `<uuid>.ide.example.net`。配置拒绝将控制台放在 Workspace 域及其子域中；只换 URL 路径或端口不能满足此隔离约定。

控制台 CSP 只增加配置的 Workspace 表单目标，连接请求仍然同源。IDE 新窗口无法访问控制台 sessionStorage；各 Workspace 也有不同浏览器 Origin。Gateway 校验完整 Host（含端口），拒绝任意主机路由；不采用客户端转发头决定目标。

目标来自固定 Workspace 容器名和不可变环境版本端口，客户端不能指定任意 URL 或转发端口。IDEPath 只是首次进入路径，后续路径与查询参数原样代理，以支持 IDE 资源与 WebSocket。Gateway 移除平台会话 cookie、Authorization、代理认证和伪造的控制面/转发身份头，仅向 IDE 传递非平台 cookie。禁止上游覆盖平台 cookie、设置父域 cookie或开放跨域凭据访问。WebSocket 和带 Origin 的请求要求当前 IDE Origin；跨站写入被拒绝。

## Docker 接入

Worker 的可选 `-gateway-container` 指定本 namespace 且标记 `rock.controlplane.role=gateway` 的运行中容器。准备 Workspace 时只将此网关连接到该 Workspace 的独立网络，不把 Workspace 接到数据库网络，也不开放 Workspace 宿主机端口。检查通过后保存 `runtime.gateway_namespace`。Worker 每 30 秒核对本 namespace 的 Workspace 网络并恢复网关连接，处理网关容器被重建的情况。Gateway 不持有 Docker socket，使用非 root 用户；Workspace 容器不持有数据库凭据。

API 列表的 `ide_available` 表示记录满足当前调用者的连接条件；网络临时故障仍由实际连接反馈 502。它不表示持续运行监测。`ssh_available` 独立按 SSH 网关与公钥同步状态计算，`connections_available` 为两个入口的任一可用，页面只显示已实现入口。

## 本地运行与验证

`make controlplane-dev-worker-up` 启动 API、Gateway 和 Worker。控制台仍为 `http://127.0.0.1:8090`，网关监听 `127.0.0.1:8093`；8091 的旧原型服务不受影响。可通过 `ROCK_DEV_GATEWAY_PORT` 更换端口。外部访问时应配置真实公开 Origin、独立 Workspace 域与 HTTPS 反向代理，同时转发 WebSocket；本地 localhost 域仅适合本机浏览器。

迁移 8 增加独立 ticket/session 表，沿用现有数据库字符集，避免与已有外键列冲突。迁移不改写既有 Workspace；没有网关网络记录的历史 ready Workspace 不会自动显示连接入口。

测试覆盖一次性票据、用户/团队/Owner 权限、过期和实例替换、跨空间拒绝、会话撤销、上游凭据过滤、真实 HTTP/WebSocket 和注销后已建立 socket 断开。`dev/controlplane/check-workspace-ide.cjs` 使用独立 MariaDB schema、真实 API/Worker/Gateway、Docker 网络和 Playwright 验证浏览器票据交换与多端布局；测试后只清理自己的资源。已使用 code-server 4.143.1 实测仓库文件编辑保存、终端命令执行，以及网关容器重建后网络与原会话恢复。本地开发目录已登记实际构建的基础环境版本，不自动创建示例项目或 Workspace。

暂停、恢复和回收已接入，详见 [生命周期设计](2026-10-28-workspace-lifecycle-design.md)。命令事务删除会话并轮换访问代次，避免恢复同一实例后旧会话或迟到凭据重新获得访问。SSH 公钥登记和网关见 [SSH 连接设计](2026-10-28-workspace-ssh-design.md)。私有 Git/镜像凭据、镜像构建以及 AI 供应商仍为后续能力。可选的 `dev/workspace-code-server` 提供真实编辑器镜像构建配方，不预装 AI 工具或用户 SSH 密钥。
