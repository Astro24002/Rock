# D7-01 / D7-02 2026-12-20 本机 K3s 开发验证

开发机 `g11` 上的 K3s `v1.37.4+k3s1` 已连接，使用 `https://127.0.0.1:6443`、真实 CA 与专用 ServiceAccount。创建 `rock-dev-system`、`rock-dev-workspaces`、`rock-dev-delivery`。真实存储使用 `local-path`（WaitForFirstConsumer）；节点 Pod CIDR 为 `10.42.0.0/24`，Service CIDR 为 `10.43.0.0/16`。旧远程连接的无路由证据不再阻塞本机开发。连接脚本、权限与运行方法见 [K3s 开发配置](../../../dev/k3s/README.md)。

| 实测项目 | 结果 |
| --- | --- |
| Worker 和 Reader RBAC | Worker 可在开发空间创建 Pod、PVC、Secret；Reader 可读取默认拒绝策略、不可读取 Secret 或创建 Pod；Worker 不可向 default 创建 Pod。 |
| 真正的 Workspace 生命周期 | 公开 HTTPS Git 固定 Commit 检出成功，镜像从回环 Registry 以摘要拉取，Pod/PVC 真实创建。暂停后恢复获得新的 Pod UID，PVC UID 不变。读取持久目录确认启动记录有两行，HEAD 保持固定 Commit。 |
| 网络隔离 | 具有访问标签的控制端 Pod 可读 HTTP 健康端点；无标签控制端 Pod 和同开发命名空间的其他 Pod 被阻断。Workspace 发往 Kubernetes Service API 的请求被拒绝。 |
| 真实 code-server | 首次启动成功，恢复时发现 fsGroup 放宽 SSH 私钥权限导致 sshd 启动失败。设置 `fsGroupChangePolicy: OnRootMismatch`，启动脚本重新设置私钥权限为 0600，重新发布固定摘要镜像后创建、暂停、恢复、回收全部通过。 |
| 交付环境 | 独立 namespace、默认拒绝策略、读写身份以及权限正反例已验证。真实 Rock Direct 发布和 Argo 执行尚未运行。 |
| 私有凭证 | 本地 Go 测试验证 Git 帮助 Pod 与 Secret 清理、镜像凭证仅供拉取、暂停删除及恢复重新授权。尚未连接真实私有 Git 和 Registry 服务。 |

上述为单节点开发验证。仍需两个真实用户的网关登录、SSH 授权与撤权、私有服务、跨节点和生产准入策略验证。未切换当前 Web 预览的数据库或默认 Worker 后端，未开放真实发布或生产执行。
