# Rock 自维护基础组件 Chart 约定

适用于 [MinIO](../../charts/rock/charts/minio/README.md) 和 [PostgreSQL](../../charts/rock/charts/postgresql/README.md) 两个本地子 Chart。参考 Bitnami 的 values 组织方式，不复制其初始化脚本或镜像专有环境变量。

| 约定 | 规则 |
| --- | --- |
| 包结构 | `charts/rock/charts/<component>/` 保存源码。父包用 `condition: <component>.enabled` 和空 repository 引用本地子包，更新 `Chart.lock`。独立版本化 Chart 与 appVersion，由父包锁定组合。 |
| 参数 | 用 `## @section` 分组、`## @param` 说明每项。`values.schema.json` 检查类型、枚举和范围；跨组件约束由父 Chart 校验。未实现或不能安全关闭的能力不提供空开关。 |
| 镜像 | `image.registry/repository/digest/pullPolicy/pullSecrets`。摘要优先，内置基础组件要求不可变摘要，拒绝 `latest`。不使用 Bitnami 镜像私有路径和入口。 |
| 身份 | `auth.existingSecret` 只传引用。区分基础组件管理员与业务账号，不向服务、构建器或发布器下发管理员凭证。 |
| 数据 | `persistence.size/storageClass/existingClaim`；已有卷优先，不与其他服务共用。文档说明保留、扩容、备份和恢复。单实例不承诺 HA。 |
| 运行 | `service.ports.<name>`、`resources`；默认集群内访问，固定非 root、最小权限和健康探针。选择器只使用稳定标签，不含版本。 |
| 模板 | 命名模板统一 `rock.<component>.*`，用 `_helpers.tpl` 复用名称、选择器、标签。子 Chart 可独立渲染；父包组装客户端配置、网络策略和互斥检查。 |
| 发布 | 同时检查默认安装、外部服务、内置实例、预置卷、Secret 隔离、无效参数和离线打包；再于 K3s 验证首次启动、重启、升级与恢复。 |

旧 MariaDB 子 Chart 在数据迁移完成前保持原有接口。PostgreSQL 新子包必须先通过 MariaDB 数据导入、事务及锁行为、现有用户登录和原快照读取验证，再更改默认值。
