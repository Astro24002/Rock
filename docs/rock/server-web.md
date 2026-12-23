# Rock v0.2.0：前端独立工程，单程序交付

2026-12-21 · [REQ-14](product.md#需求目录) / [ADR-11](architecture.md#决策记录) · R2 目标设计，未发布。主程序及镜像统一命名为 **`rock-server`**。前端独立开发、构建时嵌入 Go、部署时不需要专用反向代理。本文的目录、命令和 values 是实施契约，不是 v0.1.0 安装说明。现有实例仍按 [v0.1.0 发布说明](releases/v0.1.0.md)运维。

## 运行边界

```text
浏览器 ── HTTPS ── 集群已有 Ingress（可选，终止 TLS）
                         │
本地端口转发 ────────────┴── Service rock-server:80
                              │ targetPort: http
                              └── Deployment rock-server，1 个副本
                                  /rock-server :8090
                                  ├── 登录、注册、工作台和静态资源
                                  ├── /v1/*、/healthz、/readyz
                                  └── 仓库同步、CI、交付与观测控制器
                                         │
                                  外部 MariaDB、已配置的执行和观测端点
```

“一个程序”指一个常驻 Rock 进程、一个业务镜像、一个发布版本。不增加 frontend、Node、NGINX、BFF 或新的数据库。`/migrate`、`/controlplane-bootstrap` 仍作为同镜像的一次性 Job 命令，不在 HTTP 服务启动时自动建库或创建账号。可选 Sandbox Worker、Gateway 及其高权限保持分离。

| 对象 | v0.1.0 实际值 | v0.2.0 目标（发布名 `rock`） |
| --- | --- | --- |
| Chart / Helm release / 命名空间 | `rock` / `rock` / `rock` | 示例不变，release 和命名空间仍可指定 |
| 镜像 / 常驻入口 | `rock-controlplane:0.1.0` / `/controlplane` | `rock-server:0.2.0` / `/rock-server`，集群优先固定摘要 |
| 新装 Deployment / Service | `rock-api`，另有 `rock-nginx` | 均为 `rock-server`，由资源类型区分；没有 `rock-service` 或 `rock-frontend` 镜像 |
| 原地升级 | `rock-nginx:80` → `rock-api:8090` | 保留 `rock-api` Deployment 和 Service，直达 `rock-api:8090`，不再依赖 `rock-nginx` |
| 已有 Secret 引用 | `existingSecret: rock-config` | 新装默认 `rock-secret`；升级显式保留原引用，不复制、重命名或生成密钥 |
| 可选 ConfigMap | `verificationPolicyConfigMap` 默认空 | 新装需验证策略时建议引用 `rock-config`，只存非敏感的 `policies.json`；默认不创建，升级保留原引用 |
| Go 源码 / 配置 | `backend/cmd/controlplane`，`ROCK_*` | 不改包名、环境变量、Secret 键、数据库或 API 路径；仅改变发布产物名 |

`server` 表达同一进程服务网页、API 和异步工作；`api` 只描述部分职责，`Service` 留给 Kubernetes 网络对象。升级不为命名一致而另启一套写入者。自有资源名按 release 生成，外部 Secret 和 ConfigMap 按 values 引用。`rock-worker`、`rock-gateway`、`rock-agent` 是预留名称，不随主程序安装。

## 构建与开发

```text
frontend/
  package.json、package-lock.json、vite.config.ts、tsconfig.json
  index.html、console.html
  src/identity.ts、console.ts、routes.json   身份、控制台入口与路由清单
  src/app/               应用框架、会话和团队状态
  src/api/               同源客户端、错误与响应类型、按领域组织的 API
  src/features/          workbench、projects、delivery、runtime、team、admin 等
  dist/                  临时产物，不入库
backend/internal/controlplane/web/
  assets.go、assets/     迁移期间保留既有页面
  dist/                  同步自前端构建，仅生成文件，由 Go 嵌入
backend/Dockerfile.controlplane   保留文件位置，构建上下文改为仓库根目录
```

- Vue 3 单文件组件、TypeScript 严格模式、Vite 多入口、Vue Router 和 Pinia。Element Plus 仅按需引入表单、表格和对话框，沿用现有桌面布局与颜色；首次出现实际图表需求再加载 ECharts。组件必须在现有 CSP 下验证，不能为兼容组件放开全局内联脚本、`eval` 或第三方 CDN。
- `make frontend-dev` 仅用于本地热更新：Vite 绑定回环地址，代理 `/v1/`、`/healthz`、`/readyz` 到独立开发用 Go 端口。开发后端 `publicOrigin` 指向浏览器的 Vite 源；不修改试用实例、不放开 CORS、不伪造 Origin。过渡期旧页和旧资源也代理给 Go，跨框架切页整页导航。
- `make frontend-build` 按锁文件执行 `npm ci`、类型检查、测试与生产构建。只在成功后将完整产物替换到 Go 包内的 `dist/`，校验入口、路由清单与引用资源齐全，拒绝残留旧文件、源码映射、密钥及未预期文件。固定 Node、npm、Go 工具链版本，记录首次兼容组合。禁止构建产物提交 Git。
- `make controlplane-build/test/race/run` 等现有入口需在干净工作树自动准备嵌入资源。直接运行 Go 命令前在手册标明前置步骤；缺包直接失败，不以空页面或占位资源通过构建。核对开发 Compose、演练脚本、`go test` 的直接调用及旧测试对 `web/assets` 的读取。
- 发布构建目标 `docker build -f backend/Dockerfile.controlplane -t rock-server:0.2.0 .`。Node 阶段仅复制前端清单与源码，Go 阶段按现有模块路径复制并从 Node 阶段取产物，最终沿用非 root、只读文件系统和 CA。同步调整 `Dockerfile.controlplane-dev` 和 Compose 的 context。根 `.dockerignore` 使用允许列表，排除 `.local`、`.git`、`.env*`、业务 CI 草稿、宿主 `dist`、`node_modules` 和测试凭证；不能只依赖 `backend/.dockerignore`。

## 路由与安全约束

以 [Go Web 注册](../../backend/internal/controlplane/web/assets.go)、[现有导航](../../backend/internal/controlplane/web/assets/navigation.js)、[HTTP 路由](../../backend/internal/controlplane/httpapi/router.go) 为第一版清单。用一张构建期路由表声明精确路径、入口、允许的查询参数、页面归属和菜单权限；生成 Go 可读清单和 Vue 路由，构建时拒绝重复、保留路径冲突及无入口的页面。权限元数据只控制显示，授权仍由服务端执行。

| 请求 | Go 行为 | 验收重点 |
| --- | --- | --- |
| `/`、`/login`、`/register` | 独立身份页，禁止加载工作区框架 | 邮箱登录、注册、退出、失效会话；不出现工作台导航 |
| 已登记的控制台路径 | 按归属返回新版或旧版 HTML，`Cache-Control: no-store` | 直接打开、刷新、历史前进后退、查询串及历史发布版本不变 |
| `/assets/` 下带内容哈希的文件 | 仅服务构建清单内的文件，正确 MIME，长期缓存 `immutable` | 更新后旧标签页丢失分块，提示刷新一次；不得自动重发写请求 |
| 旧脚本与样式 | 仅过渡期间按旧白名单提供，旧资源不套用永久缓存 | 无目录枚举，不覆盖 API；最后一条旧路由迁走后删除 |
| `/v1/*`、健康探针 | 继续由原 Gin handler 处理 | 不修改响应契约；不存在的 API、页面和资源返回 404，禁止全局 SPA 回退 |

沿用 `nosniff`、`no-referrer`、`frame-ancestors 'none'` 和按配置收窄的 Sandbox `form-action`。HTML 入口不缓存。Go 统一限制请求体不超过原代理的 4 MiB，保留各接口更严格的限制；测试超限、分块请求和 413。保留服务端读写超时，检查长查询与日志。登录限流目前依据连接对端；直连和 Ingress 分别验证，不直接信任浏览器提交的转发头。若代理聚合影响限流，单独设计受信代理范围，不能默认信任所有来源。

### 用户与团队

1. 同源 `rock_session` 继续由服务端设置，保留 HttpOnly、SameSite、HTTPS Secure 和 `X-Rock-CSRF` 校验。仅配置 `publicOrigin` 时额外校验固定来源。通用客户端区分 401、403、409 和网络结果未知。写命令按现有接口要求附 `Idempotency-Key`，响应中保留 `request_id` 和 `operation_id`；超时先查记录，无自动重提交。
2. 先取 `/v1/me` 和 `/v1/me/teams`。仅在有效成员内恢复路径指定团队或 `sessionStorage` 的 `rock.current-team.<userID>`；过期或越权深链提示无权，不把原资源 ID 带入另一个团队。无选择显示“尚未选择”。只存团队偏好，不落盘会话、凭证、日志和审批内容。
3. 路径团队与 `X-Active-Team-Id` 同源生成。切团队或注销时取消旧请求、轮询，清空缓存和未提交弹窗；按会话与团队代次拒绝迟到响应。团队管理员、开发人员、发布负责人、只读成员沿用现有权限组合；平台管理员不自动拥有发布审批权。

### 迁移方式

新旧页面在同一镜像按**完整路由**交接，不在同一 DOM 同时挂载两套路由和状态。旧 `navigation.js` 对已迁移路径放行完整导航，自己的 `popstate` 和搜索也遵守清单；Vue 仅接管已迁移路径。共享浏览器会话与团队偏好，不跨页共享 JS 全局对象。每批均可通过恢复上一个已验证镜像连同清单回滚。

R2-04 以 [routes.json](../../frontend/src/routes.json) 为入口清单。团队管理下的 `/team/environments` 是部署环境，`/environments` 仍是开发镜像。运行环境 `/runtime`、部署连接 `/team/deployments` 和发布管理 `/releases` 暂留原实现。环境写操作在浏览器内防重复点击；审批授权另有服务端幂等键校验。环境增删改结果未知时先刷新列表核对，不声称服务端保证只执行一次。

首批迁登录、注册、框架和工作台，再迁团队环境管理作为写入样板。v0.2.0 允许其余页面保留原实现，不能缺少入口。后续依次迁工程与 CI、制品、应用与发布、运行与观测、团队与平台管理、个人设置及可选开发页；先完成相应浏览器回归再移除旧页面和资源。迁移不增加业务能力，也不重新启动 D6 至 D8。

## Helm 设计

Chart 的版本和 `appVersion` 随 v0.2.0 一起发布，不覆盖旧包。去除 `nginx` 依赖、对应锁文件和内置子包；无需 `global.security.allowInsecureImages`。保留单副本 `Recreate`、安全上下文、探针、资源限制、迁移与初始化 Hook 顺序及超时。此项本身不需要改动 schema 52，不改变生产执行限制。

```yaml
# 新安装的目标值示例，非 v0.1.0 参数
publicOrigin: ""              # 留空不限制固定平台地址
image:
  repository: rock-server
  tag: ""                     # 缺省取 appVersion
  digest: ""                  # 指定摘要时不得另填 tag
service:
  port: 80                   # ClusterIP，targetPort 固定为 http (8090)
ingress:
  enabled: false
  className: ""
  host: ""
  tlsSecretName: ""
  annotations: {}
compatibility:
  legacyApi: false           # v0.1.x 原地升级必须为 true
existingSecret: rock-secret
verificationPolicyConfigMap: ""
migrations: {enabled: true}
bootstrap: {enabled: false, existingSecret: rock-bootstrap}
directDeployments: false
runtimeObserver: false
runtimeLogs: false
```

- 更新 `values.schema.json`：禁止遗留 `nginx`、无效端口、错误布尔值和标签摘要冲突。保留已有的 `imagePullSecrets`、资源、账号、验证策略、遥测和运行开关，不随重置误关或误开。服务账号不自动扩大权限。
- Ingress 只支持根路径 `/`、`Prefix` 和单一 HTTPS 主机，后端引用实际 Service 名和端口。启用时必填 host、现存 TLS Secret 名；若设置 `publicOrigin` 则必须同源。证书管理、访问策略和 Ingress Controller 归集群。外部已有网关时保留 `ingress.enabled=false`。不创建 NodePort。
- [平台地址](../../charts/rock/README.md#访问)默认留空，Rock 写请求不按 Host 或转发头推断地址。非空时要求唯一且完全匹配的 Origin；显式 HTTP 地址限定回环和可信内网 RFC1918 IPv4。未配置地址也要求 `X-Rock-CSRF: 1` 并拒绝明确的跨源 Fetch Metadata。Headlamp 代理和 Sandbox 域名隔离另行校验。
- `compatibility.legacyApi=true` 时保留原 `rock.apiName` 算法（含数字开头 release）、旧 Deployment 名、Service 名和 `component: api` selector，`service.port` 必须显式为 `8090`。新装使用同样的前缀规则和 `-server` 后缀，selector 为 `component: server`。版本标签永不进入 selector。不得在同一 release 的后续升级中切换两种模式。

### 从 v0.1.0 升级

| 旧配置或调用方 | 处理 |
| --- | --- |
| `nginx.image.*`、`nginx.serverBlock`、旧子 Chart 的全局镜像开关 | 删除。自定义代理规则先逐条迁到外部网关或 Go，未确认等价时拒绝升级 |
| `nginx.ingress.enabled/hostname/ingressClassName/extraTls` | 映射为 `ingress.enabled/host/className/tlsSecretName`。多主机、多证书、重写或非根路径须先交给外部网关；不默默丢弃 |
| 自管网关、NetworkPolicy、探针、脚本、端口转发指向 `rock-nginx:80` | 切换到 `rock-api:8090`，同步校验入口来源和 Pod 策略；仅改转发目标，不改变用户访问地址 |
| `rock-controlplane` 镜像和 v0.1.0 摘要 | 替换为新 `rock-server` 镜像及其实际目标仓库摘要。API 和两个 Job 同一摘要，不沿用旧标签或授权 |
| 已有数据库、凭证和初始管理员 | 读取旧版本**生效值**，即使用户未覆盖默认值也显式带入 `existingSecret`（原默认 `rock-config`）。保持 DSN、密钥环、服务账号及业务开关；`bootstrap.enabled=false`。不创建、替换或删除数据库、PVC 和外部 Secret |

1. **预检**：仅在授权隔离命名空间演练。记录当前 release、revision、镜像、用户 values、Service、Ingress、策略、连接来源及未结动作，备份数据库和密钥并验证可恢复。新旧值显式映射，使用 `--reset-values -f <迁移后的完整配置>`，禁止 `--reuse-values`。保留旧 Chart 与镜像。迁移工具发现未知自定义项须列出并停止，输出不得含明文凭证。
2. **防重入**：升级前读取当前 release 清单并与渲染结果比对，禁止替换主 Deployment 身份、selector 或引入第二个常驻控制器。模板在联机升级时也校验已存在资源的归属和模式，不能确认时失败。离线渲染仅验证结构，不能替代此步骤。禁止用 `--force` 解决冲突。
3. **切流**：在旧服务仍运行时先验证直连 API、页面、请求大小与登录。外部入口先切至原 API Service 并复测。若原 Ingress 由子 Chart 持有，优先沿用实际对象名并在同一 Helm release 内更新后端；不能安全接管时先安排维护窗口和明确的切换、回退方案，禁止同 host/path 双重认领。暂停写入，待在途任务可核对后执行升级；单副本重建有短暂停机，不承诺零中断。
4. **复核与恢复**：等待 readiness、验证登录、历史发布、团队和未结操作，确认旧 NGINX 工作负载和 Service 已移除。失败先停止写入，确认旧程序兼容数据库后回滚到原 revision，恢复原网关、策略和转发，检查旧 NGINX、访问域名、会话和执行次数；不兼容时禁止直接降级，隔离恢复备份。Helm 回滚不会逆转 SQL 或外部系统写入。

## 实施和放行

工作项依赖以 [任务表](backlog.json) 为准。R2 是工程阶段，不是一次业务发布快照。先固定 v0.1.0 行为，再分别推进前端与 Helm。无需等所有页面重写才简化部署。

| 任务 | 施工位置与关键检查 |
| --- | --- |
| R2-01 基线 | 对照 `web/assets.go`、`navigation.js`、Go 测试与 `dev/controlplane/check-*.cjs`，冻结路由、响应头、跨页查询、旧 values 和资源身份样本。通过原代理和直连各跑一次。测试从真实服务器取资源，不把某个固定脚本名当作产品契约 |
| R2-02 构建 | `frontend/`、Go Web 包、Makefile、两个 Dockerfile、根构建忽略规则和 Compose。无缓存干净构建；缺入口、旧产物和意外文件负例。最终镜像离线提供本地资源，无 Node 依赖 |
| R2-03 Helm | Chart、根请求体限制、升级预检与 `dev/k3s/drill-helm.sh`。用现有 Web 先测去代理，保留旧版演练入口。检查默认、新旧升级模式、数字开头发布名、自定义镜像、开启 TLS、无效值拒绝和选择器一致性 |
| R2-04 页面 | 迁移身份页、桌面框架、工作台及团队环境增删改查。按[桌面基线](web-design.md)对比截图，验证四角色、团队切换乱序、CSRF、会话失效、跨新旧路由历史导航、表单失败和重复点击 |
| R2-05 候选验收 | 同一候选摘要和 Chart 在临时 K3s 完成新装、v0.1.0 带数据升级、故障注入及回滚。验证端口转发和 TLS 两条路径，复跑 [R1 浏览器交付](productization.md)，核对未重复执行、保留旧账号与密钥、无多余 Pod。同步安装手册、镜像清单和发布说明。不得就地试验用户常驻实例 |

R2-05 仅是候选验收，不自动发布、不替代 R1-03 的备份恢复验收或 D5-04 的业务评审。后续页面按独立批次另排任务，未迁完不得删除旧版实现。
