# 开发环境镜像构建与版本保存

## 范围

在已登记的开发环境下，选择可见的不可变基础版本，提交新版本名称和公开 shell 安装脚本，由 Worker 制作镜像、发布至平台配置的 Registry，再保存不可变版本。可以在团队自定义目录中使用平台预置镜像作为基础；新版本继承基础版本的 IDE、SSH、运行用户、启动命令和 AI 工具声明。

这是开发环境定制，不是项目 CI。构建不检出项目，不访问 Workspace、代码卷、用户配置、SSH 私钥或模型凭据。脚本作为公开环境配置保存在平台数据库和 Operation 中，不能放入密码或 Token。基础镜像本身和脚本自行下载的内容由环境维护者负责；平台不声称能够自动识别这些内容中的秘密。

## API 与权限

```text
GET  /v1/teams/:team_id/development-environments/:environment_id/builds
POST /v1/teams/:team_id/development-environments/:environment_id/builds
POST /v1/development-environments/:environment_id/builds
```

POST body：

```json
{
  "source_version_id": "<visible immutable environment version UUID>",
  "name": "v1-custom",
  "script": "apt-get update\napt-get install -y --no-install-recommends jq\nrm -rf /var/lib/apt/lists/*"
}
```

写入遵守身份、显式 Team、有效成员关系和 Idempotency-Key 约定。团队环境由创建者 developer、Team admin 或显式 platform admin 维护；平台环境仅限 platform admin。基础版本只能来自目标 Team 或平台预置，平台目标不能依赖团队私有基础版本。读取需要有效 Team 和目录可见性，最近十条记录包含公开脚本。

受理事务保存 `development_environment.version.build` Operation、构建记录和 `environment_build.requested` Outbox。Operation 成功表示已受理，构建状态单独记录。每个环境同一时间最多一个 pending/running 构建；并发请求返回 409。已存在的版本名拒绝构建，完成时再次依靠版本唯一约束，防止构建期间人工登记同名版本。重放同一幂等键返回原 Operation，失败后使用新键再次提交。

## 执行与发布

Worker 使用 90 秒租约、每 30 秒续租以及数据库执行锁，单次最多 15 分钟。领取、观察和完成均校验租约令牌；旧 Worker 不能发布数据库结果。执行前和保存版本前均复核用户有效状态、团队权限、基础版本可见性及输出凭据当前资格。失去权限的重领事件只清理上一次遗留的专属临时资源，不运行脚本。

首版 Docker 适配器使用一个全新临时容器执行 `/bin/sh -eu -c <script>`，不是提交正在使用的 Workspace 容器。它不挂载宿主机路径、Docker socket、平台凭据或 Workspace 卷；有独立桥接网络、出网能力、2 GB 内存、1 CPU、512 PID 限额，不发布端口。关闭容器日志，原始输出不进入平台日志或 API；首版展示阶段和稳定错误码，不提供构建输出浏览器。

脚本以 root 运行，仅保留安装工具需要的 CHOWN、FOWNER、DAC_OVERRIDE、SETUID、SETGID capability。应将可复用工具安装在镜像文件系统，例如 `/usr/local/bin`；基础镜像声明的 Docker VOLUME 内容不会写入产物。

脚本退出 0 后，Docker 提交该专属构建容器的文件层，恢复基础镜像配置和声明的运行用户，附加构建所属标签。随后推送到管理员配置的 `ROCK_ENVIRONMENT_IMAGE_REGISTRY_PREFIX` 下；仓库名含运行 namespace 和目标环境 UUID，tag 含构建 UUID。API 和 Worker 配置相同前缀，构建记录固定受理时前缀；配置改变时拒绝重定向已有构建。用户不能指定输出仓库。团队构建可通过 `publish_credential_id` 显式授权自己的匹配 Registry 凭据，供本次发布及新版本后续拉取；Worker 仅在持有有效租约时解密，秘密只经 Engine 认证 header 使用。

发布结果使用 Registry manifest digest。Docker 未返回辅助 digest 事件时读取结构化 RepoDigests，不解析进度文案。保存的版本固定 `repository@sha256:...`，不绑定可变 tag。新版本与构建完成、Outbox 完成同事务提交。构建脚本失败或发布失败不产生环境版本，原版本和原 Workspace 保持固定。

中断后，在同一执行锁内先清理该构建的容器与网络；若已有匹配所属标签的候选镜像，复用候选并继续推送，避免重复运行脚本。首次生成候选之前中断则重新执行脚本。名称撞到非本构建资源时拒绝接管。临时容器及网络在成功、失败、取消时回收，容器匿名卷一起删除。清理失败明确记录错误。

## 使用与限制

Web 开发环境页提供基础版本选择、脚本、新版本名称、阶段与历史记录。成功后刷新版本列表，可继续做镜像契约检查，再使用新版本创建 Workspace；构建成功和契约检查通过是两个独立事实。

本地 Compose 的 workspace-runtime profile 增加 Registry，默认 `127.0.0.1:15000`，持久化镜像内容。API 和 Worker 配置 `localhost:15000/rock-environments`；这里的 localhost 指 Docker Engine 所在宿主机。Registry 不挂载 Docker socket，仅用于单机开发。该匿名 HTTP 仓库不能直接用于生产；正式环境应使用管理员管理的仓库、访问隔离和传输保护。私有基础镜像拉取及输出仓库认证推送已实现，详见[私有 Registry 设计](2026-10-30-private-registry-design.md)。

不支持 Dockerfile 上传、Workspace 自动快照、完整构建输出或 Dockerfile/BuildKit 缓存管理。新版本的 Registry 凭据来自显式发布授权，不继承基础版本凭据；平台预置构建不接受团队发布凭据。脚本中下载依赖若不固定版本，记录相同输入不保证重建得到相同 digest。候选镜像和 Registry 内容保留以供重领和版本复用；无引用制品回收尚未实现，权限或版本冲突后可能留下未入库产物。

迁移 `000012_environment_builds` 创建构建表，扩展审计类型。version_id 是预分配的结果 UUID，构建成功之前不存在相应版本。down 仅支持尚未写入构建命令的场景，不删除审计历史。

## 验证

自动测试覆盖创建者/管理员权限、幂等重放、脚本变更冲突、并行构建冲突、旧租约隔离、执行前/入库前权限撤销、版本名竞争、固定输入和原版本不变，以及非所属资源拒绝清理。

实际联调使用隔离 MariaDB、Registry、Docker Worker 和 Playwright：从 Web 提交脚本，确认发布 digest、产物内容、原镜像启动配置、代码与平台凭据排除、临时资源回收；对产物执行 IDE/SSH 契约检查并创建可用 Workspace；验证失败脚本不产生版本。隔离环境同时验证迁移 1–12 以及 10/11/12 down/up。
