# R8-02 PostgreSQL 与 MinIO 联合演练

2026-12-28 UTC，单节点 K3s，`local-path`，本地打包 `0.6.0-dev.2`、Schema 71。使用[复跑脚本](../../../dev/k3s/drill-storage.sh)和[临时用户与工程样本](../../../backend/internal/controlplane/persistence/storage_drill_test.go)。[运行前提](../../../dev/k3s/README.md#k3s-storage-drill)。未修改 `rock-dev` 和 `rock-rc`。

## 样本与边界

- `rock-server` 本地源码镜像，PostgreSQL 18.7 的 Linux amd64 镜像，MinIO 以 `RELEASE.2025-10-15T17-29-55Z` 对应源码 `9e49d5e7a648` 本地构建，仅用于演练。全部按本地仓库摘要安装，不是发布镜像。
- 随机命名空间、独立 Secret、`rbac.create=false`、无 Ingress；服务端仅允许同空间和 DNS 出站。MinIO 管理员离线建桶并授权，Rock 使用独立账号，只能对指定桶 `sources/v1/*` 执行 GetObject、PutObject。仅演练存储，不授予构建权限。
- Go 测试通过持久层写入一个合成 Git 快照，包含 `app/Dockerfile` 文件名样本，不执行文件内容。真实 HTTP 登录使用演练开发人员，带当前团队请求头读取快照清单和候选目录。不是远端 Git 拉取或真实 Workflow 执行。

## 结果

1. 全新安装内置 PostgreSQL 和 MinIO，通过 Helm 升级启用 S3。源码归档与清单写入成功；重复条件写入返回 `PreconditionFailed`，越界写入返回 `AccessDenied`。回读重新校验摘要并生成构建上下文。
2. 依次完成两个 StatefulSet 和 Rock Deployment 重建，确认两个 PVC UID 不变。重新登录后，快照 ID 与候选目录均未变化。
3. 将临时 Rock 缩容至零并等待退出，使用 `pg_dump -Fc` 和 `mc mirror` 同时段备份数据库及两个对象。卸载临时 Release，在同一隔离空间以 `databaseRestore=true`、`bootstrap.enabled=false` 安装新 Release。核实零副本、两个新 PVC 与原卷 UID 均不同。
4. 使用 `pg_restore --single-transaction` 恢复新库，将对象还原至新桶，复用演练密钥环并重建桶策略。启动恢复实例，原用户登录成功，原快照 `0b5ee8dd-7b81-4d0f-9c9b-5d66fa7c1010` 可读，候选目录仍为 `app`。已清理演练命名空间。

## Argo 与 MinIO 单独验证

2026-12-28，设置 `DRILL_ARGO=1` 再次运行。复用集群已有 CRD，临时部署命名空间级 Controller 和 executor 身份，不授予 Rock 提交权限。使用[演练 Workflow](../../../dev/k3s/r8-storage-workflow.yaml) 的显式 S3 输入输出，不配置默认制品库。CI 独立桶的专用账号可获取桶位置，仅允许读写 `runs/transfer/payload`，不复用快照账号。独立 NetworkPolicy 仅为演练 Workflow 的 Pod 放行 MinIO 端口。

`write` 步骤输出测试文件，`read` 步骤在另一个 Pod 读取并核对，Workflow `Succeeded`。外部通过 `mc cat` 核对内容成功，后续新卷恢复也通过。未修改 `rock-dev` 的 Argo 配置或 Rock 的内置构建流程；不是 `nano-app` 的真实构建。

## 开发副本单独验证

2026-12-28，运行[只读副本演练](../../../dev/k3s/drill-dev-copy.sh)。从 `rock-dev` 的 MariaDB 71 以只读一致性事务复制 84 张业务表、3,396 行至本机临时 PostgreSQL。临时 Pod 只读挂载源码 PVC，只取快照索引引用的清单和归档。用临时 MinIO 验证复制与回读，不在副本上启动控制器。

- `nano-app` 的 591 个文件、3,990,954 字节通过校验，按两个当前方案从 MinIO 生成构建上下文；未执行 Dockerfile。
- 两条成功集成记录均找到相同工程、Run、提交及制品摘要的来源记录。原密钥环可解密工程 Git 凭证，未向外部系统发送该凭证。
- 临时实例、数据和读取 Pod 已清理。未更改现网存储。此次仅是对当前小样本的迁移可行性验证，不覆盖密钥轮换、对象版本历史、跨节点灾备、并发写入、外部制品实时可用性或端到端发布。保留 MariaDB 默认值和原有存储配置。

## rock-dev 停写切换

2026-12-28，再次演练副本（84 张业务表、3,420 行，591 个源码文件、2 个构建上下文、4 条制品关联和凭证解密通过）。运行中的旧 Server 未通过跨引擎升级检查，符合预期。

排空任务、停止 Server 后，备份旧库与配置，使用应用账号将 84 张业务表、3,423 行导入独立 PostgreSQL 18 卷，逐表核对通过，Schema 71 clean。核对 6 次 CI（4 成功、2 失败）、4 条可用制品、2 份方案和 1 个快照。检查 MariaDB 备份压缩流与 PostgreSQL 备份目录（含迁移表共 85 张表），不是本次备份的完整恢复演练。

按 Chart 停写约束确认目标卷 UID，Helm `rock` 65 → 66；清除临时确认注解。`/readyz` 正常，PostgreSQL 可见 Server 连接，MariaDB 服务和 Pod 已停，`data-rock-mariadb-0` 保留。源码仍用原 PVC，MinIO 负责 CI 上下文中转。未操作 `rock-rc`。
