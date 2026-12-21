# D7-02 Sandbox SSH 与网关实测

2026-12-20，使用 [本机 K3s](k3s-local.md) 的 `rock-dev-workspaces`、独立测试数据库、固定摘要 code-server 镜像。Worker 写权限与网关只读权限分离，未改变当前 Web 预览的数据库、应用状态或默认运行后端。

| 验证 | 实测 |
| --- | --- |
| 资源归属 | 配置挂载 UID、PVC UID、Pod UID、NetworkPolicy UID、Pod CIDR 核验；测试拒绝替换的 ConfigMap，创建响应丢失后读取原资源并收敛。 |
| Worker RBAC | 允许更新 ConfigMap，Worker 对 `pods/exec` 的 get/create 均被拒绝，Reader 不可更新 ConfigMap。 |
| `TestK3sWorkspaceLifecycle`（真实 SSH 模式） | 247.89 秒通过。真实 SSH 公钥登录并执行命令；撤销后等待 kubelet 投影更新，旧公钥认证被拒；暂停恢复更换 Pod 与 ConfigMap UID，原 PVC、SSH 主机指纹不变，新公钥可登录，回收成功。 |
| `TestK3sSandboxGateways` | 98.58 秒通过。真实 Worker 从独立数据库办理 Sandbox 创建、读取当前有效公钥并同步；网关使用 Reader Token 经鉴权代理实际 code-server HTTP 健康入口，双层 SSH 签名验证后执行命令，撤销公钥后连接断开并拒绝新连接。 |
| 网关变更竞态 | `TestSSHGatewayRestrictsTargetAndDisconnectsOnRevocation` 使用真实 SSH 传输与数据库测试，覆盖 Docker、Kubernetes 地址变更、拨号后地址变化及撤权。 |
| 回归 | `go test ./...` 通过。 |

发现真实 kubelet 的 fsGroup 投影目录权限为 2777，直接设置 AuthorizedKeysFile 会被 OpenSSH StrictModes 拒绝。采用 root 所有的 `/bin/cat` 作为 AuthorizedKeysCommand，以 Sandbox 的 SSH 用户读取只读公钥投影；保留 StrictModes 和客户端主机指纹校验。新镜像固定摘要见 [K3s 开发配置](../../../dev/k3s/README.md)。

投影是最终一致性的，测试观察到新公钥或撤销可等候一个节点同步周期。平台网关的新连接和已有会话撤权独立于投影更新，已有会话按定期检查断开。Sandbox 镜像必须支持投影公钥契约；旧镜像需要发布新版本，不覆盖旧摘要。下一步验证真实私有 Git/Registry、浏览器编辑及 AI 模型配置。跨节点、真实团队多用户、安全生产配置仍需验收。
