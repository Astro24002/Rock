# D6-05 受控重启与扩缩容本地复核

2026-12-20，Codex，REQ-06、REQ-12。操作入口和权限见[运行详情维护](../operations.md#运行详情维护)，请求格式见[接口契约](../contracts.md#d6-接入移交与观测)。

## 双工程演练

`make controlplane-delivery-drill` 使用一次性 MariaDB 11.4 和本机 HTTPS 集群替身。两工程共用一个绑定，每次同代次并发提交只有一次成功受理。部署列表可读取维护类型及原副本数，完整快照只在详情返回。

| 代次 | 动作 | 结果 | 集群替身累计写入 |
| --- | --- | --- | --- |
| 5 | 从失败更新恢复至 R1/C4 | 成功，作为维护基线 | 9 |
| 6 | 重启两个组件，首次写入后中断 | 成功，R1/C4 不变，实例 UID 更新，恢复后无重复写入 | 11 |
| 6 后 | 分别替换资源 UID、部署标记、模板标记，模拟 HPA 接管 | 全部拒绝预演 | 11 |
| 7 | 每个组件从 1 副本扩到 2 副本 | 成功，R1/C5，两个组件均就绪，镜像不变 | 13 |

扩容后可继续预演重启，原模板标记仍生效。恢复到第 6 代的预演读回 1 副本，不重复重启。第二个空库恢复后复核了 7 份快照、日志拒绝、制品来源和队列终态，数据摘要一致。本项沿用迁移 51，无新增表。回退前关闭执行开关、核对未结操作并备份，旧执行器不得消费含维护动作的计划。

## 防护和页面

- `TestMaintenanceRoutes`、`TestDeliveryPreflightBeforeRemote` 覆盖专用路由、幂等键、执行开关、环境权限和 HPA 冲突。`TestMaintenanceWorkerReinspection` 等覆盖状态变化、就绪等待、写响应丢失和已执行动作核对。`TestMaintenanceHPAFailsClosed`、`TestReplicaAuthorityBeforePreviewAndWrite`、`TestDirectReplicaPatchScope` 覆盖 HPA 授权和完整性、预演后接管及普通更新的补丁范围。
- `node dev/controlplane/check-runtime.cjs` 使用桌面模拟数据，检查预演差异、禁用执行、操作原因、超时、同键重试、跨团队切换、历史详情和刷新后的操作标签。`node dev/controlplane/check-navigation.cjs` 在本地预览服务验证登录和 21 条路由。模拟部署未写入预览团队。
- `make controlplane-test controlplane-build`、`make controlplane-race` 和 backend 下的 `go vet ./internal/controlplane/... ./cmd/controlplane` 通过。

## 正式验收待办

`kubectl get --raw=/version --request-timeout=4s` 返回无路由，未执行真实集群写入。待授权隔离集群验证 RBAC、HPA 与外部控制器互斥、滚动期间服务可用性及真实扩容和缩容。HPA 列表查询和补丁之间仍需准入与权限控制。首次创建前的快照没有集群分配的 UID，首次维护依赖归属和部署标记，预演后再用实时 UID 和资源版本限制写入。生产执行保持关闭。
