# R8-01 工程来源和构建输入契约：本地验证

2026-12-28，开发分支 `feature/v0.6-source-ci`。以下仅为本地验证，R5-12 平台管理验收已通过，不替代 R8-01 验收。范围见[设计](../r8-source-ci.md#r8-01-输入契约)。

- `make controlplane-test controlplane-build`：Git 旧项目保持默认来源；上传来源不接受 Git 参数。快照与多方案按值绑定，校验版本、批次、完整提交、两类摘要、重复及团队和工程隔离。无效输入不产生可投递子集。
- `bash dev/controlplane/drill-source-ci.sh`：临时 MariaDB 11.4 空库迁移至 69，模拟一个 Git 工程、一次成功 CI、一次运行中 CI 和一条制品来源。通过逻辑备份恢复至第二个空实例，恢复前后只读盘点一致；副本能按原项目、Run 和 Commit 查询，跨团队来源查询为空。在途数为 1，按切换规则不允许接管。
- 未对业务数据库执行写入，未迁移至新 Schema。仅验证 Schema 69 兼容读取，不代表未来版本升级已验收。旧 Argo、项目验证和公开请求写入行为未切换。压缩包导入、方案入库、预检和集群构建属于后续任务。

## K3s 开发环境回归

- `go -C backend test -race ./internal/controlplane/projectci ./internal/controlplane/httpapi ./internal/controlplane/persistence` 通过。
- `rock-dev` 的 Helm Release `rock` 升级至 `0.6.0-dev.1`（revision 56），构建提交 `5043472`，运行镜像摘要 `sha256:758e46a529c08d62c4a70f09cb53be75dddcc4b695415139962c897d94437152`。检查时服务和数据库均就绪，重启次数均为 0。
- `dev.k3s.environments.deploy.smoke` 通过健康、就绪、13 个页面、49 个静态资源和 5 个匿名请求返回 401 的检查。仅覆盖开发部署，不代表登录后业务交付通过；未更改 `rock-rc`，不替代 R5-12 公开候选包验收。
