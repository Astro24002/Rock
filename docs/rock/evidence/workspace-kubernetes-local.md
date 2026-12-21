# D7-01 / D7-02 Kubernetes Workspace 本地实施记录

2026-12-20，Codex，REQ-08、REQ-12。[运行配置与施工设计](../workspace-plan.md)。D7-01 的 Pod、存储、网络和执行路由已完成本地验证；D7-02 的 Web IDE 代理已实现并完成本地测试，SSH 身份、私有凭证与 AI 适配仍在实施。

## 实现范围

- [计算与生命周期](../../../backend/internal/controlplane/workspaceruntime/kubernetes.go) 实现 `Provider` 与 `LifecycleProvider`，在现有 Worker 租约内执行。先提交并登记 PVC 和 NetworkPolicy UID，再创建 Pod。暂停/回收使用 Pod UID 删除前置条件，等待确认消失；恢复重新启动 Pod 并复用原卷中的代码目录。工作空间记录保留卷身份，回收计算资源时保留卷。
- [Pod 规格](../../../backend/internal/controlplane/workspaceruntime/kubernetes_pod.go) 采用固定摘要、独立可信 Git 初始化镜像、非 root 数字 UID/GID、资源限制、默认关闭 ServiceAccount Token、丢弃 capabilities。恢复初始化只读检查 Git Commit 标记。持久卷中的 `data` 子目录作为 IDE 工作目录。
- [网络规则](../../../backend/internal/controlplane/workspaceruntime/kubernetes_network.go) 验证 namespace 默认拒绝策略，创建按空间身份选择的入站及出站策略。限制 Gateway/Worker 入口、DNS、明确的 HTTPS CIDR，并拒绝与 Pod、Service、API 等受保护地址重叠的外部范围。暂停保留策略，回收先终止 Pod 再删除策略。实际 CNI 执行情况待实测。
- [运行时路由](../../../backend/internal/controlplane/workspaceruntime/router.go) 按已登记后端分配既有记录，默认新记录仍走 Docker。Worker 支持独立 Kubernetes 配置文件及投影凭证轮换，健康观测只检查已有资源。Runtime 保存新增 NetworkPolicy UID，沿用 JSON 数据列并在事务内防止身份被改写。
- [IDE 地址解析](../../../backend/internal/controlplane/workspaceruntime/kubernetes_access.go) 核对 Pod UID、PVC、网络策略与允许的 Pod CIDR；[网关](../../../backend/internal/controlplane/workspaceaccess/gateway.go) 对 Kubernetes 目标禁用连接池复用，拨号后再次核对地址及会话代次，已有 WebSocket 定期复查。沿用现有邮箱登录、独立 origin 与短期票据。

## 本地测试

| 验证 | 结果 |
| --- | --- |
| `TestKubernetesWorkerPauseResumeRecycle` | 实际 Worker 对 TLS Kubernetes API 替身完成生命周期。只有一个 PVC、一个策略，启动两个不同 UID 的 Pod；恢复检查原卷标记，回收保留 PVC。 |
| `TestKubernetesRetryAfterAmbiguousPodMutations`、`TestKubernetesRejectsForeignPodAndReplacementBeforeDelete`、`TestKubernetesStopsBeforeCreatingPodWhenObservationFails` | 创建/删除响应丢失后重试可收敛；外部 Pod 替换和 UID 前置条件冲突拒绝；租约失效后不继续创建。 |
| `TestKubernetesNetworkFailureBlocksPodCreation`、`TestKubernetesResumeRejectsNetworkPolicyDrift` | 拒绝未授权、地址重叠、缺少或放宽隔离基线，以及已登记的策略丢失、被替换或规则变更。 |
| `TestRuntimeRouterPreservesBackend`、`TestLoadKubernetesOptionsStrict`、`TestKubernetesHealthObservationDoesNotRepairNetwork` | 默认后端切换不会重派已有记录；严格配置解析；策略漂移后只读观测标记未知，不自动写回。 |
| `TestKubernetesAccessChecksLivePodIdentity`、`TestKubernetesWorkspaceGatewayRevalidatesAddressAfterDial` | 真实 Kubernetes API 替身检查实例已替换、地址超界；代理通过本地 TCP 测试证明拨号后地址变化时无请求内容发往上游。 |
| `make controlplane-test`、`make controlplane-race`、`make controlplane-build` | 通过。未启用真实 Docker 镜像端到端用例。 |
| 本地预览 API 与 `dev/controlplane/check-navigation.cjs` | `/readyz` 正常，21 条页面路由、不同宽度的导航、邮箱登录和团队上下文回归通过。新增 Workspace 状态与配置失败提示已进入预览。 |

## 待继续和验收边界

- 实际 Kubernetes `/version` 只读检查仍返回无路由。未验证真实 Pod、PVC 文件与插件保留、CNI 流量隔离、节点调度和真实 code-server 登录。本地 Worker/HTTP 替身记录不是上述生产环境证据。
- 当前 Kubernetes 创建支持公开 HTTPS 仓库和无需仓库凭证的镜像；私有 Git/Registry、SSH 公钥/主机密钥同步及可选 AI 绑定进入 D7-02 后续施工。已终止的 Pod 会明确报错，自动替换终止 Pod 的恢复路径仍需补齐。
- 按 [运行配置](../workspace-plan.md#kubernetes-运行配置) 在隔离环境验证默认拒绝、网络策略实际生效、ServiceAccount 资源授权、持久卷挂载与实际镜像，随后跑真实 IDE/SSH 联调。未将 Kubernetes 后端配置到当前本地预览或生产环境。
