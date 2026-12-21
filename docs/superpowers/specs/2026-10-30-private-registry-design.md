# 私有开发环境镜像拉取与发布

日期：2026-10-30。状态：已实现。

## 授权与固定输入

开发环境版本在不可变 `Configuration` 中增加可选 `registry_credential_id`。登记团队自定义版本时，维护者只能显式绑定自己的 active Registry 凭据；Team admin 不能替其他成员授权。凭据必须属于该 Team，创建者仍为有效 developer/admin，HTTPS origin 必须匹配镜像 Registry。通过 Distribution reference 解析 Docker 镜像名称，统一默认 Docker Hub、`index.docker.io`、`registry-1.docker.io` 与默认 HTTPS 端口。

绑定表示允许团队通过此环境版本拉取镜像、检查镜像契约和构建衍生版本。Web 只列出本人且 origin 匹配的 Registry 凭据，选择后须显式确认授权。API 调用者通过传入 UUID 表达相同授权；不接受明文密码作为环境配置。平台预置版本不允许绑定团队凭据，避免跨团队传播授权。

版本登记沿用现有 POST 路径、Idempotency-Key、Operation 和 Outbox；凭据引用参与幂等身份，修改引用须登记新版本。Workspace 固定 `environment_version_id` 和镜像 digest，所选版本的凭据引用随不可变版本固定。项目默认版本修改不影响既有 Workspace。

登记示例（UUID 与 digest 均为占位符）：

```json
{
  "name": "private-v1",
  "image_reference": "registry.example.com/team/ide@sha256:<64 hex characters>",
  "registry_credential_id": "<my active Registry credential UUID>",
  "ssh_port": 2222,
  "ssh_user": "coder"
}
```

命令受理时复核凭据归属、状态、用途、仓库 origin 及创建者资格。选择环境版本、设置项目默认环境、创建 Workspace、申请镜像检查或衍生构建时也会检查引用可用性。不可用引用统一返回 `404 CREDENTIAL_NOT_FOUND`。

## Worker 与 Docker

只有可信 Worker 内部消费源可解密。Workspace 创建事件、环境检查事件和环境构建事件分别使用自己的当前 Outbox 租约；执行前在事务中锁定租约，重新读取持久化任务和不可变版本，复核执行者、Team、目录可见性以及凭据创建者当前权限。过期或错误租约不能消费；无密钥、撤销或创建者失去资格返回稳定错误 `REGISTRY_CREDENTIAL_UNAVAILABLE`。

私有镜像通过 Docker Engine `POST /images/create` 拉取。认证作为 URL-safe Base64 JSON 放入 `X-Registry-Auth`，仅通过本机 Unix socket 交给 Engine。秘密不进入 URL、命令参数、环境变量、容器 label、Docker config 文件、用户镜像、代码卷、Gateway、Operation、Outbox 或检查结果。解密字节和编码前缓冲区使用后清空；不提供 HTTP 解密接口。Engine 的认证错误与进度输出不透传，只记录稳定错误码。

即使镜像已缓存，私有消费也执行有认证的拉取。无凭据且含仓库路径的镜像执行匿名拉取，不能使用另一 Team 私有拉取留下的缓存绕过 Registry 权限。无路径的本地导入镜像可使用本地缓存；若其缓存含远端仓库 digest，则也要求匿名拉取。宿主机管理员预载镜像属于受信任的运维行为，用户容器不能访问 Docker socket。

TLS、CA 信任、Registry mirror 和网络由 Docker Engine 管理。平台不提供用户控制的跳过 TLS 验证选项。正式私有 Registry 需要在 Engine 配置可信证书，不能用开发用匿名 HTTP Registry 代替访问控制。测试仅在回环地址使用 Docker 开发端点规则，不修改宿主机 CA 或守护进程配置。

## 检查、构建与撤销

镜像契约检查和创建 Workspace 都使用同一拉取链路。凭据不交给检查镜像或 IDE。基于私有版本执行显式构建时，Worker 先认证拉取基础镜像，再运行不含凭据的独立构建容器。即使恢复已有构建候选，也重新验证基础镜像授权。

衍生镜像发布到管理员配置的输出 Registry。团队构建可显式传入 `publish_credential_id`，只能授权发起者自己在该 Team 的有效 Registry 凭据，且 origin 必须匹配输出仓库。发布授权同时允许团队通过生成的新版本拉取镜像；凭据应具备输出仓库所需的 push 和 pull 权限。输入版本的拉取凭据与输出发布凭据相互独立，不能自动继承来源授权。平台预置构建继续使用管理员配置的匿名输出，不接受团队凭据。

API 和 Worker 使用相同的 `ROCK_ENVIRONMENT_IMAGE_REGISTRY_PREFIX`，Worker 也支持 `-image-registry-prefix`。`GET /v1/teams/:team_id/development-environment-build-settings` 向有效成员提供非秘密的发布前缀，Web 据此筛选本人凭据。构建表记录受理时的 `registry_prefix` 和可选发布凭据 UUID；发布 UUID 参与幂等身份。相同请求重放复用已受理的目标。用户不能提交输出地址；运行时前缀与快照不同时使用 `ENVIRONMENT_BUILD_REGISTRY_CHANGED` 失败，须重新受理构建。没有快照的旧匿名构建继续兼容 Worker 配置。API 未配置前缀时，匿名 API 请求也沿用该兼容路径，不能保证目标快照；私有发布请求拒绝受理，Web 不开放构建提交。

Worker 领取、发布解密和完成入库时复核执行者及发布授权。只在实际推送前，通过当前构建租约解密输出凭据，认证仅进入 Docker Engine `POST /images/{repository}/push` 的 `X-Registry-Auth`，不进入构建容器。恢复缓存候选仍需重新授权推送；无凭据时明确发送空认证。密码错误或无推送权限使用 `ENVIRONMENT_BUILD_PUBLISH_FAILED`，不透传远端输出，不生成环境版本。已撤销引用使用 `REGISTRY_CREDENTIAL_UNAVAILABLE`。

新版本继承 IDE、SSH、启动命令、运行用户和工具声明，但 `registry_credential_id` 来自本次 `publish_credential_id`，未指定时为 null。完成事务校验输出为固定 digest 且位于快照前缀下；新版本可直接用于后续契约检查、Workspace 创建和下一次衍生构建。构建完成只表示发布成功，仍需独立检查运行契约。

构建请求示例：

```json
{
  "source_version_id": "<visible immutable version UUID>",
  "name": "private-derived-v1",
  "script": "printf ready > /opt/rock-build-marker",
  "publish_credential_id": "<my active output Registry credential UUID>"
}
```

撤销会清除数据库密文，阻止之后的消费，包括已经受理但尚未取凭据的事件。已经发给 Engine 的认证不能收回；已拉取镜像、已运行容器和已经发布的衍生镜像不会自动删除。现有 Workspace 暂停与恢复复用原实例，不拉取镜像，保留工作文件。更换凭据需登记新版本并创建新空间。

## 迁移与验证

迁移 `000015_environment_registry_credentials` 增加可空引用、索引和外键，旧版本保持无绑定。down 只允许无绑定记录时执行；数据库 CHECK 防止回滚静默丢弃现有授权。

迁移 `000016_environment_publish_credentials` 为构建记录增加可空发布凭据引用与输出前缀快照、外键和 CHECK。旧记录默认无发布凭据、空快照。down 拒绝任何已有发布授权记录，以及带目标快照的未完成匿名构建；先处理引用与在途工作，不能静默降级为匿名发布。

Go 测试覆盖 Docker 名称规范化、origin/端口/用途匹配、Owner 授权、Team 隔离、幂等引用、目标快照、撤销、成员资格变化、无密钥、拉取与发布租约、构建输出绑定独立发布凭据、配置变化拒绝发布、认证仅进入 Engine header、错误输出脱敏与匿名缓存绕过拒绝。

`dev/controlplane/check-private-registry.cjs` 使用真实 MariaDB 独立 schema、HTTPS Basic Registry、Docker Worker 和 Playwright。验证迁移 1–16、15/16 down/up、已有拉取/发布绑定拒绝回滚、Web 显式授权及 origin 筛选、正确认证与固定 digest、真实 IDE/SSH 契约、错误密码和匿名缓存访问拒绝。来源和输出仓库使用不同密码，验证私有基础镜像构建、认证推送、结果绑定输出凭据、错误密码和匿名发布不生成版本、通过输出镜像启动真实 Web IDE、拉取与发布排队撤销、暂停恢复保留文件、日志与审计无秘密值，以及桌面/手机无横向溢出。结束回收测试自身容器、网络、卷、镜像引用及数据库，不向常规开发库写示例记录。

使用已有本地 IDE/SSH 镜像执行：

```bash
ROCK_REGISTRY_TEST_IMAGE='your-local-ide@sha256:<digest>' \
ROCK_PLAYWRIGHT_MODULE='/absolute/path/to/playwright' \
  node dev/controlplane/check-private-registry.cjs
```

实现依据：[Docker Engine API v1.45](https://docs.docker.com/reference/api/engine/version/v1.45/)、[Distribution reference](https://pkg.go.dev/github.com/distribution/reference)。
