# 私有 Git 仓库与开发空间代码准备

日期：2026-10-30。范围：项目授权、固定 Commit 的 HTTPS Git 拉取与开发空间接入。

## 产品行为

管理员在“服务凭据”登记自己的 Git HTTPS 凭据，再在“工程项目 → 项目配置 → 仓库访问授权”选择该凭据，明确授权本项目开发成员创建空间时使用。绑定只保存授权，不访问远端、不表示账号权限或仓库连通性已验证。

创建 Workspace 时仍提供来源分支、完整 Commit 和工作分支。Worker 拉取该分支，确认目标 Commit 存在且是所拉取分支的祖先，再检出目标 Commit。分支前移不改变请求的代码版本。成功后可通过现有 Web IDE / SSH 入口开发。

IDE 内的 Git 命令不会自动继承平台认证；工作区准备不提供持续 fetch/push 代理、Git SSH 私钥托管、子模块或 Git LFS 认证。项目级“代码仓库”页现已另行提供只读 HTTPS 分支、提交、目录和文本文件浏览，复用项目绑定的凭据；它读取远端已提交代码，不读取开发空间中的未提交内容。权限、快照及读取上限见 [后端说明](../../../backend/README.md#commands)。

## 授权与快照

Project 增加可空的 `repository_credential_id`；Workspace 创建时复制该引用。项目的仓库 URL 当前不可修改，原有 Commit、镜像版本和持久卷保持固定。

```text
PATCH /v1/teams/:team_id/projects/:project_id/repository-credential
{"expected_version":1,"credential_id":"<UUID>"}
```

解除绑定显式发送 `"credential_id":null`，省略字段返回 400。命令遵循现有幂等规则，并与默认环境配置共用 Project `config_version`。过期版本返回 `409 CONCURRENT_MODIFICATION`。Operation 为 `project.repository_credential.update`，Outbox 为 `project.repository_credential_updated`，聚合仍是 Project。

绑定需要 Team admin 或显式平台管理作用域。所选凭据必须属于调用者、属于同一 Team、未撤销、用途为 Git HTTPS，并匹配仓库规范化 HTTPS origin（协议、主机、端口）。凭据 Owner 必须是 active User 和有效 Team developer/admin。管理员可以解除项目绑定，但不能替其他成员授权其私人凭据。Web 只列出自己的匹配凭据，并要求勾选授权范围。

Project 绑定是一项项目范围的使用授权，不授予明文读取权，也不授予 Team viewer 创建空间的能力。有效 developer/admin 创建自己的空间时可复用该授权，无需得到凭据明文。操作审计保留授权主体。

Workspace 固定创建时的凭据引用，避免以后改绑给旧请求注入新凭据。Worker 消费前要求当前 Project 绑定与该快照一致，并检查用户、Team、Workspace Owner、凭据 Owner 的当前资格及凭据状态。改绑/解绑后，尚未准备的旧空间以 `WORKSPACE_REPOSITORY_BINDING_CHANGED` 失败，使用当前配置新建空间即可；历史公开空间不会被追溯注入凭据。

## 内部消费接口

Worker 可读取与 API 相同的 keyring；Gateway、用户镜像、镜像构建仍不接收主密钥。凭据存储 API 保持元数据查询，不增加明文 HTTP 接口。

`WorkspaceGitCredentials.Load` 仅接受实际 Workspace create 事件的当前租约。事务内核对事件类型、Workspace、租约 Token 和到期时间，再检查绑定、来源 origin 与人员资格，最后解密指定凭据。不存在按用户请求 UUID 任意取秘密值的消费接口。暂停、恢复、回收不调用该接口。

撤销或成员失效阻止后续消费；已经交给一次 Git 请求的认证不能收回。已准备的代码不会因为供应商凭据撤销而删除，已有空间暂停/恢复不重新认证、不重拉代码。撤销供应商端令牌仍由供应商处理。

## 可信 Git 临时容器

用户自定义开发镜像不接收仓库秘密值。私有代码准备使用管理员配置的 `ROCK_WORKSPACE_GIT_HELPER_IMAGE`。Worker 在使用前解析该镜像到 Docker 内容 ID，再按该 ID 创建专属容器；该配置不由用户 API 设置。生产部署可直接配置固定 digest。示例镜像来自 `dev/git-helper/Dockerfile`，包含 Git、CA 证书和必要的 shell/file 工具。

临时容器使用只读根文件系统，挂载目标代码卷；`/run/rock-git` 为 64KiB tmpfs，`/tmp` 为最多 1GiB tmpfs，用于独立 Git 仓库。继续使用 1 CPU、2GiB 内存、512 PIDs、受限 capabilities 和 no-new-privileges，不发布主机端口，不接收 Docker socket。私有仓库及检出数据需要容纳在临时目录限制内。

执行流程：

1. 建立并启动可信容器，清理该 Workspace 遗留的旧 Git 临时容器。
2. 持当前租约复核授权并解密；经 Docker Exec 的标准输入，把临时 Git 配置写入 tmpfs。命令参数只有固定脚本和字节长度。
3. 配置中的认证 Header 按完整仓库 URL 限定。Git 只允许 HTTPS、验证服务端证书、禁止 HTTP 重定向，禁用 credential helper、hooks、模板及递归子模块拉取。
4. 在独立临时仓库中拉取并校验固定 Commit，不读取已有 Workspace Git 配置进行带认证的网络请求。
5. 删除 tmpfs 中的认证配置，再检出和复制干净仓库到代码卷，最后写来源 Commit 标记并设置卷 Owner。
6. 删除临时容器和 tmpfs。清理失败则不启动 IDE；成功后才进入原有 Workspace 环境启动与就绪检查。

认证不进入 Docker Env、argv、Labels、容器日志、`.git/config`、持久卷、Operation、Outbox 或运行状态。临时容器日志驱动设为 `none`；HTTP 响应和运行失败只暴露稳定错误码。Docker 故障诊断记录方法、资源路径和状态码，不记录请求内容或 daemon 详情。

重试时若已有来源 Commit 标记且仓库 URL 相同，则保留原代码和用户修改。复制被异常中断、目标卷非空且没有完整标记时拒绝覆盖，保留现场；本轮不自动删除或重置该目录。容器异常退出、Worker 失去租约或停止时尽力清理；新的执行回收该空间遗留的、归属可验证的 Git 临时容器。

## 部署与兼容

迁移 `000014_project_git_credentials` 增加两处引用及外键，扩展 Operation/Outbox 类型约束。旧 Project/Workspace 引用均为 null，继续使用原有公开 Git 流程。回滚仅适用于尚无本轮授权审计的状态，不能清理历史来强行回滚。

本地 Compose 的 runtime profile 构建 `rock-git-helper:local` 并运行一次空操作，Worker 等待镜像准备完成后使用。keyring 只读挂载给 API 和 Worker，Gateway 不接收。未设置 helper 时只有私有准备失败，不影响公开仓库和既有空间的生命周期操作。私有 Git 使用仍要求 Worker 配置有效 keyring；轮换需同步并重启 API 和 Worker。

内部 CA 通过可信 helper 镜像安装；不提供关闭 TLS 验证的用户选项。凭据 Endpoint 和项目 URL 都要求 HTTPS，禁止 URL 内嵌认证信息。

## 验证

Go 测试覆盖自己的凭据授权、他人凭据拒绝、origin/端口隔离、配置版本冲突、Workspace 快照、当前租约、凭据 Owner 失效、解绑及撤销。

`dev/controlplane/check-private-git.cjs` 创建独立 MariaDB schema、临时 TLS Git 服务、临时可信 CA 镜像和有命名空间标签的 Docker 资源。验证真实认证、分支前移后仍检出指定祖先 Commit、非分支 Commit/错误密码/不可信 CA 拒绝、重定向不跟随、改绑及排队撤销失败、已有空间暂停恢复、代码卷及日志不含秘密值、临时资源清理，以及桌面/手机授权表单和真实 code-server 入口。结束时移除自己的数据库、镜像、容器、网络和卷。

Git 配置行为依据 [git-config](https://git-scm.com/docs/git-config) 和 [Git credentials](https://git-scm.com/docs/gitcredentials)。
