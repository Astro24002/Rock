# Rock 自动发布

入口：[Release Rock](https://github.com/Astro24002/Rock/actions/workflows/release.yml) · [工作流源码](../../../.github/workflows/release.yml) · [GHCR 发布脚本](../../../dev/release/publish-oci.sh)。仅处理 Rock 自身版本，不接入业务 CI 或任何集群。无需配置个人访问令牌。

| 触发方式 | 产物及权限 |
| --- | --- |
| 普通分支推送 | 不运行 |
| `main` 手动 `verify` | 只读构建、Go 测试与竞态检查、前端构建、Helm 契约、镜像导入和校验。Actions 临时附件保留 5 天，不写 GHCR 或 Release |
| `main` 手动 `mirror-v0.3.0` | 仅补传已发布的 0.3.0。按固定校验清单摘要复核原附件；不重建、不发布新 Release |
| 新建正式 `vX.Y.Z` 标签 | 只读构建通过后，用独立的 `packages: write` 任务发布并拉回核验；最后用 `contents: write` 创建 GitHub Release，附 Chart、Linux amd64 镜像和 `SHA256SUMS` |

## 操作步骤

1. 将 `charts/rock/Chart.yaml` 的 `version`、`appVersion` 更新为同一个无前缀版本，准备 `docs/rock/releases/vX.Y.Z.md`。核对版本相关测试、安装示例及变更验收记录。合入 `main`。
2. 在仓库根目录执行 `gh workflow run release.yml --ref main -f mode=verify`。检查 Actions 日志、下载附件并运行 `sha256sum -c SHA256SUMS`。试跑不能替代升级演练和发布授权。
3. **正式发布需单独确认。** 在已审核的 `main` 提交上创建新标签并只推送该标签。标签必须匹配 Chart 版本，且提交必须属于 `origin/main` 的历史。不要移动或重复使用发布标签。
4. 确认 GitHub Release、三个附件和两个 GHCR 包均可访问。新包需单独检查可见性。没有 `latest` 镜像依赖；核对明确的版本。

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

2026-12-22：[0.3.1 只读试跑](https://github.com/Astro24002/Rock/actions/runs/50981773300)通过，未推送标签；[0.3.0 补传](https://github.com/Astro24002/Rock/actions/runs/50982653722)通过。Helm 3.18.6 直接推送时在写入标签阶段收到 404，现用 ORAS 按 Helm 媒体类型直接写入版本标签，再以 Helm 拉回比对。原 Release 保持不变。正式创建 Release 的任务留待首次获准打标签执行。

已匿名拉取 [v0.3.0](v0.3.0.md#安装与校验) 的两个公开包。Chart 与 Release 附件逐字节一致，镜像配置和全部 5 层与原归档一致。各摘要用途如下：

| 核验对象 | SHA-256 | 用途 |
| --- | --- | --- |
| `charts/rock:0.3.0` OCI 清单 | `c1eba913269e16e419eadf6482f72419971374ca454cd0ccc32c81256669a392` | 对照 `helm pull` 输出的 `Digest` |
| `rock-0.3.0.tgz` 文件 | `765a3a52d655f990eb724f9be4c25370d9e2742de67b6eb700bd06c3f78a15f8` | 对照 `sha256sum rock-0.3.0.tgz` |
| `ghcr.io/astro24002/rock-server:0.3.0` 镜像清单 | `7a00b8093f3e75dc7a52457e54a56ba677fa1bc1f0e46c9825948eb1f31d1b48` | 加 `sha256:` 前缀后可用于该 GHCR 镜像的 `image.digest` |

镜像转存到其他仓库后重新核对目标仓库清单摘要。`SHA256SUMS` 校验的是发布附件，不用于设置 `image.digest`。
