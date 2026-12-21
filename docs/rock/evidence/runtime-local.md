# D4 运行观测本地验证 · 2026-12-18

仅为开发证据，不是集群验收或放行记录。真实 Kubernetes API 在本次执行环境无法路由，未向集群下发任务，未开启生产执行。

| 编号 | 已验证 | 未覆盖 |
| --- | --- | --- |
| D4-01 | 本地 HTTPS Kubernetes 替身与 Go 测试覆盖实例归属、滚动混合摘要、少副本、漂移及不能证明摘要一致时不判健康。MariaDB 验证失联、恢复、乱序、过期与历史部署结论不变。 | 真实 API、集群权限、凭证分离和大规模调度。 |
| D4-02 | 运行列表、环境筛选、详情与实例；伪造或替换 UID 被拒，日志行数和敏感行过滤、无权限入口隐藏及换实例清空。 | 真实集群的撤权竞态、日志权限与完整的审计演练。 |
| D4-03 | 从团队异常到应用环境，时间线进入发布和历史快照。相同健康下实例更换生成事件，相同采样不重复生成；过期保留最后成功时间，跨团队或跨绑定不可取回。 | 时间线只查近期记录；历史事件不是连续采样，迁移 44 前的事件没有快照。未接外部监控。 |

## 复核

- `GOMAXPROCS=4 make controlplane-test controlplane-race controlplane-build` 通过。
- 临时空 MariaDB 11.4 迁移至 44、44 空表回退及重升通过。仅在独立空库设置 `ROCK_ARTIFACT_TEST_DSN`，从 backend 运行 `go test -race ./internal/controlplane/persistence -run '^Test(ArtifactRegistration|VerificationMariaDB)$' -count=1` 通过；有数据时 44 回退保护拒绝删除快照。临时库已回收。
- Playwright 执行 `node dev/controlplane/check-runtime.cjs` 与 `node dev/controlplane/check-artifacts.cjs` 通过（模拟 API）。本地实际 API + MariaDB 完成登录、选团队、进入 /runtime 及刷新空环境检查。
- Helm lint、渲染两项独立开关及打包通过。默认不开启采样、日志或部署执行。权限与启用条件见[运行说明](../operations.md#运行数据)。
