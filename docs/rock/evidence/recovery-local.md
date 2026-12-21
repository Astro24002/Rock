# D5-03 发布管理与历史恢复本地验证 · 2026-12-18

范围：非生产 Direct 部署。未进行真实集群写入，不代表生产放行。

- MariaDB 11.4 临时空库迁移 47，回退并重升。按 [D4 数据库步骤](runtime-local.md#复核)在隔离库运行 `TestArtifactRegistration` 和 `TestVerificationMariaDB`（`-race -count=1`）。覆盖跨团队隔离、列表不带快照、C2 三副本成功后 C3 六副本失败、不可逆时阻断、可逆时追加 C4 三副本及新部署、旧代次重复提交被拒、原历史保留。有恢复数据时执行降级 SQL 被 `recovery_guard` 拒绝。此处模拟部署终态，验证同一 Release 的配置恢复，不是跨镜像真实演练。
- `make controlplane-test controlplane-build controlplane-race` 通过。Playwright `dev/controlplane/check-artifacts.cjs` 验证首发必填、迁移声明和重试。`dev/controlplane/check-runtime.cjs` 用模拟 API 验证工作台、筛选、R2/R1 摘要和资源差异、只预演、模拟断网后以原键提交及运行详情跳转。
- 8090 本地服务升级到 47，真实会话登录、选择团队、刷新、工作台、发布列表和运行页面可用；测试团队无真实部署。没有向预览库填充模拟发布。
- 待验收：Kubernetes `/version` 只读重试仍无路由。需隔离集群和真实制品完成多组件部分失败、旧凭证或镜像不可用、R1 → R2 → 恢复、实例摘要核验与备份恢复。迁移可逆性依赖人工核实；不支持自动恢复业务数据库、业务密钥或跨应用定义版本恢复。
