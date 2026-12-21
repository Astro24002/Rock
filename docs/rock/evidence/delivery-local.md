# 发布与环境本地测试

2026-12-17。以下结果用于后续复核，实际 Argo 验收仍见 [D1-05](D1-05.md)。

## D2-02、D2-03

- `TestReleaseSelection` 覆盖 R1 两个组件、R2 只替换后端、缺项、重复项、过期和跨团队来源。`TestProjectCIConfigurationRunPermissionsAndLease` 覆盖从 CI 终态到来源、验证、版本冻结、模板变更和撤权。
- 在独立 MariaDB 11.4 空库迁移至 40 后，按 [D1-05](D1-05.md) 的方式连续运行 `TestArtifactRegistration` 和 `TestVerificationMariaDB`，加 `-race -count=1`。两个不同请求并发创建首版，仅一个成功。归档前后的完整快照一致。迁移 39 拒绝对已存在版本执行降级。
- `dev/controlplane/check-artifacts.cjs` 使用真实静态页面和模拟 API，选择已验证来源生成两版，比较组件变化，再切回 R1，检查原镜像未受影响。真实隔离 API 在无可用制品时禁用生成按钮。

## D3-01、D3-02

- `TestBindingOwnershipAndConfigVersions` 使用受信测试证书提供 Kubernetes HTTPS 替身。只允许读取两个命名空间，覆盖团队隔离、权限、保护级别、目标别名、命名空间重建、重放、旧配置拒绝、历史保留与脱敏。
- MariaDB 测试同时从 C1 保存配置，仅一个请求写入 C2。绑定后的目标无法删除或迁移命名空间。只读预演校验目标、版本、代次和证据时效。迁移 40 空表回退及重新升级通过，非空回退在首个保护检查处拒绝，保留一条绑定、两个配置和两条资源认领记录。临时容器已清理。
- Playwright 模拟 API 通过管理员筛选非生产环境、C1 到 C2、开发者只读、双组件预演和配置变更后清空结果。真实隔离 API 返回无目标状态。命名空间身份读取之外没有执行集群操作。
- `make controlplane-test`、`make controlplane-race`、`make controlplane-build` 通过。真实工作流、集群资源差异和滚动部署尚未验收。

## D3-02 受理及 D3-03、D3-04 执行与展示

- MariaDB 11.4 临时库空库升级 41、回退一版、重放通过。`TestVerificationMariaDB` 并发两次受理同代次，得到一次成功和一次冲突。只有一条部署、一条事件和一条 Outbox。过期计划拒绝。已有数据降级在保护检查处停止，原部署及事件保留。隔离预览旧库已升级，临时数据库已清理。
- `TestProjectCIConfigurationRunPermissionsAndLease` 追加开发者越权、管理员同键重试、重新领取后旧租约失效和结果未确认时冻结配置。`TestInspectBoundResources` 覆盖新增、无变化、字段变更、归属冲突、无权限、普通代理 404、命名空间重建以及敏感值不被带出。
- `TestDirectReconcile` 在 HTTPS 替身上执行两个组件四个资源的创建，首个请求响应丢失后核对结果、四次写入、等待副本、就绪收敛。无法确认时停止，失效租约和 Digest 不可用时不写。更新检查 JSON Patch 的 UID 和版本前置条件，尚未在真实集群执行更新。
- Playwright 模拟 API 显示组件级差异，关闭开关时不展示确认按钮。启用模拟开关后提交，首次响应断开，同键重试后能展开不确定事件。预览实例禁用真实写入。Chart lint 与开关渲染通过。
- 待验证：隔离集群 R1 到 R2 滚动部署和回读，真实镜像拉取、权限及准入，部分失败与恢复。当前状态仅基于 Deployment 副本，不能替代 D4 对实际运行镜像的观测。见[直接部署](../operations.md#直接部署)。
