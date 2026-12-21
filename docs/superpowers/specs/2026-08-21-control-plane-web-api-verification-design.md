# Rock Control Plane Web API Verification Console

## Status

本文定义 Rock 独立控制面的首版 Web 验证台。该页面已接入控制面 Go 进程，服务端嵌入 `index.html`、`app.js` 和 `styles.css`，调用健康、身份、团队上下文、Phase 1 命令、Team-scoped Project API 和 Workspace 权威记录 API。目标不是交付最终业务控制台，而是提供一个能在浏览器中直接验证当前后端 API、认证边界和项目/开发空间记录流程的最小可用界面。

2026-11-02：控制台从页面内锚点导航调整为独立路径导航，继续使用 Go 嵌入资源和原生 JavaScript。每次只展示当前入口对应的内容。新增邮箱密码登录和平台管理员用户/团队管理，首页 `/` 默认进入 `/login`；详见[用户登录与团队分配设计](2026-11-02-user-login-team-administration-design.md)。

工程项目首页以当前团队的项目列表为主，项目创建通过弹窗完成。项目详情使用 `/projects/detail?team=...&project=...`，展示代码仓库、开发空间、项目集成和项目配置；`view` 参数保留详情内的当前视图。直接访问时仅对当前用户的有效团队恢复团队选择，项目数据仍通过团队范围 API 获取。项目集成通过 Argo Workflows 执行固定 Commit 的单项目 CI，提供配置、手动执行、状态、步骤、日志、制品输出、重跑及取消，详见 [Argo CI 设计](2026-11-06-project-ci-argo-design.md)。项目验证仍为未开放入口。

| 内容 | 路径 |
| --- | --- |
| 用户登录 | `/login` |
| 用户管理（平台管理员） | `/admin/users` |
| 团队管理（平台管理员） | `/admin/teams` |
| 工程项目 | `/projects` |
| 工程项目详情 | `/projects/detail` |
| 开发空间 | `/workspaces` |
| 开发环境 | `/environments` |
| 模型供应商 | `/settings/models` |
| 服务凭据 | `/settings/credentials` |
| SSH 公钥 | `/settings/ssh-keys` |
| 身份与团队、Token 连接 | `/settings/identity` |
| 服务状态 | `/system/status` |
| 团队命令 | `/system/commands` |
| 请求记录与最近响应 | `/system/requests` |

当前团队选择器置于左侧导航顶部，身份入口仍位于公共区域；平台级团队管理不受当前团队限制。侧栏切换使用 History API，保留当前身份、团队、未提交表单及请求记录；直接访问、刷新、浏览器前进后退和旧锚点链接均可进入对应页面。刷新后未提交表单和内存请求记录会清空，登录状态通过浏览器会话恢复。服务端仅为上述已知路径提供控制台，不以 HTML 兜底未知 API 路径。

## Goal

用户启动独立控制面后，打开浏览器即可完成以下验证：

1. 检查服务健康和数据库就绪状态。
2. 使用真实 RS256 Bearer token 查询当前 User、有效 Team Membership 和 Team Context。
3. 通过页面提交创建 Team、授予/撤销 Membership、创建 Project 和 Workspace 记录、独立修改 Workspace 备注。
4. 看到 HTTP 状态、稳定错误码、`request_id` 和成功的 `operation_id`。
5. 在不增加匿名后门、不复用旧项目代码的前提下验证 API 行为。

## Scope

### Included

- 同一控制面进程提供的静态 Web 页面。
- 轻量原生 HTML、CSS 和 JavaScript，不引入 Node、React、Vite 或旧项目前端依赖。
- 页面级 token 输入和当前浏览器会话保存。
- 健康检查、身份查询、Team 列表、Team Context 查询。
- Team Project 列表和仓库登记表单。
- 项目 Workspace 列表、Workspace 请求记录创建和备注更新。
- Docker 运行阶段、失败重试，以及通过独立鉴权网关打开 Web IDE；票据在请求历史中隐藏。
- 开发环境目录、平台/团队环境登记、不可变镜像版本追加，以及 Workspace 的固定版本选择。
- 三个现有 Phase 1 命令的表单：创建 Team、授予 Membership、撤销 Membership。
- 最近请求/响应结果展示，包含 method、path、HTTP status、request ID、operation ID 和错误 envelope。
- 响应式窄屏布局，保证本地开发和桌面浏览器均可使用。

### Excluded

- 外部 IdP 登录、OAuth/OIDC 回调和 token 签发；本地密码登录及浏览器会话已在后续设计中实现。
- 前端自行生成或伪造 JWT。
- Operation 查询 API；后续用户目录与团队成员分配已在上述登录设计中实现。Workspace Owner 选择仍通过受 Team Scope 保护的有效 developer/admin 名单完成。
- 业务工作台、Service、Environment、审批、执行器和事件分发界面。
- 生产级前端打包、CDN、独立域名和跨域部署。

早期验证表单仍允许通过 `user_id`、`membership_id` 和 `expected_version` 调试成员命令；日常账号查询和创建在 `/admin/users` 完成，团队创建、成员搜索、角色分配和成员撤销在 `/admin/teams` 完成，不再要求管理员手动填写 UUID。两个入口各自保留搜索条件和操作反馈。

## User Flow

### 1. Connect

页面加载后自动请求 `/healthz` 和 `/readyz`，显示 API 在线状态和数据库就绪状态。用户在认证区域粘贴 RS256 JWT；token 只保存到 `sessionStorage`，关闭浏览器标签页后清除。页面不会把 token 写入 URL、请求日志或后端。

### 2. Inspect identity and team scope

保存 token 后，页面请求 `/v1/me` 和 `/v1/me/teams`。Team 列表使用 `/v1/me/teams` 返回的 Team UUID、slug、name 和 role。用户选择一个 Team 后，页面以路径 Team UUID 和匹配的 `X-Active-Team-Id` 请求 `/v1/teams/:team_id/context`，展示最终解析出的 Membership 和角色。

### 3. Exercise commands, Projects, and Workspaces

- 创建 Team：输入 slug 和 name，页面自动生成唯一 `Idempotency-Key`，调用 `POST /v1/teams`。
- 授予 Membership：选择 Team，输入目标 User UUID、固定角色和可选时间范围，调用 `POST /v1/teams/:team_id/memberships`。
- 撤销 Membership：选择 Team，输入 Membership UUID 和 expected version，调用 `POST /v1/teams/:team_id/memberships/:membership_id/revoke`。
- 项目登记：选择 Team，输入稳定 slug、HTTPS 仓库地址、默认分支和备注，调用 `POST /v1/teams/:team_id/projects`；随后刷新 `GET /v1/teams/:team_id/projects`。
- Workspace 登记：选择 Project 和有效 developer/admin Owner，提交来源分支、完整 Commit、独立工作分支和带 SHA-256 digest 的镜像引用，调用 `POST /v1/teams/:team_id/projects/:project_id/workspaces`；Owner 默认当前用户，列表使用对应 `GET` 路由读取。
- Workspace 备注：携带当前 `version` 调用 `PATCH /v1/teams/:team_id/projects/:project_id/workspaces/:workspace_id/note`。备注变更不触发运行时操作。

项目列表和创建都使用显式 `X-Active-Team-Id`。读取限于有效 Team Membership；创建限于 Team `developer` / `admin` 或 `platform_admin`。此 API 只登记仓库元数据，不访问 Git remote，不代表仓库凭据已连接。

Workspace 创建默认将当前用户设为 Owner，也允许从 `GET /v1/teams/:team_id/workspace-owners` 选择有效 developer/admin；服务端在创建事务内复核资格，并把 Owner 写入 Operation 审计目标。服务端生成 `rock-{project-slug}-{resource-username}-{suffix}` 名称，并以 `requested` 状态登记。页面要求手动提供固定 Commit；环境来源默认选已登记环境版本，也保留直接提供镜像 digest 的入口，提交时只发送其中一个。备注使用版本号做并发控制，只写平台数据库。

开发环境通过 `GET /v1/teams/:team_id/development-environments` 查询平台预置和本 Team 的用户目录；通过同路径 `/:environment_id/versions` 查询版本。环境与版本登记分别调用对应 POST，平台预置写入使用 `/v1/development-environments` 平台作用域路由。版本表单包含固定 digest、IDE/SSH 端口、路径、运行用户、逐行启动参数和工具复选项。版本选择提供加载、空列表和失败状态；切换团队清空旧目录及版本，过期异步响应不能覆盖新团队数据。当前只登记配置，不检查镜像仓库或连接 IDE，也不启动运行环境。

命令成功时保留并展示 Operation UUID；命令失败时展示控制面稳定错误码和 request ID，并提示下一步检查项。每次请求结果都会进入最近请求列表，便于连续验证。

工程项目提供默认环境配置表单：选择项目、开发环境和固定版本，或显式清除默认值，以查询到的 `config_version` 作为 `expected_version` 提交 PATCH。只有成功读取配置后才允许保存，409 冲突提示重新查询。创建 Workspace 自动选中默认版本并保留手动切换能力；切换 Team 或 Project 后，过期的版本查询不得覆盖新选择。

Workspace 列表展示 Worker 实际准备阶段和代码/卷/IDE/SSH 检查。失败显示稳定错误原因，仅 Owner 或团队管理员显示重试按钮，以查询到的 Workspace 版本提交重试命令。可关闭的自动刷新每三秒查询，编辑备注或标签页不可见时暂缓；切换团队/项目后忽略过期响应。当前不显示 IDE/SSH 用户连接入口。

## Architecture

```text
browser
  -> GET /
  -> embedded static assets
  -> same-origin control-plane HTTP API
       /healthz /readyz
       /v1/me /v1/me/teams
       /v1/teams/:team_id/context, /workspace-owners, /projects, and project workspaces
       /v1/teams, membership, project, and workspace commands
```

新增 `internal/controlplane/web` 包，使用 Go `embed.FS` 嵌入 `index.html`、`app.js` 和 `styles.css`，并由 HTTP router 挂载 `/`、`/app.js` 和 `/styles.css`。API 路由、认证中间件、数据库和领域服务保持原有边界不变。

页面使用原生 Fetch API 调用同源接口。所有需要认证的调用附带 `Authorization: Bearer <token>`；Team 范围查询和命令附带匹配的 `X-Active-Team-Id`；写命令附带一个自动生成的 `Idempotency-Key`。前端不改变后端权限判断，平台管理员和 Team Membership 的差异仍由后端决定。

## Error Handling

前端统一解析控制面 response envelope：

- HTTP 2xx：显示 `data`，命令结果提取 `operation_id`。
- HTTP 401/403：提示 token 无效、身份未登记或权限/Team Scope 不满足。
- HTTP 404/409：显示后端稳定错误码，例如 `TEAM_NOT_FOUND`、`TEAM_SLUG_ALREADY_EXISTS`、`PROJECT_SLUG_ALREADY_EXISTS`、`PROJECT_REPOSITORY_ALREADY_EXISTS`、`WORKSPACE_BRANCH_ALREADY_ACTIVE`、`MEMBERSHIP_ALREADY_ACTIVE` 和 `CONCURRENT_MODIFICATION`。
- 网络错误：显示无法连接 API 的本地错误，不伪造成功状态。

所有展示文本都通过 DOM 文本节点或 HTML 转义写入，后端返回内容不能注入页面结构。token、请求 Authorization header 和命令 secret 不写入请求历史。

## Testing

### Backend

- Web 静态资源挂载测试确认 `/` 返回 HTML，`/app.js` 和 `/styles.css` 返回正确内容类型。
- router wiring 测试确认新增 Web 路由不影响现有 API、404 envelope 和认证路由。
- 现有控制面全量测试、race、构建、`go vet` 和 `git diff --check` 继续通过。

### Frontend

- 使用浏览器 smoke test 验证页面加载、健康检查、token 保存、Team 选择、Context 查询和命令请求构造。
- smoke test 使用 mock HTTP server 或测试路由，不使用真实 token，不连接生产数据库。
- 手工验收使用真实控制面和 bootstrap 后的 RS256 token，覆盖成功命令、缺少 token、权限失败、重复 slug、幂等冲突和 stale version。

## Acceptance Criteria

1. `make controlplane-run` 启动后，访问 `http://127.0.0.1:8090/` 能看到验证台，不返回 API 404 envelope。
2. 页面在没有 token 时仍能执行 `/healthz` 和 `/readyz` 检查，并明确提示需要 token 才能访问身份 API。
3. 有效 token 可以在页面中查询 `/v1/me`、`/v1/me/teams` 和选定 Team Context。
4. Phase 1 命令、Team Project 查询/创建、Project Workspace 查询/创建和备注更新均可从页面发起，并显示真实后端数据、Operation UUID 或稳定错误码；Workspace Owner 只能选有效 developer/admin。
5. 页面不降低后端认证、Team Scope、平台角色和幂等校验要求。
6. Web 实现不导入旧服务、旧前端、旧数据库或旧 CI 依赖。
