# D6-02 / D6-04 本地复核

2026-12-20，Codex。对应 REQ-02、REQ-06、REQ-07、REQ-10、REQ-12。本记录不代替授权环境验收。操作步骤见[手册](../operations.md#d6-接入与观测)。

## D6-02 镜像与移交

- `TestExternalImageManifest`、`TestHandover`、`TestHandoverGuards`、`TestDiscoveryHTTP`：本机 TLS 镜像仓库及只读 Kubernetes 替身。摘要不符、仓库重定向、无权、自批、过期、计划篡改、控制器、UID 或元数据变化、途中撤权和已有认领均拒绝。备份可按原团队、关联和 UID 解密，不能跨团队打开。审批后不得解绑或另建同名 Direct 认领。
- `make controlplane-delivery-drill`：一次性 MariaDB 11.4，空库升级及回退，已有 Direct 部署记录从 51 回退至 50 再升级，恢复后行摘要一致。`TestHandoverMariaDB` 在认领后注入审批失败，再用同键并发重试四次，最终只有一个认领；有审计或移交记录时分别拒绝丢表降级。演练库已自动销毁。
- `node dev/controlplane/check-discovery.cjs`：模拟管理员申请、他人复核、过期、错误响应、团队切换。只登记控制权，不会写入真实集群。移交未覆盖 GitOps、受保护环境、反向移交或部署执行。原管理方停止写入及集群侧授权需独立确认。

## D6-04 应用观测

- `TestTelemetryBindingTopology`、`TestJaegerDirectCalls`、`TestJaegerFailClosed`、`TestJaegerLimits`：绑定代次、资源归属、声明依赖、直接父子采样、跨范围拒绝、缺失及截断。Jaeger 使用 HTTP 替身，没有连接真实采集系统。
- `node dev/controlplane/check-telemetry.cjs`、`node dev/controlplane/check-runtime.cjs`：桌面模拟数据，验证组件下钻、统一搜索、无采样、故障降级、日志授权、团队切换及既有运行详情。未将模拟数据写入预览团队。

## 回归与边界

- `make controlplane-test controlplane-build`、`make controlplane-race`（独立重跑通过）、`go vet ./internal/controlplane/... ./cmd/controlplane`（backend 下）、Helm lint 及 Jaeger 地址渲染通过。预览库备份后迁移至 51，`dirty=0`，API `/readyz` 返回 ready。
- `kubectl get --raw=/version --request-timeout=4s` 仍无路由。后续在授权隔离环境核对原写入方退出、集群准入、真实仓库及采集端标签，复核同一时间窗的调用和权限隔离。生产不放行；移交后不得通过删表或删除关联回退。
