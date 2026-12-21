# Workspace SSH 公钥连接

在现有 API、Worker 和 Web IDE Gateway 上增加 SSH 终端连接。Gateway 同时监听 HTTP 和 SSH；只有 Worker 挂载 Docker socket。使用标准 OpenSSH ProxyJump：客户端分别向跳板和 Workspace 证明持有自己的私钥，平台只保存用户公钥。

## 公钥管理

| 接口 | 行为 |
| --- | --- |
| GET /v1/me/ssh-keys | 列出当前用户的公钥及撤销记录 |
| POST /v1/me/ssh-keys | 登记 `name` 和 `public_key` |
| POST /v1/me/ssh-keys/:key_id/revoke | 以空 JSON 对象撤销自己的有效公钥 |

这些接口使用正常身份认证，不依赖团队选择，不要求管理员身份。写入要求 Idempotency-Key，使用同事务 Operation / Outbox；Operation 的目标用户必须是调用者本人，scope=platform 表示用户级记录不归属某个 Team，不授予平台管理员权限。管理员也不能通过此接口撤销其他用户的公钥。

接受单个 Ed25519、ECDSA 或至少 3072 位 RSA 公钥，去掉注释后规范化，保存 SHA-256 指纹。拒绝私钥、证书、多个公钥和 authorized_keys 选项。指纹全局唯一，撤销记录保留并继续占用指纹；撤销后使用新密钥，不把旧审计记录重新激活。

## 环境镜像约定

开发环境版本增加可选 `ssh_user`，为空表示不接入用户 SSH。已有版本和直接镜像引用保持原行为，仅做服务探测，不会被标记为可 SSH 登录。启用版本需要同时满足：

- `ssh_user` 为镜像中实际存在的 Unix 用户；`ssh_port` 指向镜像内 sshd。
- sshd 读取 `/workspace/.git/rock-environment/ssh/authorized_keys`，该文件由配置的 `run_user` 写入。
- 镜像将实际 SSH 主机公钥保存到 `/workspace/.git/rock-environment/ssh/host_key.pub`；对应私钥只留在 Workspace 持久卷中。
- 禁用密码认证、agent 转发和 TCP 转发，保留终端与命令执行能力。

`dev/workspace-code-server` 已满足此约定，SSH 用户为 coder、端口为 2222。密钥文件位于 `.git` 中，不成为正常仓库提交内容。Worker 用非 root 运行用户原子替换 authorized_keys；每条公钥带 `restrict,pty`，不注入任何用户私钥。

2026-12-20 Kubernetes Sandbox 扩展：Worker 在专属开发 namespace 创建归属于同一 PVC UID 的公钥 ConfigMap，记录 ConfigMap UID；用户 Sandbox 只读挂载 `/run/rock-ssh`，镜像使用 `ROCK_SSH_AUTHORIZED_KEYS_FILE` 指定公钥入口。code-server 镜像使用 root 所有的 `AuthorizedKeysCommand=/bin/cat ...`，以实际 SSH 用户读取只读投影，保留 StrictModes，避免 kubelet fsGroup 目录权限导致认证失败。Docker 镜像仍沿用持久卷中的 authorized_keys 文件。Worker 不获得 pods/exec 权限；增删公钥使用 ConfigMap resourceVersion 并发约束，暂停/回收等待 Pod 消失后按 UID 删除 ConfigMap，恢复创建空配置。Kubelet 投影有传播延迟，已登记公钥可能需要等待后重试；撤权以网关实时核验为准，不等待投影更新。自定义 Kubernetes 镜像需要支持这一环境契约。

## 同步与连接

Worker 每 10 秒检查 ready Workspace，使用与生命周期相同的独占执行锁，同步 Owner 和当前有效 Team admin 的有效公钥。其他 developer、viewer、被撤销/过期的成员关系和停用用户不进入文件。复核容器归属、固定实例和镜像，读取实际主机公钥，将已安装的公钥指纹和主机公钥记录到 runtime。保存使用版本与 ready 状态条件，不能覆盖同时受理的暂停、回收或备注更新；失败稍后重试，不影响其他 Workspace 的同步。

Owner 或有效 Team admin 调用 `GET /v1/teams/:team_id/projects/:project_id/workspaces/:workspace_id/ssh-connection` 获取连接命令、SSH 配置和 known_hosts 内容。至少需要一个属于调用者本人、已同步的有效公钥。页面提供配置下载和两个主机指纹。新登记公钥通常在下一次同步后可连接；验证台可重新查询 Workspace。

配置使用独立的 `~/.ssh/rock_config` 和 `~/.ssh/rock_known_hosts`，命令为 `ssh -F ~/.ssh/rock_config rock-<workspace-id>`。默认 IdentityFile 为 `~/.ssh/id_ed25519`，使用其他私钥路径时修改配置中的两个 IdentityFile。配置强制 `StrictHostKeyChecking yes`、`IdentitiesOnly yes` 和 `ForwardAgent no`，不采用跳过主机校验的连接方式。

## 网关权限

SSH 跳板用户名为 Workspace UUID。网关通过实际签名公钥的指纹查出用户，复核用户有效、Team 有效、当前成员关系与 Owner/admin 访问权、Workspace ready、网关 namespace、固定实例和已同步公钥。平台角色不隐式授予开发文件访问权。

网关只接受指向此 Workspace 固定容器名及 SSH 端口的 direct-tcpip channel；拒绝跳板 shell、exec、其他主机/端口、远程端口监听和 agent 转发。私钥仍由客户端用于内层 Workspace SSH 认证，网关不代理用户签名，也不保存用户私钥。

Kubernetes Sandbox 保留稳定的逻辑目标名和 SSH 端口，网关从 API 读取真实 Pod IP 并核对 Pod、PVC、NetworkPolicy、ConfigMap UID、网络范围和挂载，拨号后再次核验相同身份与地址才开放转发。Worker 在已核验的 Sandbox SSH 服务上完成主机公钥握手观察，不提供任何用户私钥；恢复时要求持久主机密钥保持一致。网关定期复核真实地址、Host Key 记录和访问代次，变化时断开。

每条连接最长 30 分钟，每 10 秒复核公钥、用户、成员关系、实例与访问代次；撤销或数据库读取失败时断开。暂停/回收立即改变平台访问状态并轮换代次，恢复同一实例也不能复活旧连接。SSH 使用登记公钥独立认证，不传递控制台 JWT。

## 配置与迁移

API 和 Gateway 共享公开配置：

```text
ROCK_WORKSPACE_SSH_PUBLIC_ADDRESS=ssh.example.com:2223
ROCK_WORKSPACE_SSH_HOST_PUBLIC_KEY_FILE=/config/ssh_gateway_key.pub
```

Gateway 额外读取 `ROCK_WORKSPACE_SSH_HOST_KEY_FILE`，通过 `-ssh-address` 指定监听地址（默认 :2223）。私钥必须持久化，公开配置必须匹配实际密钥。API 不挂载此私钥，Worker 也不需要它。正式部署还需配置现有 Workspace namespace、隔离网络及 Web IDE 公开地址。

本地启动 `make controlplane-dev-worker-up`，SSH 监听 127.0.0.1:2223，可通过 ROCK_DEV_SSH_PORT 修改。开发初始化保留既有身份、数据库和 SSH 主机密钥；目录 0700，主机私钥 0640，仅通过当前宿主用户组给非 root Gateway 只读访问。SSH 网关重建后主机指纹不变。

迁移 10 增加 user_ssh_keys、开发环境版本 ssh_user 和新的 Operation / Outbox 类型约束。不改写旧镜像版本。回滚适用于尚无新增 SSH Operation / Outbox 的数据库，不应为回滚删除审计记录。

## 验证

Go 测试覆盖个人权限、幂等和审计、公钥解析、受限转发、实际 SSH 签名认证、公钥/成员关系/访问代次/暂停撤销后的连接断开。实现使用 [Go SSH 库](https://pkg.go.dev/golang.org/x/crypto/ssh)，依赖版本固定在兼容项目 Go 版本的 v0.54.0。

`dev/controlplane/check-workspace-ide.cjs` 的 ROCK_IDE_TEST_SSH=1 模式使用独立 MariaDB schema、真实 code-server、OpenSSH 和 Playwright，验证迁移、页面登记与撤销、配置下载、严格主机校验、错误私钥拒绝、受限跳板、终端与文件共享、成员关系撤销以及暂停恢复。临时测试私钥和独立资源在结束时清理，不在正常开发数据库中登记测试用户公钥或项目。
