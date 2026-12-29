# R8 Dockerfile CI / MinIO 开发验收

2026-12-28 UTC，本机 K3s `rock-dev`，Helm `rock` 修订版 65。开发镜像摘要 `sha256:7be911386210f2dea5e6b0db57935441a034d50652fb6e0c0c4e0eadda0d6c2b`。保留 MariaDB、Schema 71、Git 快照 PVC 及已安装的 Argo Workflows；增加内置 MinIO、独立私有桶 `rock-ci` 和 `ciStorage`。这不是新装验收或版本发布。

## 真实结果

在 `TestDevQueueDockerfile` 明确指定授权团队、成员、工程、方案 ID 与版本、快照 ID 和预期目标，调用 `RunProjectCI` 两次验证同一幂等键只返回一个 Run。两个方案分别提交，不是批量 API。输入均为 `nano-app` 的 `dev` 提交 `d892538f`，同一快照，推送到已授权的 Harbor 项目。

| 方案 | 压缩上下文 | 仓库与标签 | 清单 SHA-256 |
| --- | ---: | --- | --- |
| `app-server` v1 | 116 KiB | `nano-app-server:rock-d892538f-f1ddc5c9` | `73e6df489a586543917fcac57011dc76b335aa926c764e7736fc9a70a98bed03` |
| `push-server` v1 | 62 KiB | `nano-push-server:rock-d892538f-7efea867` | `fff03dbb6f7533d5e746f06d9c5c9926ac430b4ba839ef604a9479b953f04af1` |

两个 Workflow 的 `fetch-context` 均退出 0，build 和 publish 成功。核对 `project_ci_runs` 为 `succeeded`、摘要与 Workflow 输出一致；Harbor 回读后 `artifact_origins` 为 `available`，`platform_registry_images` 对应仓库已同步两个新标签。没有手工改库、提交 Git 或更新 `adcp-dev` Deployment。未重复通过浏览器触发。

前两次 `app-server` Run `292efd5f`、`0a772e5c` 的构建成功但发布失败，记录保留。第二次日志定位为 HEAD 307。仅对 CI 本地镜像归档推送的目标仓库 blob 探测，将临时重定向视为不能复用该层，向原仓库重新上传；不访问 Location，不改变 manifest 防覆盖、来源仓库 COPY 或摘要校验。代价是可能重复上传已有层。

## 传输边界

- [Chart 配置](../../../charts/rock/README.md)：临时桶账号仅允许 `runs/v1/*` 读、写、删除，配置 1 天过期兜底。受信初始化容器独占下载地址，构建主容器不挂载该 Secret。工作流结束后确认桶为空、任务 Secret 及临时镜像输出 PVC 均已回收。
- `TestLocalCITransfer` 经本机回环代理接入真实 MinIO：两个 6 MiB 对象重复创建可复用，原地址 GET 200、改为另一对象路径返回 403。`kubectl port-forward` 在大对象条件写冲突时连接被重置，改用本机 TCP 转发到 MinIO Pod 复测通过。测试对象已删除。
- `go test ./...`、`go vet ./...`（backend）、Helm lint 与 `dev/k3s/check-chart.py` 通过。覆盖签名时点、过期拒绝、冲突内容、重定向、错误摘要、隔离挂载和标签防覆盖。
- 待验收：运行中取消、控制面掉线及并发重放、真实过期与孤儿对象回收。仍只开放可信工程，不作为不可信租户隔离证明。

## PostgreSQL 批量运行

2026-12-28 UTC，[停写切换 PostgreSQL 18](R8-storage-k3s.md) 后，`rock-dev` 修订版 67，`TestDevQueueDockerfile` 显式指定 `DRILL_BATCH=true`、同一成员和两个 v1 方案。复用前述 `dev` 提交和快照，批次 `5d84c6ea-6592-4122-aa71-42b359801b39`。

| 方案 | Run 前缀 | Harbor 标签 | Argo 输出 SHA-256 |
| --- | --- | --- | --- |
| app-server | `d2fcbba9` | `rock-d892538f-d2fcbba9` | `5a4f8165900e2616d6b24b1a87997399c7e166c6e47855b7da525c9380179264` |
| push-server | `446c31cc` | `rock-d892538f-446c31cc` | `1394a67fd5fc1183ff94c6eb7a4e075fb7bf2ae5fe770eb409fb9a462b426f0a` |

- 在命令层模拟第二项仓库版本不匹配，确认首项未入库；使用原预检内容重复提交两次，返回同一操作 ID。运行总数从 6 变为 8。两条 Workflow 的 build、publish 均成功。两条 Run 为 `succeeded`，同一批次；来源为 `available`，本地仓库索引已包含两个标签。临时验收 Pod、网络策略、任务 Secret 和构建输出卷均已清理。未写入业务 Git 或部署应用。
- Go 测试覆盖重复选择、无 Dockerfile、授权失效、跨用户使用及篡改回执。Chromium 模拟 API 验证逐项提示、改选失效和确认；集群两个新接口匿名访问均返回 401。集群真实提交走运维验收命令，未通过浏览器登录触发。真实构建中途撤权、失败单项重跑、并发确认仍待验收。
- 修订版 68 增加提交事务中的目标锁定与历史监听空列表兼容；通过 `go test ./...`、`go vet ./...`、Chart 检查及上线就绪检查，未重复推送。K3s 实测无 Pod 时 `PartialObjectMetadataList` 返回 `items: null`；修复后空列表不再触发重列告警。`rock-server` 对 `adcp-dev`、`rock-rc` 的 Secret 无 list 权限，仍有两条监听告警，未扩大授权。

## 执行详情与节点日志

2026-12-28 UTC，开发修订版 69。复用上述批次的运行 ID、Workflow 名称和 UID、步骤 ID；无需重新执行构建。通过仅允许读取上述 Pod 的本机 Kubernetes 代理，运行 `TestDevRunLogs`，仅记录日志长度，不输出业务日志。

| Run | build 字节 | publish 字节 |
| --- | ---: | ---: |
| `d2fcbba9` | 4039 | 568 |
| `446c31cc` | 4095 | 455 |

- 真实检查覆盖 PostgreSQL 保存的节点标识与 K3s Pod 的匹配及日志读取；另核对 Server SA 能读取当前 Namespace 的 pods/log。不是已登录用户浏览器端到端验收。
- Go 全量测试与 vet 通过。定向测试覆盖拒绝任意 Pod、容器、非法步骤、重复参数、跨团队、Workflow UID 不匹配以及日志读取期间 Pod 被替换。
- Chromium 模拟 API：`check-source-draft.cjs` 覆盖同批次成功与失败记录切换、节点耗时、步骤筛选、尾行数、换行、搜索、滚动中收到更新；`check-artifacts.cjs` 验证原制品入口与旧日志读取。
- 本轮未验证 Workflow 到期后的日志归档，也未在真实业务仓库制造失败。部分失败后单独重跑、浏览器授权路径和中途撤权仍需单独验收。

## 制品核验与来源追溯

2026-12-28 UTC，`rock-dev` 修订版 70，复用批次 `5d84c6ea`，未再次推送镜像或部署应用。

- PostgreSQL 核对 `d2fcbba9` 和 `446c31cc`：均为 `dev@d892538f`，按团队、项目和 Run 关联后，Commit、镜像引用、登记摘要与运行输出一致；仓库核验均为 `available`，本地索引含对应标签。两条来源各有 0 条项目验证记录，不能据此判定可发布。这是已有核验结果，不是重新拉取远端镜像。
- `go test -p 2 ./...`、`go vet -p 2 ./...`（backend）通过。Chromium 模拟 API 的 `check-source-draft.cjs` 和 `check-artifacts.cjs` 通过，覆盖同批次切换、相同摘要的其他 Run、摘要不符、策略缺失、验证通过和从来源返回集成记录。
- `127.0.0.1:18096/readyz` 返回 200，确认已提供新前端资源，未登录读取来源返回 401。未以真实用户登录提交。Workflow 的 Pod 可能在完成 3600 秒后被回收，历史执行记录和摘要不依赖 Pod 存活。

## nano-app 模板化流水线

2026-12-28 UTC，`rock-dev` Helm 修订 71，开发 Chart `0.6.0-dev.3`，开发镜像 `sha256:78badc6b6b75e22dbf70b65c8d3d6c58bae111b7020e9c2e0aad36b60e7587d1`。备份 PostgreSQL 后从 Schema 71 升至 72，`dirty=false`。五份模板与预期摘要一致。旧 v1 未改写，开发验收命令 `TestDevQueueDockerfile` 设置 `DRILL_BATCH=true` 和 `DRILL_PIPELINE=container-build@1`，按原成员走保存、预检和幂等确认，生成两条 v2 流水线。同一 `dev@d892538f` 快照，批次 `f630944f-b28e-46e8-9b84-60affda951f5`。

| 流水线 | Run | 镜像（Harbor） | SHA-256 | 耗时 |
| --- | --- | --- | --- | --- |
| app-server | `9284cf15-c43b-4240-95d2-d940afe6940c` | `nano-app-server:rock-d892538f-9284cf15` | `ba106c230c697f69187a6dfe6bfefcde73cbfd4c7d5b801812e151e7cce7bb7b` | 83 s |
| push-server | `ed2d14e2-2937-4d07-a0e8-ee9fd7eea477` | `nano-push-server:rock-d892538f-ed2d14e2` | `6909a8c2eb6f26c9b6f7ebb2708b5764943b3564f41891f28c71c770943c906d` | 80 s |

两条 Workflow 引用 `rock-container-build-v1`，各四个 Pod 成功。Run 均 `succeeded`，来源均 `available`，本地镜像索引含两个新标签。按 PostgreSQL 节点记录经限定本机代理读日志，prepare/check/build/publish 分别为 517/530/4155/568、517/530/4098/568 字节。运行临时卷、Secret、验收 Pod 和临时网络策略已回收。未向 Git 写入，未部署应用。浏览器回归使用模拟 API，未通过真实登录会话触发，未验收项目验证、业务测试或不可信工程隔离。
