# D1 施工单：从 Argo 输出到可验证制品

对应 REQ-01、02、12。以[任务表](backlog.json)的顺序和状态为准。每段独立交付。仅处理单镜像输出，禁止在这里顺手加入应用部署、前端迁移或 Kubernetes Workspace。

## D1-01 固定输出契约

1. 阅读 [Argo 结果解析](../../backend/internal/controlplane/projectci/argo.go)、[结果模型](../../backend/internal/controlplane/projectci/model.go)、[现有测试](../../backend/internal/controlplane/projectci/argo_test.go) 和 [两个工作流样例所在目录](../../dev/argo)。现有 `artifact_reference` 和 `artifact_digest` 为可选 Workflow 级输出；缺失或非法时当前解析可能丢弃整对字段。不能从日志推断镜像。
2. 先写表驱动测试，再补最小解析与分类。仅采信成功终态下唯一一对输出。示例 `registry.example.com/adcp/backend:build-42` 和 `sha256:` 加 64 个小写十六进制字符；用成熟 OCI 引用解析器，检查模块现有依赖。若引用自带 Digest 必须相等。拒绝 URL 凭证、控制字符、重复或不完整参数、非规范路径。冻结仓库主机、端口、允许的命名空间和仓库配置身份，不能把端口误作 tag。
3. 分类 `none / candidate / invalid`，CI 成功与制品可用分别展示；非法输出只保留安全原因码，不回显原始恶意内容。失败、取消、非终态不产出候选；旧 JSON 缺字段仍可读取。补一份有输出的示例，保留纯检查工作流。当前构建样例若走镜像已存在的跳过路径，也必须取得确切摘要或明确无制品。
4. 验收：合法、有端口、带 tag、带一致或冲突 Digest、空、缺一、重复、失败、取消、旧记录全部覆盖。本任务不发外部请求、不做迁移、不触发部署。

## D1-02 登记与去重

1. 检查 [迁移目录](../../backend/controlplane/migrations) 的最新序号，使用下一对 up/down 文件，不改已应用脚本。按[契约](contracts.md)建立制品、来源和核验工作记录，同步约束、Go 类型和测试 fixture。对历史记录默认不回填；有数据的 down 应拒绝破坏性降级。
2. 在 [ObserveProjectCI](../../backend/internal/controlplane/persistence/project_ci.go) 已有的有效租约事务内，加载可信 Run 的团队、工程、Commit、配置和团队工作流版本，校验候选与冻结仓库范围一致。合法候选幂等写入内容、来源及待核验事件，再完成原 CI 消息。无候选、越界或缺少可信快照只记录分类，不发送外部请求、不阻塞合法 CI 终结。
3. 写入错误必须整体回滚，重领可重试。唯一键冲突先核对已存内容；同 Run 输出冲突不允许覆盖。不同 Run 同 Digest 共享制品但各有来源。旧租约、跨团队引用、并发、故障注入用[现有 CI 测试](../../backend/internal/controlplane/command/project_ci_integration_test.go)扩展，同时用独立 MariaDB 检查真实约束和迁移。

## D1-03 核验与只读 API

1. 核验 Worker 只用授权团队仓库配置发起按 Digest 的请求。模板输出不能决定网络目标。按镜像引用匹配已配置的镜像分类、主机和命名空间，拒绝跨主机重定向，不向外部认证服务盲发凭证。配置重命名、指向变更或密钥撤销时不得隐式换源。
2. 读取有大小限制的清单原始字节核对摘要与媒体类型，区分不可达、鉴权失败、不存在和摘要不符。网络错误有界退避，拒绝类需人工修复。保存核验时间；发布前再次确认。仓库不可用不回写 CI 结论。租约过期不得写结果。
3. 在 [router.go](../../backend/internal/controlplane/httpapi/router.go) 增加团队制品列表与详情，按[契约](contracts.md)做分页和授权。使用隔离测试 Registry 或 HTTP 测试替身覆盖摘要不符、删除、凭证失效、超时、访问越权；检查响应和日志无密钥。

## D1-04 开发者可追溯路径

在 [项目 CI](../../backend/internal/controlplane/web/assets/project-ci.js) 与 [制品仓库](../../backend/internal/controlplane/web/assets/artifact-registry.js) 增加相互跳转。展示仓库、镜像、可复制完整摘要、短 Commit、CI Run、验证结论和不可发布原因。仓库浏览与已登记制品明确分开。登录后用两个团队验证筛选、刷新、切换、空状态、权限、失效数据和旧请求晚到；无制品的成功 Run 保留日志入口。

## D1-05 单制品验证

为团队受信任验证工作流固定定义版本和参数，输入为已核验的 `repository@digest`，不能检出浮动分支重新构建。执行策略限定命名空间、服务账号、时限和清理，复用 Argo 客户端而不混用构建记录。按来源追加验证记录，在项目验证页查看结果、步骤和证据。失效、失败、无结论、撤权均不得放行。使用一条通过和一条失败的隔离工作流验收。

### 运行配置

平台维护者通过 `ROCK_VERIFICATION_POLICIES_FILE` 指定只读 JSON 文件。未配置时，项目仍可浏览来源，不能提交验证。Helm 支持通过 `verificationPolicyConfigMap` 挂载 `policies.json`。策略启动时读取，更换策略时递增 `version`，使用新名称的 ConfigMap 触发滚动更新。所有 API 副本应使用同一份策略。

下例中的 UUID 和镜像摘要均为占位值。每个工程只配置一项，`valid_hours` 允许 1 到 720 小时。

```json
[
  {
    "team_id": "11111111-1111-4111-8111-111111111111",
    "project_id": "22222222-2222-4222-8222-222222222222",
    "version": 1,
    "verifier": "registry.example.org/trusted/verifier@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "valid_hours": 24
  }
]
```

工作流使用系统 Argo 配置中的命名空间，服务账号固定为 `rock-verifier`。该账号需具备执行器所需的最小权限以及拉取验证器镜像的权限。验证器由平台维护者提供，支持非 root 运行。私有仓库的只读访问由隔离环境提供，平台不会把 CI 的 Secret 作为参数传入。不要给业务构建任务修改验证工作流或验证结果的权限。

控制面生成单步骤 Workflow。验证器执行 `/verify <registry/repository@sha256:...>`，对精确镜像执行项目检查。成功时将原样输入写入 `/tmp/verified-image`，不附加换行，并以 0 退出。检查失败时返回非零退出码并保留输出文件，便于区分检查失败与执行器故障。Argo 通过 `verified-image` 全局输出返回被验证镜像。成功结论要求工作流、唯一 Pod 和目标输出均匹配。工作流时限 600 秒，完成一小时后清理。控制面从受理起最多观察 15 分钟，保存最近的步骤状态、工作流 UID、策略摘要、镜像、结束时间和通过有效期。

`verifications` 中每次验证独立成行，同时作为持久任务队列。提交时操作和待处理行同事务落库，Worker 按租约读取。重试先按确定名称查询，已记录 UID 的工作流消失后停止采信。策略、授权、Registry 版本、Argo 配置及主体变化均阻止沿用通过结论。详情返回每条来源最近一次验证，历史记录可按验证 ID 查询。此处结论仅覆盖项目验证，后续部署仍需重新核验仓库并执行环境策略。

## 验证与回退

仓库根目录执行 `make controlplane-test`、`make controlplane-build`。开发时在 `backend/` 内先跑 `go test ./internal/controlplane/projectci ./internal/controlplane/command ./internal/controlplane/persistence ./internal/controlplane/httpapi`。涉及租约和事务再跑 `make controlplane-race`。按[实施计划](implementation.md)补数据库、浏览器和真实依赖证据。

回退优先停用新增核验消费者和入口，保留已登记数据与待处理事件。迁移先验证旧版可读，未确认旧消费者兼容新增事件前不得回滚二进制。不要删除原 CI 记录或对现有业务库直接执行 down。
