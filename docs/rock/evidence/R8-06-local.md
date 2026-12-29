# R8-06 / R8-07 Dockerfile CI 开发环境验收

2026-12-28 UTC，`rock-dev`，Rock `0.6.0-dev.1`，Helm 修订版 59。承接 [R8-02](R8-02-local.md) 的双目录样板。仅验证已授权的单个工程，不代表通用安装版、持久化快照或 CD 验收。

## 真实执行

经授权在开发环境使用 `TestDevQueueDockerfile` 指定团队、成员和工程，经过 `RunProjectCI` 的权限、幂等和提交校验，不借用浏览器会话。两个目录分别创建一次 Run，均使用 `dev` 分支同一提交 `d892538f`，未向 Git 写入。Argo Workflows 在同一命名空间分别执行 build、publish；Harbor 标签回读摘要与工作流输出一致。

| 目录 | Run 前缀 | 镜像标签 | 清单 SHA-256 |
| --- | --- | --- | --- |
| `app-server` | `7988af65` | `rock-d892538f-7988af65` | `ca7ed0a8573842804682f90d44cc3e1a65ef722483e5e12eab71ef777984426c` |
| `push-server` | `ec0aff82` | `rock-d892538f-ec0aff82` | `e2db3921a2c94cb1ad1a3df012d20e061107f1597909691b3b3739fcb76bc25b` |

两条 `project_ci_runs` 均为 `succeeded`。平台仓库同步快照含两条标签，`artifact_origins` 均为 `available`。初次登记的二次核验因 GORM 锁定查询复用条件而误报 `REGISTRY_CHANGED`；修复后仅将这两条失败的 `artifact.discovered` 消息重新排队，核验器重新检查授权与仓库摘要后成功，未手工改写结果或重复推送。临时源码和推送 Secret、构建 PVC 已回收。业务 Deployment 仍各 1/1，未发布新镜像到应用。

## 开发环境前置条件

- 已有 Argo Workflows v4.1.8 CRD、默认 StorageClass、支持 NetworkPolicy 的网络、可用的 HTTPS 平台镜像仓库与团队命名空间授权。`dev/k3s/r8-ci.yaml` 仅用于本地：应用前核对 Kubernetes API EndpointSlice 的 IP 和端口，并将 controller 和 argoexec 镜像替换为本地可访问的同版本摘要。运行 `kubectl apply -n rock-dev -f dev/k3s/r8-ci.yaml`。不需要 Argo Server。
- 使用带摘要的 Rock 镜像。Helm 在原有开发参数上加 `--set-string dockerfilePilot.project=<工程UUID> --set-string dockerfilePilot.builder=<构建镜像>@sha256:<摘要>`。试点使用 `gcr.io/kaniko-project/executor:v1.23.2-debug`，本次使用 `dev/k3s/Dockerfile.ci-cache` 内置只读基础镜像缓存，构建上下文的 `data/` 为仅包含公开基础层的 Distribution 存储目录，不提交仓库。默认 Chart 不启用此试点，不负责安装 Argo。
- 在「工程项目 → 项目集成 → 运行CI工作流」选择已同步分支、提交、Dockerfile 目录、授权目标并填写镜像名。每次一个目录，目标标签为 `rock-<提交前8位>-<Run前8位>`。在「制品仓库」按标签检索，或从集成详情进入核验结果。工作流完成 1 小时后可清理，日志不是长期归档。

## 回归与限制

`check-source-draft.cjs`、`check-artifacts.cjs` 在 Chromium 使用模拟 API 验证交互；开发集群验证健康、就绪、13 个页面、49 个静态资源及 5 个匿名拒绝。真实触发使用开发演练入口，未用浏览器重复发布。Go 定向测试覆盖源码、CI、命令、HTTP、存储、制品及主程序。Helm lint 通过。

仅允许可信工程。执行器与控制器、Rock 使用不同服务账号。构建容器不挂载推送认证；发布容器只读获取镜像包。压缩上下文上限为 8 × 700 KiB，源码需仍可按提交取得。临时 Secret 不是持久化源码库。同命名空间、试点构建器和当前网络策略不构成不可信多租户隔离保证，未验证生产级准入、故障恢复及全新集群自动安装。
