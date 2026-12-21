# D7-01 Kubernetes Workspace 存储与归属阶段记录

2026-12-20，Codex，REQ-08、REQ-12。[施工设计](../workspace-plan.md)。本地通过第一批存储与运行身份检查，D7-01 仍在实施中。

## 已完成

- [Kubernetes PVC 分配](../../../backend/internal/controlplane/workspaceruntime/kubernetes_storage.go) 使用平台配置的 namespace、StorageClass 及容量，按 Workspace UUID 生成名称。记录团队、工程、用户和 Workspace 归属。每次读取核对身份、规格、卷 UID；已记录卷丢失或被替换时拒绝重新分配。创建冲突读回核对，创建结果丢失后重试复用已有 PVC。Pending 与 Bound 区分。
- Runtime 增加可选 `volume_uid`，沿用 JSON 存储，无需 SQL 迁移；运行结果写入受现有租约约束，并拒绝变更既有后端、归属 namespace 和已登记 PVC 身份。失败结果保留已分配身份。Docker 创建、暂停、恢复、回收先检查后端及 namespace。
- 用户已确认的桌面设计记录在 [Web 设计基线](../web-design.md)。上一轮浏览器验证覆盖常驻菜单、21 条路由、普通和宽表格布局、团队切换和登录。

## 验证结果

| 检查 | 结果 |
| --- | --- |
| `TestKubernetesVolumeCreateAndReuse` | TLS API 替身验证两个用户同分支独立 PVC、Pending、Bound、UID 固定及重复调用无额外创建。 |
| `TestKubernetesVolumeRejectsUnsafeChanges` | 拒绝卷缺失、替换、所有者或团队不符、错误存储规格、删除中、Pod 所有权、外部数据源、Lost、未授权及服务异常；无写入。 |
| `TestKubernetesVolumeConcurrentCreateAndRetry` | 创建冲突及服务异常后读回复用，只有一次创建。 |
| `TestDockerRejectsOtherRuntimeBeforeObservation`、`TestWorkspaceRuntimeKeepsAllocatedVolumeIdentity` | 拒绝跨后端和 namespace 操作，租约内修改固定卷身份被拒，失败后保留原身份。 |
| `make controlplane-test`、`make controlplane-build`、`make controlplane-race` | 通过。默认测试配置未启用真实 Docker 镜像端到端测试。 |
| `python3 docs/rock/plan.py`、文档链接、`git diff --check` | 通过。 |

## 后续施工

KubernetesStorage 已有独立真实 HTTP 适配及替身测试，接入 Worker、Pod 创建与暂停恢复、网络隔离、凭证准备、IDE/SSH Gateway 仍待实现。当前创建入口继续使用现有 Docker Worker。下一步按 [D7-01 实施顺序](../workspace-plan.md#d7-01-实施顺序) 接入计算资源并验证持久卷复用。真实 Kubernetes API 只读连通检查返回无路由，未执行真实集群写入，正式验收待授权环境恢复。
