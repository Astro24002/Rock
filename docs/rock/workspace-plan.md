# D7 开发空间与预览施工设计

适用 REQ-08、REQ-09、REQ-12，继承 [Workspace 生命周期](../superpowers/specs/2026-10-28-workspace-lifecycle-design.md) 和 [控制面架构](architecture.md)。Docker 已实现完整的创建、暂停、恢复、回收。Kubernetes 作为新增执行后端，使用平台管理的开发资源，与团队业务部署目标分离。

运行时统一使用 Sandbox 术语。Workspace 保存项目、用户、分支、持久卷与生命周期状态，Sandbox 是实际执行代码的隔离计算实例。code-server、SSH 服务和可选 AI 工具运行在 Sandbox 内，不独立定义 Workspace 的生命周期。暂停保留持久数据，恢复允许重新创建 Sandbox；更换 Web IDE 需使用符合环境契约的镜像版本。参见 [ADR-08](architecture.md#决策记录)。现有 API 和数据模型继续使用 `workspace` 命名。

## D7-01 实施顺序

1. 持久存储。平台预配置专用 namespace 和 StorageClass，使用不可变 Workspace UUID 派生 PVC 名称。PVC 记录 team、project、owner 和 workspace UUID 的归属标签，使用 ReadWriteOnce 文件系统卷。重试先核对归属、存储规格和已记录的 PVC UID。创建冲突读回核对，禁止覆盖或认领同名外部资源。Pending 与 Bound 分别记录，卷绑定可以依赖首次 Pod 调度。
2. 计算资源。采用确定名称的单实例 Pod，挂载原 PVC 到 `/workspace`。使用可信准备镜像检出固定 Commit，用户镜像负责启动开发服务；固定摘要、数值 UID/GID、资源限制、关闭 ServiceAccount Token 自动挂载、禁止特权和宿主机挂载。就绪需核实代码、卷、IDE、SSH。持久文件和 IDE 状态都写入卷。
3. 生命周期及执行路由。在创建时固定后端、目标和 PVC UID，重试和后续动作使用已记录的归属。暂停删除计算 Pod，保留 PVC；恢复用原 PVC 启动 Pod，禁止重检出或重置已有工作目录；回收删除属于该 Workspace 的计算、服务和网络入口，保留 PVC。删除计算资源使用 Kubernetes UID 前置条件。Worker 沿用现有 Outbox、租约和执行锁，停止与失联不会宣告成功。
4. 运行隔离。默认仅允许指定 Gateway/Worker 访问 IDE 与 SSH，按 Workspace 建立网络边界；明确 Git、DNS、依赖服务访问策略，验证同 namespace 其他用户无法直接访问 IDE、SSH 或 Kubernetes API。基于真实 CNI 与存储供应器验证。

实现位于 `backend/internal/controlplane/workspaceruntime`，复用 `credential.KubeConfig.Client()` 的 TLS、CA 与超时控制。用替身 HTTP API 验证重复分配、冲突、创建与删除响应丢失及 UID 检查。Worker 依据持久化后端路由已有空间，只有新空间采用平台默认后端。真实集群验证完成前，Kubernetes 后端用于授权隔离环境试验。

第一批存储与运行身份检查见 [实施记录](evidence/workspace-storage-local.md)。后续计算资源、网络隔离、生命周期、Worker 路由、持续观测与 Web IDE 地址解析见 [D7 本地实施记录](evidence/workspace-kubernetes-local.md)。

## Kubernetes 运行配置

开发空间使用独立 namespace，预置 StorageClass、CNI 网络策略以及下面的默认拒绝策略。平台管理员负责保护 Pod、Service 和 Kubernetes API 地址范围，禁止额外策略扩大开发空间的访问范围。Worker 与 Gateway 位于独立控制命名空间，Pod 带 `rock.dev/workspace-access: "true"` 标签，并可连接开发 Pod IP。开发 Pod 使用非 root 数字 UID:GID、关闭 ServiceAccount Token 自动挂载、限制 CPU 和内存、丢弃 Linux capabilities。初始化容器使用管理员可信镜像和原卷下的 `data` 目录，主容器只挂载此目录。恢复使用只读初始化检查验证原 Git 标记。

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: rock-workspace-default-deny
  namespace: rock-development
spec:
  podSelector: {}
  policyTypes: [Ingress, Egress]
```

Worker 使用绑定在开发 namespace 的独立 Role，允许 `persistentvolumeclaims` 的 `get/create`、`pods` 和 `secrets` 的 `get/create/delete`、`networkpolicies` 的 `get/create/delete`、公钥 `configmaps` 的 `get/create/update/delete`，不允许 `pods/exec`。Gateway 仅需要 PVC、Pod、NetworkPolicy、ConfigMap 的 `get` 权限，不读取 Secret。PVC 由平台另行管理保留和释放策略。真实集群上须验证 CNI、StorageClass、fsGroup、准入默认值及不跨空间访问。本机 K3s 已接通，见 [K3s 开发配置](../../dev/k3s/README.md)。

配置文件示例（地址和镜像摘要仅为占位，部署前替换为真实参数）：

```json
{
  "namespace": "rock-development",
  "storage_class": "workspace-storage",
  "size_gi": 10,
  "preparation_image": "registry.example.org/git-helper@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "network": {
    "access_namespace": "rock-system",
    "dns_namespace": "kube-system",
    "dns_labels": {"k8s-app": "kube-dns"},
    "https_cidrs": ["192.0.2.10/32"],
    "pod_cidrs": ["10.20.0.0/16"],
    "protected_cidrs": ["10.96.0.0/12", "192.0.2.20/32"]
  }
}
```

通过 `ROCK_WORKSPACE_KUBERNETES_CONFIG_FILE` 或 Worker 参数 `--kubernetes-runtime-config` 指定 JSON。Worker 默认 `--workspace-backend docker`，隔离验收可显式使用 `--workspace-backend kubernetes`；同一队列的 Worker 使用一致的运行时配置。API 和 Gateway 使用相同 JSON 文件、原有独立 IDE origin 配置，Gateway 连接实时核验的 Pod IP。Kubernetes API 地址、CA 和轮换 Token 沿用 `ROCK_K8S_API_URL`、`ROCK_K8S_CA_FILE`、`ROCK_K8S_TOKEN_FILE`，集群内部默认使用 ServiceAccount 文件。Docker 环境检查与镜像构建仍由原 Docker 适配器处理。

## D7-02 与 D7-03

D7-02 复用已存在的短期票据、独立 IDE origin、SSH 指纹和访问代次。Web IDE 的 Kubernetes 路由已接入，使用 Pod UID、PVC UID、NetworkPolicy UID、实时 Pod IP 与配置的 Pod CIDR 检查；代理连接建立后再次核验，WebSocket 延续定期撤权。私有 Git 使用可信准备 Pod 与短期用途 Secret，在用户 Pod 创建前删除；镜像拉取凭证使用独立的 imagePullSecret，暂停/回收后删除，恢复时重新校验授权。凭证路径通过替身测试，真实私有服务联调仍待验证。运行中的镜像拉取 Secret 不随凭证撤权自动删除，暂不作为强制撤权保证。Sandbox SSH 公钥同步已通过真实 K3s 和 Rock 网关测试：使用归属明确的只读 ConfigMap 投影，无 pods/exec 权限，Gateway 检查 Pod 地址、资源 UID、主机密钥记录和访问代次。真实 Web IDE HTTP 转发已通过，完整浏览器编辑与 AI 模型设置仍待实施；带 AI 绑定的请求明确失败。Docker 已有路径继续可用。详见 [Sandbox SSH 验证记录](evidence/sandbox-ssh-k3s.md)。

D7-03 独立于开发空间，从已验证制品创建临时应用运行组合。先定义租约、源 Commit、完整制品快照、独立配置、创建与回收事务及访问范围，再复用非生产部署机制。创建、更新、到期和分支删除均通过可重试操作核验资源 UID。业务数据隔离策略由应用配置提供，经隔离环境验证后开放入口。

正式验收使用授权隔离集群，检查不同用户同分支、持久化、撤权、故障重试以及 Docker 兼容。当前阶段进度见 [任务表](backlog.json)。
