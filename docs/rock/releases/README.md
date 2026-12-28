# Rock 自动发布

入口：[Release Rock](https://github.com/Astro24002/Rock/actions/workflows/release.yml) · [工作流源码](../../../.github/workflows/release.yml) · [GHCR 发布脚本](../../../dev/release/publish-oci.sh)。仅处理 Rock 自身版本，不接入业务 CI 或任何集群。无需配置个人访问令牌。

| 触发方式 | 产物及权限 |
| --- | --- |
| 普通分支推送 | 不运行 |
| `main` 手动 `verify` | 只读构建、Go 测试与竞态检查、前端构建、Helm 契约、镜像导入和校验。Actions 临时附件保留 5 天，不写 GHCR 或 Release |
| `main` 手动 `mirror-v0.3.0` | 仅补传已发布的 0.3.0。按固定校验清单摘要复核原附件；不重建、不发布新 Release |
| 新建 `vX.Y.Z-rc.N` 标签 | 与正式版同一套检查、附件和 GHCR 发布流程，标记为 GitHub Pre-release，不更新 Latest。`N` 从 1 开始 |
| 新建正式 `vX.Y.Z` 标签 | 只读构建通过后，用独立的 `packages: write` 任务发布并拉回核验；最后用 `contents: write` 创建 GitHub Release，附 Chart、Linux amd64 镜像和 `SHA256SUMS` |

## 操作步骤

1. 将 `charts/rock/Chart.yaml` 的 `version`、`appVersion` 更新为同一个无前缀版本，准备 `docs/rock/releases/vX.Y.Z.md`。核对版本相关测试、安装示例及变更验收记录。合入 `main`。
2. 在仓库根目录执行 `gh workflow run release.yml --ref main -f mode=verify`。检查 Actions 日志、下载附件并运行 `sha256sum -c SHA256SUMS`。试跑不能替代升级演练和发布授权。
3. 先在已审核的 `main` 提交上创建 `vX.Y.Z-rc.1` 标签并只推送该标签。版本和说明文件名都要包含 `-rc.1`，且提交必须属于 `origin/main` 的历史。不要移动或重复使用发布标签。按 [SemVer 2.0 §9、§11](https://semver.org/spec/v2.0.0.html) 使用独立数字标识符，确保 `rc.2 < rc.10`。`rc1` 也合法，但作为单个非数字标识符按字典序比较，不是 Rock 的发布格式。
4. 确认 GitHub Release、三个附件和两个 GHCR 包均可访问。新包需单独检查可见性。没有 `latest` 镜像依赖；核对明确的版本。
5. 每次 RC 发布后，手动使用公开制品在[本机 K3s 验收](../../../dev/k3s/environments/README.md#manual-release-acceptance)。核对 `rock-rc` 的 Helm 发布 `rock`、实际版本和镜像摘要，执行 `bash dev/k3s/environments/run.sh rc` 并记录结果后停机。`rock-dev` 的源码构建不能替代验收。

```bash
# 下列只读命令以已发布的 0.3.0 为例
helm template rock oci://ghcr.io/astro24002/charts/rock --version 0.3.0 \
  --namespace rock --set-string image.repository=ghcr.io/astro24002/rock-server
docker pull ghcr.io/astro24002/rock-server:0.3.0
```

0.3.0 的原始 Chart 默认使用短镜像名，需显式指定 `image.repository`。从 0.3.1 起默认使用 GHCR。离线安装、Secret 及升级注意事项见 [Helm 手册](../../../charts/rock/README.md)。

## 失败恢复

若上传中断，优先重跑失败任务，复用原始 Actions 附件。镜像核对配置及层，Chart 核对包的完整字节；已有内容不一致时流程中止。不要删除已有版本强制重发。若 GitHub Release 创建中断，检查草稿和附件再决定是否继续，不覆盖已公开版本。工作流不自动回滚已上传的包。

## 首次实测

2026-12-22：[0.3.1 只读试跑](https://github.com/Astro24002/Rock/actions/runs/50981773300)通过，当时未推送标签；[0.3.0 补传](https://github.com/Astro24002/Rock/actions/runs/50982653722)通过。Helm 3.18.6 直接推送时在写入标签阶段收到 404，现用 ORAS 按 Helm 媒体类型直接写入版本标签，再以 Helm 拉回比对。原 Release 保持不变。

已匿名拉取 [v0.3.0](v0.3.0.md#安装与校验) 的两个公开包。Chart 与 Release 附件逐字节一致，镜像配置和全部 5 层与原归档一致。各摘要用途如下：

| 核验对象 | SHA-256 | 用途 |
| --- | --- | --- |
| `charts/rock:0.3.0` OCI 清单 | `c1eba913269e16e419eadf6482f72419971374ca454cd0ccc32c81256669a392` | 对照 `helm pull` 输出的 `Digest` |
| `rock-0.3.0.tgz` 文件 | `765a3a52d655f990eb724f9be4c25370d9e2742de67b6eb700bd06c3f78a15f8` | 对照 `sha256sum rock-0.3.0.tgz` |
| `ghcr.io/astro24002/rock-server:0.3.0` 镜像清单 | `7a00b8093f3e75dc7a52457e54a56ba677fa1bc1f0e46c9825948eb1f31d1b48` | 加 `sha256:` 前缀后可用于该 GHCR 镜像的 `image.digest` |

镜像转存到其他仓库后重新核对目标仓库清单摘要。`SHA256SUMS` 校验的是发布附件，不用于设置 `image.digest`。

## v0.3.1 正式发布与复测

2026-12-22 UTC，提交 `8a5be17`：[只读检查](https://github.com/Astro24002/Rock/actions/runs/50999078536)和[标签发布](https://github.com/Astro24002/Rock/actions/runs/51000578108)均通过。[GitHub Release](https://github.com/Astro24002/Rock/releases/tag/v0.3.1) 的两个附件通过 `SHA256SUMS` 校验。GHCR Chart 与 Release 包逐字节一致，镜像配置和 5 层解压后的摘要与离线归档一致。

| 对象 | SHA-256 |
| --- | --- |
| `ghcr.io/astro24002/charts/rock:0.3.1` OCI 清单 | `6c21cdc89196f954caeab07cc8282869c2c9b46c4703b84e1641a974be1b1799` |
| `rock-0.3.1.tgz` 文件 | `123b4800456a9bb2bdb0b71d0144adf83d7de35eab8ac1c19a60497efa207d47` |
| `ghcr.io/astro24002/rock-server:0.3.1` 镜像清单 | `5561c0f3eef3aa22e5d9005d52f811c891e0240f90266cb93d40bc7c85d9253a` |

发布后手动使用正式 OCI Chart 和同摘要的本地镜像，在开发机 K3s 上完成以下检查：

- 常驻 `rock` 从 v0.2.0 revision 4 升到 v0.3.1 revision 5。使用 `mariadb.enabled=false`，原 PVC、Secret 和运行开关不变，数据库结构 52，原登录账号和团队可用。升级前已在断网临时库验证备份恢复。端口转发在 Pod 替换后重连，浏览器复测 21 个页面、14 个读接口、团队隔离和退出失效通过。
- [内置库演练](../../../dev/k3s/README.md#mariadb-drill)：新装、注册登录、删除初始化 Secret、重建数据库与服务 Pod、升级、回滚、卸载后保留 PVC 通过。操作重放未产生重复团队或事件。
- [Headlamp 演练](../../../dev/k3s/README.md#headlamp-drill)：仅在临时命名空间使用限时只读身份，验证项目与应用记录、故障 Pod 日志、恢复、退出关闭日志连接、上游离线和移除。两个演练命名空间已清理。常驻实例未启用 Headlamp。

另在发布前用相同提交的 Go 测试进程、临时 MariaDB、真实 Argo 和本地镜像仓库运行 `dev/k3s/drill-delivery.sh --web`。制品通过与拒绝、联合验证、并发变更拒绝及回滚通过。该项不是常驻 Helm 实例的业务验收。

## RC 验收

### v0.5.0-rc.4

2026-12-28 UTC，[RC.4](https://github.com/Astro24002/Rock/releases/tag/v0.5.0-rc.4) 发布。环境类型授权及系统配置页面调整，Schema 保持 69。公开包在 `rock-rc` 从 RC.3 升级通过，见[校验摘要与复测范围](../evidence/R5-12.md#v050-rc4-公开包复测)。

### v0.5.0-rc.2

2026-12-25 UTC，[RC.2](https://github.com/Astro24002/Rock/releases/tag/v0.5.0-rc.2) 发布。新增独立团队 Namespace 授权。见[制品和测试记录](../evidence/R5-12.md#v050-rc2-公开包复测)。常规任务使用两套现有环境，开发回归与发布验收分开。

### v0.5.0-rc.1

2026-12-25 UTC，[首个 R5 候选版](https://github.com/Astro24002/Rock/releases/tag/v0.5.0-rc.1) 已发布。见[公开包摘要、K3s Argo 验收和剩余边界](../evidence/R5-12.md#v050-rc1-公开包复测)。本机预发布目标已改为 [rock-staging-r5](../../../dev/k3s/environments/README.md)，原 rock-staging 仍保留在 0.4.x。

### 历史版本

用发布包和实际镜像在隔离 K3s 命名空间执行[内置库、迁移及外部库演练](../../../dev/k3s/README.md#mariadb-drill)。记录版本、清单摘要、测试结果及回退路径。如需修复递增 RC 编号并重新验收。**正式发布需单独确认**，RC 验收不触发自动晋级；当前正式标签会重新构建，不能据此认定其摘要与 RC 一致。

### v0.3.2-rc.1

2026-12-22 UTC，提交 `d64ddd3`：[只读检查](https://github.com/Astro24002/Rock/actions/runs/51022422392)与[标签发布](https://github.com/Astro24002/Rock/actions/runs/51023352813)通过。[GitHub Pre-release](https://github.com/Astro24002/Rock/releases/tag/v0.3.2-rc.1) 未改变 Latest。两个构建的附件均通过各自的 `SHA256SUMS`。下列摘要属于标签发布，不属于只读试跑。GHCR Chart 与 Release 附件逐字节相同，服务镜像配置和 5 层解压摘要与离线归档一致。

| 对象 | SHA-256 |
| --- | --- |
| `ghcr.io/astro24002/charts/rock:0.3.2-rc.1` OCI 清单 | `fc89b54f962dabb325424125d1e40ca1afe7d15069c9196c64fa43cb194c711f` |
| `rock-0.3.2-rc.1.tgz` | `427aa52e9cf1b8c26c81526554c87976108f7d75f169267a94724763196af981` |
| `ghcr.io/astro24002/rock-server:0.3.2-rc.1` 镜像清单 | `cee01dd85948634fdfaada7a6d04be36da0b3333b8b1497a27bdc8d42f96b243` |

在开发机 K3s 使用发布的 OCI Chart，服务镜像按相同摘要转存，MariaDB 转存 linux/amd64 子清单。可选 exporter 与卷权限镜像仅核对版本和渲染结果，未启用。

- `rock-rc` 新装：内置 MariaDB 查询返回 12.3.2，8Gi 新卷，schema 52、dirty=0。删除引导 Secret 后，浏览器验证管理员登录、团队选择、10 个桌面路由、刷新与退出会话失效。常驻 `rock` 保持 v0.3.1 revision 5 和外部数据库。
- 隔离新装：32 个页面和 34 个静态资源、注册登录、重建数据库与服务 Pod、升级、回滚、操作幂等、卸载保留 PVC 通过。
- 隔离迁移：以已发布 v0.3.1 服务及 13.1.2 数据库生成测试数据。原地降级和卸载后重挂旧卷均被拒绝。恢复到独立的 12.3.2 卷后，57 张表的表名和行数据核对一致；同一账号登录、同一操作重放通过。两版导出工具生成的 SQL 文本不同，验收比较数据库查询结果，不比较导出语句文本。回退策略见[迁移手册](../../../charts/rock/README.md#从-v031-内置库迁移)。
- 隔离外部库与 Headlamp：使用临时命名空间只读身份，验证故障和恢复日志、退出关闭 WebSocket、拒绝直连、离线重试、移除及项目与应用记录保持。首次导航检查在团队列表异步加载时提前断言，改为等待列表可见后，以相同 RC 制品重跑完整演练，22 个桌面路由通过。常驻 RC 未启用 Headlamp。

### v0.3.2-rc.2

2026-12-22 UTC，提交 `09a57d7`：[只读检查](https://github.com/Astro24002/Rock/actions/runs/51031824670)和[预发布](https://github.com/Astro24002/Rock/actions/runs/51033494589)通过。首次发布运行的 `TestDiscoveryConcurrentImport` 报 `binding conflict`，相同提交重跑通过；本机该测试连续 30 次及持久层全套 race 通过，偶发失败原因仍需排查。

两次构建各自校验附件通过。GHCR Chart 与发布附件一致，OCI 清单 `sha256:bcb01d56eccba968deebffe3b61712ee3534dbdc063ad4279dd009fd4112e89c`，服务镜像清单 `sha256:8bb15f856d3371914a0b2189b5e0f8e354393f111d63c6b6817ecdfc630b98ce`。本机 K3s 使用只读检查构建验证 rc.1 → rc.2 → rc.1、内网 HTTP 浏览器注册与登录、错误地址及缺少 CSRF 头的拒绝、操作重放、PVC 和 schema 52 保持。临时命名空间已清理。

### v0.3.2-rc.3

2026-12-22 UTC，提交 `5eef572` 的 [Actions](https://github.com/Astro24002/Rock/actions/runs/51038622342) 三个任务均通过。[GitHub 预发布](https://github.com/Astro24002/Rock/releases/tag/v0.3.2-rc.3) 未改变 Latest。附件通过 `SHA256SUMS`，GHCR Chart 与附件逐字节相同，镜像配置摘要与离线包一致。OCI Chart 清单 `sha256:0fce6568d016e3ac560fe53548b17cc2ec8b896cc1f127af53360af437b5848d`，服务镜像清单 `sha256:ab1db63721cb97328700c2e78d5b59700ec01349c5448db3b4fb9f8bf3a7df3d`。

本机 K3s 使用发布的 OCI Chart 和保留摘要的服务镜像副本：

- 内置 MariaDB 12.3.2：无管理员 Secret 新装、改密前无会话、拒绝原密码、新密码登录、默认 Headlamp 提示且无代理请求、32 页和 34 个静态资源、Pod 重建、同版升级和回滚、操作重放与 PVC 保留通过。
- 外部库：缺少 Token 时代理 503，配置命名空间只读 Token 后完成故障和恢复日志检查、登出断开 WebSocket、22 个桌面路由、上游停机与移除。项目和应用记录保留。
- rc.2 → rc.3：旧邮箱登录、内网 HTTP 和来源校验、PVC、schema 52、操作记录保持，未新增内置管理员。临时探针复用 Deployment 声明的 SA、投射卷及安全上下文，Kubernetes SelfSubjectReview 确认身份为本命名空间的 `rock-server`，SelfSubjectAccessReview 确认不能 `get pods/secrets`。
- **发布包已知限制**：回滚到未指定 SA 的 rc.2 时，API 自动填充的 `serviceAccount` 别名导致已删除的 SA 仍被引用，按[恢复步骤](v0.3.2-rc.3.md#已知限制从-rc3-回滚到-rc2)清理后恢复。后续 `main` Chart 同时管理两个字段，用同一组发布镜像重新验证跨版本升级和自动回滚通过。未替换已发布的 Chart。

### v0.3.2-rc.4

2026-12-22 UTC，提交 `1c6e92b` 的 [Actions](https://github.com/Astro24002/Rock/actions/runs/51047084292) 三个任务均通过。[GitHub 预发布](https://github.com/Astro24002/Rock/releases/tag/v0.3.2-rc.4) 保留 Latest 为 v0.3.1。附件通过 `SHA256SUMS`，GHCR Chart 与附件逐字节相同，镜像配置摘要与离线包一致。OCI Chart 清单 `sha256:bc426fe28f83d956f54c02ad4c5f9676397af55ec4d7377c72cec79e640bd930`，服务镜像清单 `sha256:6a13287bd143e533287eb29e15e75056dfb85bf98b341b376167a356267ec6d8`。

本机 K3s 使用发布的 OCI Chart 和保留摘要的镜像副本，两个临时命名空间均已清理：

- 内置 MariaDB 12.3.2 新装：首次改密前无会话、改密后原密码失效，32 页、34 个静态资源、Pod 重建、同版升级和回滚、操作重放、卸载保留 PVC 通过。
- rc.2 → rc.3 → rc.4：rc.3 复现 `Defaulted container`，rc.4 上 `kubectl logs`、`exec` 均无该提示，`logs -c migrate` 可用。直接从 rc.4 回滚至 rc.2 后专用 SA 自动删除，Pod 使用 `default`，无需手工修补。登录、schema 52、操作记录及 PVC 保持。

### v0.4.0-rc.1

2026-12-22 UTC，提交 `62d3935` 的 [Actions](https://github.com/Astro24002/Rock/actions/runs/51070468383) 在原标签上完整重跑，三个任务均通过。[GitHub 预发布](https://github.com/Astro24002/Rock/releases/tag/v0.4.0-rc.1) 保留 Latest 为 v0.3.1。下载附件通过 `SHA256SUMS`，GHCR Chart 与附件逐字节一致并通过 Helm 契约检查，服务镜像配置摘要与 Linux amd64 离线包一致。OCI Chart 清单 `sha256:eb3e922b4e45d8afc048c16a1b9252ce0d900c1f0db1a4a19e777e345a27c8ac`，服务镜像清单 `sha256:cc6d586e68188681fec262346c61f07275d29bac49e57daa3b80653a7be9abc3`。

[R4-07 验收](../evidence/R4-07.md) 使用发布前的本地候选构建，在隔离 K3s 上验证新装、两条升级路径、原生只读工作区、权限隔离和交付回归。未用 Actions 产物升级常驻实例。Headlamp 兼容模式仍保留，切换步骤见[发布说明](v0.4.0-rc.1.md)。

后续在独立的 `rock-staging` 中通过 Argo `rock-staging-lwp8l` 使用已发布的 RC.1 OCI Chart 与服务镜像新装。GitHub 附件、镜像配置、健康与就绪探针、页面和匿名访问检查通过。该安装为下一次 RC 升级基线。

首次检查的 `TestDiscoveryConcurrentImport` 在 SQLite 内存测试库中遇到锁冲突，回滚后的旧主键干扰了幂等查询。后续 `main` 提交 `01f2e78` 修复查询，并仅在该 SQLite 测试中串行执行数据库事务。并发导入和回滚重放的竞态检查连续 100 轮通过，独立 MariaDB 11.4 多连接演练、备份和恢复通过。此修复不在 RC.1 中。Rock 服务不使用 SQLite。

### v0.4.0-rc.2

2026-12-22 UTC，`a59383b` 的[只读验证](https://github.com/Astro24002/Rock/actions/runs/51081574471)与[标签发布](https://github.com/Astro24002/Rock/actions/runs/51083343352)通过。[GitHub 预发布](https://github.com/Astro24002/Rock/releases/tag/v0.4.0-rc.2) 未改变 Latest（v0.3.1）。OCI Chart 清单 `sha256:b8931b63877d0ae82bbf78aa2abe4913411ee9172feb4b8c8a87655dfe7edd11`，服务镜像清单 `sha256:683221f745e7f54011d51654b03a842f7ee706b5dc264bf35416634c755c2cdf`。

- 发布前：开发环境 `rock-test-5xcb4` 升级通过。另在两个隔离命名空间用浏览器分别验证原生 SA 读资源、故障恢复、四角色、撤权和审计，以及 Headlamp 临时只读凭证、故障定位、登出、停机和移除。临时命名空间已清理。离线验证镜像检查 DEBUG 探针、INFO 启停、WARN 阈值和 ERROR 启动失败。
- 发布后：本机 Argo `rock-staging-k7r9p` 核对发布附件、GHCR 镜像配置和 OCI Chart，以公开包从 RC.1 升至 RC.2（revision 2）。服务及数据库均就绪，schema 53 干净，PVC、密钥、授权 ConfigMap 和用户及团队数量保持。健康、就绪、4 个页面、34 个静态资源和匿名 401 检查通过。另核对两个资源入口返回 HTTP 200，主容器输出带时间的 INFO 和 WARN 日志。常驻实例未挂载 Headlamp 共享凭证。

### v0.4.0-rc.3

2026-12-23 UTC，`061bf7e` 的[只读验证](https://github.com/Astro24002/Rock/actions/runs/51259580151)和[标签发布](https://github.com/Astro24002/Rock/actions/runs/51260745033)通过。[GitHub 预发布](https://github.com/Astro24002/Rock/releases/tag/v0.4.0-rc.3)保留 Latest 为 v0.3.1。升级注意事项见[版本说明](v0.4.0-rc.3.md)。

| 对象 | SHA-256 |
| --- | --- |
| OCI Chart 清单 | `8790579c6dbdf016e95a21f1cc8003686104a170786e36640366292d4a221380` |
| `rock-0.4.0-rc.3.tgz` | `522dbce0b608bea3f2521740c497ed9437685ee3ffd83b41096a0eb4cc76c4ef` |
| `rock-server:0.4.0-rc.3` 镜像清单 | `e159264e0028b15109f2060603029d967990f203368fba9adcfab0954e9a4bf6` |
| `rock-server-0.4.0-rc.3-linux-amd64.tar.gz` | `8c076693465df79a538d440b0433807169fe2018ccd9314aafb874e04538dce6` |

- 发布前：[R4-13](../evidence/R4-13.md) 记录开发版原生资源、Headlamp、四角色与新装升级的隔离演练。只读构建的两个附件通过校验，平台地址专项测试通过。
- 发布后：公开 OCI 包通过 Chart 契约检查。Argo `rock-staging-n8stv` 校验 Release 附件、GHCR 镜像配置和提交后，将 `rock-staging` 从 RC.2 升级至 RC.3（revision 3）。实际 Pod 镜像摘要匹配，服务和 MariaDB 都就绪、零重启。schema 53 未标脏，用户及团队数量、PVC、两个业务 Secret、授权 ConfigMap 不变。
- 健康、就绪、4 个页面、34 个资产和匿名 401 通过。两个资源入口均为 HTTP 200；使用无效 JSON 验证 `localhost:18095` 通过来源检查并进入参数校验，替换为 `127.0.0.1:18095` 则返回 403 `INVALID_ORIGIN`。未在常驻环境改密或创建测试账号。

### v0.4.0-rc.4

2026-12-23 UTC，`8b5aba7` 的[只读验证](https://github.com/Astro24002/Rock/actions/runs/51272460204)和[标签发布](https://github.com/Astro24002/Rock/actions/runs/51273937201)通过。[GitHub 预发布](https://github.com/Astro24002/Rock/releases/tag/v0.4.0-rc.4)未改变 Latest（v0.3.1）。首次升级须保留旧授权挂载，详见[版本说明](v0.4.0-rc.4.md)。

| 对象 | SHA-256 |
| --- | --- |
| OCI Chart 清单 | `cb7a001cc8ede8404f4a640efd33a28dd88ce84219ff117c6f911825fcdc3ca9` |
| `rock-0.4.0-rc.4.tgz` | `0d682366a02ea481d9eb808f65f74aba4543862980ba0a0adcf6b3ad4bc49714` |
| `rock-server:0.4.0-rc.4` 镜像清单 | `34dd5830acc7d4fbda584678f9a5f43dfbb2c7da603b3a3d9d9150fb5e2fc8b7` |
| `rock-server-0.4.0-rc.4-linux-amd64.tar.gz` | `e01e7c92a42d11fce4607c5d2560cda652cbd10845e7afb53d5a7862cfdbe558` |

- RC.3 恢复演练：在断网 MariaDB 12.3.2 中恢复预发布库备份。独立容器默认 `utf8mb4_uca1400_ai_ci` 与旧表不一致，迁移 55 创建外键失败。按原库 `utf8mb4_unicode_ci` 重新恢复后迁移和授权导入通过。未在原库修改排序规则。
- 只读构建附件通过 SHA-256 校验。公开 OCI Chart 与 Release 附件逐字节一致且通过 Chart 契约检查。GitHub 归档与 GHCR 镜像配置和提交由 Argo 核对。
- 发布后：Argo `rock-staging-7tfzd` 将 `rock-staging` 从 RC.3 升至 RC.4（Helm revision 4）。实际 Pod 镜像摘要匹配，服务与 MariaDB 就绪、零重启，schema 55 未标脏。新增「平台管理」及管理员成员关系，原业务团队 ID 不变，导入一条旧授权，Namespace UID、日志及 Secret 元数据开关不变。PVC、两个业务 Secret、旧 ConfigMap、服务账号和 RBAC 绑定版本均未变化。
- 健康、就绪、4 个页面和 35 个静态资产检查通过。命名空间管理、团队环境和两个资源入口均返回 200，匿名访问平台及团队授权 API 均返回 401。常驻环境未改密，未扩大权限。
- 隔离 K3s 新装使用公开 OCI Chart 和同摘要镜像。浏览器按名称查询并分配 Namespace，12 类资源、脱敏 YAML、Events、故障恢复、数据库 Pod 实时 CPU 和内存、四种角色、日志审计、成员和服务账号撤权、交付重放均通过。临时安装已卸载。

### v0.4.0-rc.5

2026-12-23 UTC，提交 `2806a0c` 的[只读验证](https://github.com/Astro24002/Rock/actions/runs/51291649304)和[标签发布](https://github.com/Astro24002/Rock/actions/runs/51293372606)均通过。[GitHub 预发布](https://github.com/Astro24002/Rock/releases/tag/v0.4.0-rc.5)未改变 Latest（v0.3.1）。升级前请核对[固定角色和 Chart 默认授权变更](v0.4.0-rc.5.md)。

| 对象 | SHA-256 |
| --- | --- |
| OCI Chart 清单 | `550ac0969ddd07939909bb0dd120674b5ec5f7e26de2dbbcb9fba6005b53914e` |
| `rock-0.4.0-rc.5.tgz` | `d4db922a9cc00d47752fa654ee0e0ad0832cc030d235a6977ea49a9e180caa48` |
| `rock-server:0.4.0-rc.5` 镜像清单 | `b079dcae14961ed9bd4ae2d8855b87df6ac3e246e16d653991e256e6caf336d6` |
| `rock-server-0.4.0-rc.5-linux-amd64.tar.gz` | `c48ee766dea392650a752c1df077c744c07bf9a6f8f136e4bd78b423fd48e224` |

- 发布前：备份 RC.4 的预发布数据库和 Helm 配置，在隔离断网的 MariaDB 12.3.2 恢复并试跑迁移 56。用户数、团队数及 Namespace 授权摘要一致。只读构建附件校验、Chart 契约和 Helm 服务端升级预演通过。
- 发布后：公开 OCI Chart 与 Release 附件逐字节一致，契约检查通过。Argo `rock-staging-n4cqh` 校验附件、镜像配置和提交，将 `rock-staging` 从 RC.4 升至 RC.5（Helm revision 5）。沿用外部 RBAC，未变更常驻授权。实际服务镜像摘要匹配，服务与数据库就绪且零重启，Schema 56 未标脏，原有团队和授权保留，PVC、两个业务 Secret 和服务账号未变。
- 健康、就绪、4 个页面、35 个静态资产、匿名访问拒绝和后续定时检查通过。命名空间管理、原生资源和 Headlamp 入口返回 200；匿名访问团队资源及平台授权接口返回 401。
- 独立新装：使用公开 OCI Chart 和保留相同摘要的本地镜像副本，运行 K3s 资源演练。十种 Form 模板均通过预检查；Form、JSON、YAML 实际创建 ConfigMap 或 Service，校验防重放和同名拒绝。四角色日志审计、配置脱敏与访问限制、管理员和开发人员创建、其余角色拒绝、故障恢复、撤权和交付重放通过。临时安装已卸载。

### v0.4.0-rc.6

2026-12-23 UTC，提交 `35b9509` 的[只读验证](https://github.com/Astro24002/Rock/actions/runs/51358357843)和[标签发布](https://github.com/Astro24002/Rock/actions/runs/51359624387)均通过。[GitHub 预发布](https://github.com/Astro24002/Rock/releases/tag/v0.4.0-rc.6)保留 Latest 为 v0.3.1。[版本说明与升级步骤](v0.4.0-rc.6.md)。

| 对象 | SHA-256 |
| --- | --- |
| OCI Chart 清单 | `03b447adfd24278e8f7acf13c2e8a1026b858b614be2e9e2310152c63af27ce3` |
| `rock-0.4.0-rc.6.tgz` | `376b9a48658b43727dcac324a2d8a96b4bf09883cd81458533818bb7e9166f1b` |
| `rock-server:0.4.0-rc.6` 镜像清单 | `4fcf71468d821547d45e93091ceac89dba0d626c31b6126f7ddfff2da6058944` |
| `rock-server-0.4.0-rc.6-linux-amd64.tar.gz` | `7fb85024524330b06e82f6e3a0840009e9d5ea35a134dc9e694ee5e533ac15b8` |

- 只读构建和发布附件分别通过各自的 `SHA256SUMS` 校验。升级前备份了预发布库和 Helm 配置，Helm 服务端预演通过。发布后从 GHCR 拉取的 Chart 与 Release 附件逐字节一致，Chart 契约检查通过。
- Argo `rock-staging-fd8cx` 核对公开制品和镜像来源后将 `rock-staging` 从 RC.5 升级至 RC.6（Helm revision 6）。运行镜像摘要匹配，服务和数据库就绪、零重启。Schema 56 未标脏，团队、成员、Namespace 授权表校验值不变，PVC、数据库与平台 Secret、服务账号 UID 保留。
- 首次和定时复检均通过健康、就绪、4 个页面、35 个静态资源、匿名访问拒绝检查。另核对了三种内置字体、四份样式、原生入口、Headlamp 兼容入口和未登录访问全景图接口的拒绝响应。
- 隔离新装使用公开 OCI Chart 和保留相同摘要的本地镜像副本，无 Headlamp 上游或代理凭证。Chromium 验证概览、全景图、面包屑与关联 Pods、上一次实例日志搜索、事件与故障恢复。故障及刚替换的 Pod 暂无指标样本时返回 503；启用 `ROCK_DRILL_REQUIRE_METRICS=1` 后验证了数据库 Pod 的实时 CPU 和内存。四角色权限、日志审计、创建预检、防重放、旧 UID 拒绝、撤权与交付重放通过，临时安装已卸载。

### v0.4.0-rc.7

2026-12-24 UTC，提交 `0bbab2b` 通过[只读验证](https://github.com/Astro24002/Rock/actions/runs/51518424944)和[标签发布](https://github.com/Astro24002/Rock/actions/runs/51519272707)。[GitHub 预发布](https://github.com/Astro24002/Rock/releases/tag/v0.4.0-rc.7)保留 Latest 为 v0.3.1。[版本说明与升级前授权检查](v0.4.0-rc.7.md)。

| 对象 | SHA-256 |
| --- | --- |
| OCI Chart 清单 | `0b1c11c36bbacb4c1ab34e5bac883a6cb2ce843166bee9915a6440c005768abc` |
| `rock-0.4.0-rc.7.tgz` | `c20ce08b28913e9191d7fa4565ab7c2e0aa3c5a4a52e88032e82c65bb6cce1c1` |
| `rock-server:0.4.0-rc.7` 镜像清单 | `e2e637f912f3d42f3a401794adaf40ae9a928a3f7a8eeda8e4d2382db180bbf5` |
| `rock-server-0.4.0-rc.7-linux-amd64.tar.gz` | `e9c8002a8758af3400c1a7644df7a4c6bb5f7eaa161424968957054de076aacd` |

- 首次标签构建在并发授权测试遇到 SQLite 共享缓存表锁，未上传制品。沿用原标签重跑通过。后续仅在 `main` 以 `0d9a13d` 调整并发测试库，三个并发用例各 100 次 `-race` 通过，未修改发布版本。
- 只读验证和发布附件分别通过 `SHA256SUMS`。公开 OCI Chart 与 GitHub 附件逐字节一致，Chart 契约检查通过。升级前备份数据库和 Helm 配置，服务端预演通过。
- 05:40 的定时任务在附件发布前请求校验文件收到 404，未执行升级。发布后 Argo `rock-staging-rkx29` 核对公开制品和源提交，将 `rock-staging` 从 RC.6 升至 RC.7（Helm revision 7）。镜像摘要匹配，服务和数据库就绪且零重启。Schema 56 未标脏，团队、成员、Namespace 授权表校验值不变；PVC、数据库和平台 Secret、服务账号 UID 保留。健康、就绪、4 个页面、35 个静态资源和匿名请求拒绝检查通过。
- 隔离新装使用公开 OCI Chart 与同摘要的本地镜像副本。Chromium 验证 Pod IP、SSE 增量、上次实例默认末 200 行、ConfigMap 原文、Secret 遮挡与无效验证拒绝。正确验证、解码与复制另由 Go 和浏览器测试覆盖。启用 `ROCK_DRILL_REQUIRE_METRICS=1` 通过原生资源诊断、故障恢复、四角色授权、审计、创建预检、撤权和交付重放。临时安装与命名空间已删除。

### v0.4.0-rc.8

2026-12-24 UTC，提交 `c0b1b66` 通过[只读验证](https://github.com/Astro24002/Rock/actions/runs/51538255749)和[标签发布](https://github.com/Astro24002/Rock/actions/runs/51539308781)。[GitHub 预发布](https://github.com/Astro24002/Rock/releases/tag/v0.4.0-rc.8)不改变 Latest（v0.3.1）。见[版本说明与升级前可见性检查](v0.4.0-rc.8.md)。

| 对象 | SHA-256 |
| --- | --- |
| OCI Chart 清单 | `8ae65bf381b61603e7bb2734d28d62a859d50403646963a53793c329ee331d4e` |
| `rock-0.4.0-rc.8.tgz` | `b862f1474f7704028ce6007ab277bfb425b5964b8497128c6425ef821539eb80` |
| `rock-server:0.4.0-rc.8` 镜像清单 | `b36555c27f79842e7c2180473d0970d20fc47db9a20b2f4892722af8e26fa9a4` |
| `rock-server-0.4.0-rc.8-linux-amd64.tar.gz` | `bd7b88410f21d1663b9cfd25045bf270672adc49b3d06710b164b8bcfeef1010` |

- 两次构建的附件分别通过 `SHA256SUMS` 校验。公开 OCI Chart 与 Release 附件逐字节一致，Chart 契约通过，GHCR 镜像配置与离线归档匹配。升级前已备份数据库和 Helm 配置，服务端预演通过。
- 07:50 定时任务和 07:52 首次手动检查读取校验文件时收到 404，均在升级前停止。公开下载恢复后，Argo `rock-staging-fmxsf` 校验公开制品与源码提交，将 `rock-staging` 从 RC.7 升至 RC.8（Helm revision 8）。服务与数据库就绪、零重启。Schema 56 未标脏，团队、成员和 Namespace 授权表校验值一致，PVC、服务账号、平台和数据库 Secret UID 保留。健康、就绪、4 个页面、35 个静态资源及匿名访问拒绝通过。
- 隔离新装使用公开 OCI Chart 和同摘要本地镜像副本，启用 `ROCK_DRILL_WIDE=1`、`ROCK_DRILL_REQUIRE_METRICS=1`。验证原生宽表、事件正文和来源、资源 YAML 省略 `metadata.managedFields`、Secret 遮挡、Ingress 表单与预检、Pod 日志与指标、故障恢复、四种角色权限、审计、撤权和交付重放。临时安装、命名空间和临时集群角色及绑定均已清理。

### v0.4.0-rc.9

2026-12-24 UTC，提交 `9dcac65` 通过[只读验证](https://github.com/Astro24002/Rock/actions/runs/51570566184)和[标签发布](https://github.com/Astro24002/Rock/actions/runs/51571361444)。[GitHub 预发布](https://github.com/Astro24002/Rock/releases/tag/v0.4.0-rc.9)不改变 Latest（v0.3.1）。见[版本说明与升级指引](v0.4.0-rc.9.md)。

| 对象 | SHA-256 |
| --- | --- |
| OCI Chart 清单 | `d054825fbe7e2674c646d8f1e5de5b2a02fef104a545264d7d69ffab10cfe20a` |
| `rock-0.4.0-rc.9.tgz` | `f7e8b568c375b5afb19ec8f4cf617e6aaffc033a82f836fc005ab5b9daaf905a` |
| `rock-server:0.4.0-rc.9` 镜像清单 | `1b5eeda926078f9291d265a7a8642888f73b729d90e9310805ae39df4720a3bb` |
| `rock-server-0.4.0-rc.9-linux-amd64.tar.gz` | `f2a4c114b50228495c7c8cfd28f349240dd4e8aeb6012da077dd381242091556` |

- 试跑和预发布附件分别通过 `SHA256SUMS` 校验。公开 OCI Chart 与 Release 附件逐字节一致，Chart 契约及 Helm 服务端预演通过。前端资源工作区 13 项浏览器测试通过。
- 升级前备份 RC.8 数据库、Helm 配置、数据库凭证及平台密钥环。在隔离的 MariaDB 12.3.2 恢复备份并执行 57、58 两份迁移 SQL，团队、成员和授权表校验值一致。额外尝试直接导入 MariaDB 11.4 时出现重复外键名错误（errno 121），不要将数据库降级作为回退方式。
- Argo `rock-staging-btz85` 核对公开制品、镜像配置及源码提交后，将 `rock-staging` 从 RC.8 升至 RC.9（Helm revision 9）。Schema 56 → 58，`dirty=0`，保留配置为 10 条、14 天、删除后 7 天。团队、成员、Namespace 授权表校验值与升级前一致，PVC、服务账号和两枚 Secret UID 保留。服务与数据库就绪，零重启。定时任务 `rock-rc-check-1798110600` 再次确认健康、就绪、4 个页面、36 个静态资源和匿名 401。
- 隔离新装 `rock-helm-drill-4gjp9` 使用公开 OCI Chart 和相同摘要的本地镜像副本。Chromium 完成预检、双栏对比与保存，kubectl 回读确认 Deployment 镜像 `v2`、CPU `100m`、内存 `1Gi`，Service 目标端口 9081，Ingress 路径 `/edited`。验证外部变更采集、11 次 ConfigMap 变更仅保留最近 10 条、Secret 不存配置正文、Pod 日志与指标、四种角色权限、审计、撤权、故障恢复及交付重放。临时安装、命名空间、集群角色及绑定已清理。

## v0.4.0 正式发布与复测

2026-12-24 UTC，提交 `8dcdc11` 的[只读验证](https://github.com/Astro24002/Rock/actions/runs/51580071871)和[标签发布](https://github.com/Astro24002/Rock/actions/runs/51581097686)通过。[GitHub Release](https://github.com/Astro24002/Rock/releases/tag/v0.4.0) 发布时为 Latest，非草稿、非预发布。见[版本说明和升级要求](v0.4.0.md)。

| 正式制品 | SHA-256 |
| --- | --- |
| `ghcr.io/astro24002/charts/rock:0.4.0` OCI 清单 | `1127b4ba98df1953362931286ab09971554b4839a9fe0738e43f924ccf346fdd` |
| `rock-0.4.0.tgz` | `b373175c5d2c4bc58a0a2709894e21e48e5be64c03dbbede3a4d1df2cac2c523` |
| `ghcr.io/astro24002/rock-server:0.4.0` 镜像清单 | `6c8b92d02a7e1e2d4e8a981e0e23c2c181b94ef77e6c7db73b559d6fe0bcc790` |
| `rock-server-0.4.0-linux-amd64.tar.gz` | `cba684213412bb75addd3d00f62cfaaefcd5ffeddbc03a4da2963a4e4a94bef6` |

- 试跑、正式附件分别通过 `SHA256SUMS`。匿名拉取的 GHCR Chart 与 Release 附件逐字节一致，Chart 契约通过。镜像配置摘要与离线包一致，源码标签指向发布提交。
- 发布前 K3s 迁移演练 `rock-helm-drill-sqg97`：使用 v0.3.1 正式包、本地打包的 0.4.0 Chart 和开发镜像。拒绝原地降级，MariaDB 13.1.2 逻辑恢复到新卷 12.3.2，迁移前核对 57 张表及行数据一致。Schema 52 → 58，登录和同一操作重放通过。卸载后重装仍拒绝复用 13.x 旧卷。
- 发布后两次隔离安装均使用上表的公开 OCI Chart 和保持清单摘要的本地镜像副本。使用一次性测试账号，不在常驻环境更改管理员。首次改密挑战另由 `TestInitialPasswordChallenge` 覆盖。
- `rock-helm-drill-sgc8j`：外部库新装，原生资源工作区通过 12 类资源、创建预检、日志和指标、故障恢复、审计、撤权及交付重放。开启 `ROCK_DRILL_TAG_FIRST=1` 和 `ROCK_DRILL_OVERWRITE=1`，核对 Deployment 镜像、CPU、内存、Service 目标端口及 Ingress 路径，四角色均确认 History 出现 Rock 提交和后续外部覆盖。
- `rock-helm-drill-2vxj7`：内置 MariaDB 12.3.2，Schema 58。数据库与服务 Pod 重建、同版配置升级和回滚后均通过登录、32 页、36 个静态资源及幂等重放，卸载保留原 PVC。三次演练的命名空间、临时集群角色与绑定、测试卷已清理。

## v0.4.1 正式发布与复测

2026-12-25 UTC，基于 v0.4.0 的资源创建预检补丁，未引入 R5。提交 `78303c5` 的[验证构建](https://github.com/Astro24002/Rock/actions/runs/51706455340)和[正式发布](https://github.com/Astro24002/Rock/actions/runs/51707614860)通过。本次按维护者确认直接发布正式版，未创建 RC。[GitHub Release](https://github.com/Astro24002/Rock/releases/tag/v0.4.1) 发布时为 Latest。见[升级说明](v0.4.1.md)。

| 正式制品 | SHA-256 |
| --- | --- |
| `ghcr.io/astro24002/charts/rock:0.4.1` OCI 清单 | `9190181d0c066a971cfe421d3e015b3141f47b4f8be649a237a8bfb3698648d7` |
| `rock-0.4.1.tgz` | `09c0476fa96f7a64b551bdce20b5a8d0ed274b67877a1b620eb90ab39cc1a606` |
| `ghcr.io/astro24002/rock-server:0.4.1` 镜像清单 | `45492ebc86567a752c261635a2f3987c4943345e1b19ed51bda658c92ff99668` |
| `rock-server-0.4.1-linux-amd64.tar.gz` | `64b04dfa94bbfd62dfd1aa1bcec3bb340755752193dc6a43d7d51a91af699df0` |

- 试跑和正式附件各自通过 `SHA256SUMS`。从 GHCR 拉回的 Chart 与正式附件逐字节相同，契约通过。镜像配置摘要与离线包一致，源码标签为本次提交。两项隔离安装均使用公开 OCI Chart 和保留原始清单摘要的本地镜像副本。
- `rock-helm-drill-2gt7x`：独立外部库，验证带 `status` 和 `metadata.resourceVersion` 的 Ingress 清理预览、Kubernetes dry run、十种表单、批量创建、拒绝不匹配或重复预检凭证、四角色读写、历史、日志、审计、撤权和交付重放。Ingress 示例仅预检，不写入业务空间。
- `rock-helm-drill-6lp2n`：内置 MariaDB 12.3.2，Schema 58。新装、登录、32 页与 36 个静态资源、Pod 重建、同版本配置升级、回滚、幂等重放与卸载保留 PVC 通过。没有进行从 0.4.0 到 0.4.1 的跨版本升级演练。两个临时命名空间和演练集群绑定均已清理。
