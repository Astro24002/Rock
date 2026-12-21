# D6-01 / D6-03 本地验证

2026-12-20，REQ-06、REQ-07、REQ-10。工程验证：Codex。仅本地测试通过，正式验收依赖 D5-04。未签署放行结论。

## D6-01 已有应用只读接入

- [发现与关联测试](../../../backend/internal/controlplane/persistence/discovery_test.go)使用 HTTPS 替身校验 GET 路径、命名空间、响应类型和长度；验证跨团队、资源替换、重新授权、目标变化、原管理方识别、关联冲突、解绑和重放。没有生成发布或健康历史。[HTTP 测试](../../../backend/internal/controlplane/httpapi/discovery_test.go)覆盖管理员边界与显式只读确认。
- `node dev/controlplane/check-discovery.cjs`：桌面浏览器模拟选择目标、应用列表分页、关联、冲突、解绑和团队切换。预览服务实测无目标页面，未向团队写入样本。

## D6-03 观测与发布关联

- [查询适配](../../../backend/internal/controlplane/telemetry/)使用替身检查范围标签、5 种指标、无流量、连接中断、超时、截断、敏感行、告警去重。授权范围错误不返回数据。仅查询 Alertmanager 可见的快照。
- [绑定与审计](../../../backend/internal/controlplane/persistence/telemetry_test.go)覆盖跨团队、跨窗口进行中部署、权限变更、不可写审计和只读成员。`node dev/controlplane/check-telemetry.cjs` 模拟三个时间窗、来源降级、日志显式读取和跨团队清理。`node dev/controlplane/check-runtime.cjs` 验证运行详情链接和回滚、审批回归。

## 联合检查

- `make controlplane-test controlplane-build controlplane-race`、`go vet ./internal/controlplane/... ./cmd/controlplane`（后者在 backend 下）、`helm lint charts/rock` 通过。浏览器脚本使用 Playwright Chromium，非默认依赖位置设 `ROCK_PLAYWRIGHT_MODULE`。
- `make controlplane-delivery-drill` 在独立 MariaDB 11.4 完成空库升级到 50、空表回退到 48、再次升级、R1/R2 同窗查询、恢复库审计核对及两库摘要比对；随后在恢复库验证六次并发导入只生成一个关联、解绑保留回执、有日志审计时拒绝降级。临时数据库随脚本退出清理。
- `node dev/controlplane/check-navigation.cjs` 在备份后从 48 升级至 50 的本地预览实例验证登录、20 条路由、团队记忆、刷新和退出。未设置外部数据源；没有绑定时展示空状态。
- 本日 `kubectl get --raw=/version --request-timeout=4s` 返回无路由。需授权隔离目标、只读身份和带可信标签的外部数据源，复核无写入、断连、标签隔离与撤权；参考[接入说明](../operations.md#d6-接入与观测)。后续移交与拓扑进度见[本地记录](handover-local.md)。
