# 模型供应商与 Workspace 运行时接入

日期：2026-10-30

## 范围

模型供应商属于开发环境相关能力，不引入业务 Task、在线 Agent 调度或新的一级研发流程。用户在 Web IDE 或 SSH 中运行镜像预装的 Codex / Claude Code，平台管理其供应商配置、凭据授权和兼容性检查。

模型凭据沿用 `model_api_key` 加密存储。供应商和模型配置均为团队内的个人资源；管理员不能借用其他用户的密钥。轮换 Endpoint、凭据、模型、CLI 或镜像时创建新的配置，保留原检查记录。

## 对象和接口

| 对象 | 固定内容 |
| --- | --- |
| ModelProvider | Team、Owner、名称、协议、认证方式、凭据 ID 和该凭据的 HTTPS Endpoint |
| ModelBinding | Provider、环境版本 ID、工具、精确 CLI 版本、模型标识 |
| ModelCheck | Binding、请求人、阶段、布尔结果、稳定错误码、时间 |

接口统一位于 `/v1/teams/:team_id`，查询仍要求有效团队上下文，命令仍要求幂等键。命令通过当前权限检查、Operation 审计和 Outbox 事务提交。

- `GET/POST /model-providers`
- `GET/POST /model-bindings`
- `GET/POST /model-bindings/:binding_id/checks`
- 创建 Workspace 增加可选 `model_binding_id` 和 `authorize_model_credential: true`。

只有当前用户拥有、环境版本精确匹配、凭据当前有效且最新检查通过的配置才能被选用。替别人创建的空间不能携带创建者的模型密钥。未选模型的原有 Workspace 流程不变。

## 工具适配

Codex 使用自定义 `rock` Provider、`wire_api = "responses"`、`requires_openai_auth = false`、`supports_websockets = false`，通过 `env_key` 从子进程环境读取密钥。API Endpoint 通常包含 `/v1`。模型、Endpoint 和 Provider 设置通过明确的 CLI 配置覆盖传入，不修改用户已有的配置文件。

Claude Code 使用 `ANTHROPIC_BASE_URL`，支持 `ANTHROPIC_API_KEY` 或 `ANTHROPIC_AUTH_TOKEN`。其 Endpoint 是 SDK 服务根地址，协议请求追加 `/v1/messages`。启动时清除继承的另一套供应商凭据，固定 `--model`，关闭非必要外部流量。

适配以官方配置为依据：[Codex 配置参考](https://learn.chatgpt.com/docs/config-file/config-reference)、[Claude Code LLM Gateway](https://code.claude.com/docs/en/llm-gateway)。供应商仍需通过实际能力检查，兼容协议标签本身不代表通过。

## 异步检查

用户必须单独确认检查授权。Worker 在选定的固定镜像中创建临时容器和独立网络，不挂项目代码、持久卷、Docker socket，也不发布端口；禁用容器日志、删除 Linux capabilities、限制 CPU / 内存 / PID。

检查依次执行：

1. CLI `--version` 与 Binding 精确匹配。
2. 携带密钥完成普通请求。
3. SSE 正常终止，并调用无副作用的 `rock_echo`，参数必须匹配探针值。
4. 提交工具结果后获得正常响应。
5. 缺失参数收到 400 或 422。
6. 使用同一套启动适配运行真实 CLI，生成探针回复并确认成功终止事件。
7. 删除检查容器和网络。

检查只保存布尔结果和允许列表内的错误码，不存模型文本、SSE 内容、供应商错误正文或 CLI 输出。HTTPS 证书必须有效，不跟随重定向。私有 CA 由镜像维护者安装到实际 CLI 使用的信任链中，平台不提供关闭 TLS 校验选项。

执行使用 3 分钟租约和 2 分钟总执行上限，清理最多 25 秒。数据库执行锁串行化重领任务；加载、解密、进度与完成写入均检查当前租约。过期 Worker 无法完成新一轮检查。失败和成功记录都释放活动检查唯一约束。

## 空间注入

模型是可选能力。创建时要求最新检查通过；Worker 在创建和恢复时重新检查权限及凭据。密钥通过 Docker Exec stdin 交给平台静态探针，在 `/run/rock-model` tmpfs 中原子创建 0600 配置文件。写入不跟随软链接，不将秘密值放进 Docker Env、命令参数、Labels、Git、镜像或审计。

空间中的 `rock-ai` 启动所选 CLI。密钥只进入其子进程环境；已有 CLI / 用户配置文件保持独立。CLI 更换模型或供应商的启动覆盖参数会被拒绝。此启动器用于配置选择，不是针对空间所有者的安全隔离机制。

暂停清空 tmpfs；恢复时重新授权并注入。凭据不可用时，空间仍可进入 IDE / SSH，模型状态显示 `MODEL_CREDENTIAL_UNAVAILABLE`，不影响代码访问。`model_ready` 表示这次运行已配置，不代表供应商持续在线。

用户授权的镜像和空间进程能够读取其模型密钥。平台撤销会删除保存的密文并禁止后续注入，但无法召回已经交给进程的密钥或用户另行保存的副本；立即撤销上游调用权需要在模型供应商侧使密钥失效。

## 数据库与验证

迁移 17 新增三张模型表和 Workspace 可空 Binding 引用，扩展 Operation / Outbox 类型。回滚在任何删除前检查配置、空间引用和审计记录；有记录时拒绝回滚。

Go 测试覆盖协议往返、无效返回、重定向、秘密脱敏、启动配置、所有者隔离、幂等、租约、精确镜像版本和撤销。`dev/controlplane/check-models.cjs` 使用隔离 MariaDB、专用 TLS 模拟供应商、真实本地 CLI 二进制、临时 Registry 和真实 Workspace 验证完整链路，不使用付费密钥。模拟供应商验证适配器的协议行为；实际第三方供应商仍需用户在工作台逐个检查。

首版不提供运行中更换 Binding、团队共享模型密钥、模型额度分配、会话观测或 AI 自主调度。
