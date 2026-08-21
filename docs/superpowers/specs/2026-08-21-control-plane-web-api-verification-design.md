# Rock Control Plane Web API Verification Console

## Status

本文定义 Rock 独立控制面的首版 Web 验证台。目标不是交付最终业务控制台，而是提供一个能在浏览器中直接验证当前后端 API、认证边界和 Phase 0/Phase 1 核心命令的最小可用界面。

## Goal

用户启动独立控制面后，打开浏览器即可完成以下验证：

1. 检查服务健康和数据库就绪状态。
2. 使用真实 RS256 Bearer token 查询当前 User、有效 Team Membership 和 Team Context。
3. 通过页面提交创建 Team、授予 Membership、撤销 Membership 命令。
4. 看到 HTTP 状态、稳定错误码、`request_id` 和成功的 `operation_id`。
5. 在不增加匿名后门、不复用旧项目代码的前提下验证 API 行为。

## Scope

### Included

- 同一控制面进程提供的静态 Web 页面。
- 轻量原生 HTML、CSS 和 JavaScript，不引入 Node、React、Vite 或旧项目前端依赖。
- 页面级 token 输入和当前浏览器会话保存。
- 健康检查、身份查询、Team 列表、Team Context 查询。
- 三个现有 Phase 1 命令的表单：创建 Team、授予 Membership、撤销 Membership。
- 最近请求/响应结果展示，包含 method、path、HTTP status、request ID、operation ID 和错误 envelope。
- 响应式窄屏布局，保证本地开发和桌面浏览器均可使用。

### Excluded

- 真实 IdP 登录、OAuth/OIDC 回调和 token 签发。
- 前端自行生成或伪造 JWT。
- 用户目录、Team 成员列表和 Operation 查询 API；当前后端尚未定义这些查询契约。
- 业务工作台、Service、Environment、审批、执行器和事件分发界面。
- 生产级前端打包、CDN、独立域名和跨域部署。

由于当前 API 没有公开用户目录和 Team 成员列表，授予 Membership 时页面要求输入目标 `user_id`，撤销 Membership 时要求输入 `membership_id` 和 `expected_version`。这保持首版完全基于现有 API，不通过数据库直读或新增未设计的管理接口补数据。

## User Flow

### 1. Connect

页面加载后自动请求 `/healthz` 和 `/readyz`，显示 API 在线状态和数据库就绪状态。用户在认证区域粘贴 RS256 JWT；token 只保存到 `sessionStorage`，关闭浏览器标签页后清除。页面不会把 token 写入 URL、请求日志或后端。

### 2. Inspect identity and team scope

保存 token 后，页面请求 `/v1/me` 和 `/v1/me/teams`。Team 列表使用 `/v1/me/teams` 返回的 Team UUID、slug、name 和 role。用户选择一个 Team 后，页面以路径 Team UUID 和匹配的 `X-Active-Team-Id` 请求 `/v1/teams/:team_id/context`，展示最终解析出的 Membership 和角色。

### 3. Exercise commands

- 创建 Team：输入 slug 和 name，页面自动生成唯一 `Idempotency-Key`，调用 `POST /v1/teams`。
- 授予 Membership：选择 Team，输入目标 User UUID、固定角色和可选时间范围，调用 `POST /v1/teams/:team_id/memberships`。
- 撤销 Membership：选择 Team，输入 Membership UUID 和 expected version，调用 `POST /v1/teams/:team_id/memberships/:membership_id/revoke`。

命令成功时保留并展示 Operation UUID；命令失败时展示控制面稳定错误码和 request ID，并提示下一步检查项。每次请求结果都会进入最近请求列表，便于连续验证。

## Architecture

```text
browser
  -> GET /
  -> embedded static assets
  -> same-origin control-plane HTTP API
       /healthz /readyz
       /v1/me /v1/me/teams
       /v1/teams/:team_id/context
       /v1/teams and membership commands
```

新增 `internal/controlplane/web` 包，使用 Go `embed.FS` 嵌入 `index.html`、`app.js` 和 `styles.css`，并由 `cmd/controlplane` 在构建 router 后挂载 `/`、`/app.js` 和 `/styles.css`。API 路由、认证中间件、数据库和领域服务保持原有边界不变。

页面使用原生 Fetch API 调用同源接口。所有需要认证的调用附带 `Authorization: Bearer <token>`；Team Context 和 Team Admin 命令附带匹配的 `X-Active-Team-Id`；写命令附带一个自动生成的 `Idempotency-Key`。前端不改变后端权限判断，平台管理员和 Team Admin 的差异仍由后端决定。

## Error Handling

前端统一解析控制面 response envelope：

- HTTP 2xx：显示 `data`，命令结果提取 `operation_id`。
- HTTP 401/403：提示 token 无效、身份未登记或权限/Team Scope 不满足。
- HTTP 404/409：显示后端稳定错误码，例如 `TEAM_NOT_FOUND`、`TEAM_SLUG_ALREADY_EXISTS`、`MEMBERSHIP_ALREADY_ACTIVE` 和 `CONCURRENT_MODIFICATION`。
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
4. 三个 Phase 1 命令均可从页面发起，并显示真实后端返回的 Operation UUID 或稳定错误码。
5. 页面不降低后端认证、Team Scope、平台角色和幂等校验要求。
6. Web 实现不导入旧服务、旧前端、旧数据库或旧 CI 依赖。
