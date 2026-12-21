# 服务凭据加密存储

日期：2026-10-30。状态：凭据管理、项目私有 Git 准备与私有开发环境镜像拉取已实现。

## 范围

Rock 提供 Git HTTPS、镜像仓库和模型 API Key 三类凭据的登记、元数据查询和撤销。Web 验证台提供相同操作。登记不访问远端服务，不验证账号权限，不表示已经连通；页面使用“已保存”状态。

项目私有 Git 准备已增加显式授权绑定与 Worker 内部租约消费接口，详见[私有 Git 设计](2026-10-30-private-git-workspace-design.md)。Registry 凭据可绑定团队开发环境版本，并可单独授权镜像构建发布，由 Worker 通过 Docker Engine 认证拉取及推送私有镜像；新版本保留输出凭据绑定，详见[私有 Registry 设计](2026-10-30-private-registry-design.md)。秘密值不交给 Gateway、Workspace 镜像、镜像构建脚本或 AI 工具。模型供应商运行时消费仍待实现。不存在 HTTP 明文查询、导出或通用解密接口。

## 数据与权限

Credential 保存 UUID、Team、Owner、稳定名称、用途、HTTPS Endpoint、可选用户名、状态、创建/撤销时间、加密 Key ID 和密文。名称在 `(team_id, owner_user_id, name)` 内唯一，撤销后仍占用原名称；替换凭据使用新名称。创建者取当前身份，不接受 body 指定 Owner。

| 操作 | 权限 |
| --- | --- |
| 查询元数据 | active User + 有效 Team 成员；developer/viewer 只看自己，Team admin 可看本 Team 全部 |
| 登记 | Team developer/admin，或显式平台作用域的有效 platform admin；Owner 始终为调用者 |
| 撤销 | Team developer 撤销自己；Team admin 或显式平台作用域的 platform admin 可撤销目标 Team 内的凭据 |
| 明文读取 | 无 HTTP 接口，无隐式团队共享使用权 |

平台角色不自动产生 Team 成员资格，因此单凭平台角色不能查询 Team 凭据列表。写命令在事务中复核用户、团队、成员关系及对应管理权限。所有读取都只选择元数据列，不从数据库取密文。

用途为 `git_https` / `registry` 时，Endpoint 只能是 HTTPS origin，必须有用户名；`model_api_key` 允许 HTTPS base path，用户名必须为空。拒绝 URL 用户信息、query、fragment、非 HTTPS、非法端口和路径。秘密值为 1–16384 字节，禁止控制字符及首尾空白。HTTP 登记 body 上限为 32768 字节，拒绝未知字段及额外 JSON 文档。

## 加密与密钥

API 启动读取 `ROCK_CREDENTIAL_KEYRING_FILE`。路径必须为绝对路径，文件须为普通文件、最多 16KB，权限不允许组写/执行或其他用户访问；建议使用 0600 或 0640。JSON 结构如下，值为占位符，不能直接部署：

```json
{
  "active_key_id": "key-2026-10",
  "keys": {"key-2026-10": "<base64 encoded random 32-byte encryption key>"},
  "idempotency_key": "<base64 encoded independent random 32-byte HMAC key>"
}
```

新密文使用 AES-256-GCM，Go 标准库生成随机 nonce 并前置到密文。关联数据绑定域标识、Credential UUID、Team、Owner、名称、用途、Endpoint、用户名；替换任一字段不能通过认证。密钥只保存在独立 keyring，不进入数据库、响应或镜像。Key ID 不包含密钥材料。

密钥轮换通过增加新键并切换 `active_key_id`，同步并重启 API 和 Worker 后生效。保留旧键直到依赖它的所有密文及所需备份完成迁移/退役。当前支持用旧键解密、新键加密；不提供批量重加密、在线轮换或 KMS 集成。keyring 最多保存 16 个加密键。

幂等校验使用独立、稳定的 32 字节 HMAC-SHA256 键，对调用者、规范化登记元数据和秘密值生成承诺值。Operation 只保存元数据和承诺值，不保存秘密明文、普通无密钥秘密摘要或密文。切换 AES 键不改变幂等身份；不能随 AES 键一起替换 `idempotency_key`。

必须独立保管 keyring，并与数据库备份对应。丢失原键无法恢复旧秘密值；不得通过生成新键假装恢复。keyring 不写 Git，仅挂载给 API 和受信任的 Worker，不挂载给 Gateway 或开发容器。未配置路径时，API 其他功能照常运行，登记返回 `503 CREDENTIALS_UNAVAILABLE`，元数据查询和撤销仍可用；配置了无效文件则拒绝启动。

## 命令与审计

```text
GET  /v1/teams/:team_id/credentials
POST /v1/teams/:team_id/credentials
POST /v1/teams/:team_id/credentials/:credential_id/revoke
```

读取使用匹配的 `X-Active-Team-Id`。写入沿用现有命令作用域与 `Idempotency-Key`，成功仅返回 Operation UUID。命令类型为 `credential.register` / `credential.revoke`，事件为 `credential.registered` / `credential.revoked`，聚合为 `credential`。

登记 body 字段为 `name`、`kind`、`endpoint`、`username`、`secret`。同一幂等键、相同输入返回原 Operation；更换秘密值或其他输入返回 `409 OPERATION_IDEMPOTENCY_CONFLICT`。另一个命令使用同 Owner 的已有名称返回 `409 CREDENTIAL_NAME_EXISTS`。无权访问、不存在或已撤销的目标统一返回 `404 CREDENTIAL_NOT_FOUND`。撤销 body 为 `{}`。

登记在同一事务创建 Operation、密文记录及 Outbox。撤销在同一事务清空密文和 Key ID、写撤销时间、完成 Operation 与 Outbox。保留元数据及审计。重放原登记命令不会重建密文或恢复已撤销状态。

平台撤销只删除当前数据库行中的秘密材料，不撤销供应商端令牌，也不擦除既有数据库备份、事务日志或已经交付的值。私有 Git 的后续消费会拒绝已撤销凭据；已发出的认证及已准备的代码不能收回。

## Web 与本地开发

服务凭据表单使用密码输入，可切换显示本次输入。提交、切换团队/身份和离开页面时清空秘密输入；保存后不回显。请求历史只保留元数据和响应，不保存请求体，秘密值不写入 sessionStorage / localStorage。服务端稳定错误不包含输入值；响应使用 `Cache-Control: no-store`。

`make controlplane-dev-init` 首次创建 `.local/controlplane-dev/credential-keyring.json`（0640，位于 0700 目录）。API 以非 root 用户和显式宿主组读取只读挂载。初始化在 compose.env 中记录已创建标记；后续 keyring 丢失时拒绝重新生成，要求恢复原文件。首次升级旧本地开发状态时才创建新 keyring，不改变原数据库身份和口令。

迁移 `000013_credentials` 新建独立表，扩展 Operation / Outbox 类型约束。回滚只适用于尚无凭据及对应审计记录的数据库；不要为了回滚删除历史审计。

## 验证

Go 测试覆盖随机加密、密文篡改、跨资源替换、旧键读取及轮换、稳定幂等承诺、文件权限、事务权限、元数据隔离、撤销清除、重放以及 HTTP 严格输入。

`dev/controlplane/check-credentials.cjs` 使用真实 MariaDB 独立 schema 和 API 镜像，验证迁移 1–16 与 13/14/15/16 回滚/重放、读取密文并认证解密、角色/团队隔离、幂等冲突、审计和日志无测试秘密值、无密钥时只读/撤销、API 重启，以及 Playwright 桌面/手机登记和撤销。截图写入忽略的本地状态目录，测试结束删除自己的 API 容器及数据库。

项目仓库凭据引用、固定 Commit 私有 Git 准备、私有 Registry 拉取/推送及个人模型供应商与工具适配已经实现，详见[模型运行时设计](2026-10-30-model-provider-runtime-design.md)。过期策略、使用审计和外部密钥管理独立推进。
