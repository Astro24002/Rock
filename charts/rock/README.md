# Rock Helm Chart

本分支 [Chart.yaml](Chart.yaml) 为 [0.6.0-rc.1 预发布版](../../docs/rock/releases/v0.6.0-rc.1.md)（Schema 72）。[0.5.0 正式版](https://github.com/Astro24002/Rock/blob/v0.5.0/charts/rock/README.md) 使用 Schema 69。使用单集群 InCluster 身份，**默认创建 ClusterRole 和 ClusterRoleBinding**，包含集群范围的 Namespace 删除和工作负载写权限。只适用于受控集群。安装前先读[服务账号和权限](#服务账号和权限)；从 Schema 58 升级必须先完成[离线检查和迁移](../../docs/rock/r5-acceptance.md#从-040-升级)。

使用历史包时按对应标签的说明安装：[v0.4.0](https://github.com/Astro24002/Rock/blob/v0.4.0/charts/rock/README.md)、[v0.4.1](https://github.com/Astro24002/Rock/blob/v0.4.1/charts/rock/README.md)。不要混用不同版本的 Chart、镜像和 values。

历史策略默认每个资源 10 条、最多 14 天、删除后最多 7 天。从 Schema 57 升级时，仅 `5/14/7` 这一组旧值会改为 `10/14/7`。此前手动保存的同值策略无法与旧默认值区分，如需保持 5 条，请在升级后重新保存。

**从 v0.3.1 内置 MariaDB 13.1.2 升级时，先按[迁移手册](#从-v031-内置库迁移)将数据恢复到新的 12.3.2 卷，禁止原地降级。** 使用外部库的实例保留 `mariadb.enabled=false`。

新装由 `rock-server:80` Service 直连 Go 进程的 8090 端口。一个单副本 Deployment 提供 Web、API、项目 CI、制品核验、联合验证、部署与观测控制器，无内置 NGINX。以下示例的发布名和命名空间均为 `rock`。

Pod 通过 `kubectl.kubernetes.io/default-container` 指定主容器。`kubectl -n rock logs deployment/rock-server` 默认读取 `server` 日志；查看迁移日志时指定 `-c migrate`。旧版兼容模式的默认容器为 `api`。

项目验证和联合验证默认关闭。按[运行配置](../../docs/rock/artifact-plan.md#运行配置)准备现有 ConfigMap 的 `policies.json` 和 Argo 服务账号后，使用 `--set verificationPolicyConfigMap=rock-verify-v1` 启用。策略变更时使用新的 ConfigMap 名称。先完成迁移 45 及所有控制器升级，再按[联合验证](../../docs/rock/operations.md#测试部署联合验证)配置测试绑定的专用验证器。

`directDeployments` 默认 `false`，只开放部署、恢复、维护预演和记录查询。核实本集群归属、Namespace UID、服务账号权限和验证器后，才可在隔离环境用 `--set directDeployments=true` 启用非生产直接部署、历史恢复、滚动重启和扩缩容。此开关也启动后台消费，重新启用时会继续核对未结动作。维护和已有副本数调整还需要在目标命名空间 `list horizontalpodautoscalers.autoscaling`。生产环境审批在团队内单独授权，批准不会开启生产执行。

`runtimeObserver` 和 `runtimeLogs` 独立控制采样与日志，均默认关闭。采样在只读预演的权限上需要目标命名空间内的 ReplicaSet、Pod 列表权限；日志另需 `get pods/log`。关闭应用开关不会缩减 SA 的 RBAC 权限。当前只适用于单副本及隔离测试环境，参见[运行数据](../../docs/rock/operations.md#运行数据)。

`telemetry.prometheusURL`、`telemetry.lokiURL`、`telemetry.alertmanagerURL`、`telemetry.jaegerURL` 为空时分别停用对应查询。填写受信任的 HTTPS 基地址，不带用户信息、凭证或查询串；身份认证交给受控网关，采集侧必须提供三个范围标签，Jaeger 另需组件标签。`runtimeLogs` 不控制 Loki。参见 [D6 接入与观测](../../docs/rock/operations.md#d6-接入与观测)。

新装默认部署单实例 MariaDB，也可接入自有 MariaDB。两种模式都需要集群可拉取的镜像和预先创建的 Secret。Argo Workflows 由平台管理员另行接入。当前 Docker Workspace Worker 和 Web IDE / SSH Gateway 需要单独部署，此包不会挂载 Docker Socket 或创建用户工作区 Pod。

## 准备镜像

以下候选版使用 **Schema 72**，正式版 v0.5.0 使用 Schema 69。请配套使用同版本 Chart 和服务镜像，升级前阅读[原地升级](#原地升级)：

```bash
VERSION=0.6.0-rc.1
helm pull oci://ghcr.io/astro24002/charts/rock --version "$VERSION"
CHART=./rock-$VERSION.tgz
IMAGE=ghcr.io/astro24002/rock-server
```

如需从源码构建，从包含迁移 72 的同一源码版本构建开发镜像，使用本地 Chart，将 `IMAGE` 换成集群可达的仓库：

```bash
CHART=./charts/rock
VERSION=$(helm show chart "$CHART" | awk '/^version:/ {print $2}')
IMAGE=registry.example.com/rock/rock-server
docker build -f backend/Dockerfile.controlplane --build-arg ROCK_VERSION="$VERSION" -t "$IMAGE:$VERSION" .
docker push "$IMAGE:$VERSION"
```

使用 [GitHub Release 附件](https://github.com/Astro24002/Rock/releases) 时，选定 `VERSION`，校验 `sha256sum -c SHA256SUMS`，执行 `docker load -i "rock-server-$VERSION-linux-amd64.tar.gz"`。设置 `CHART=./rock-$VERSION.tgz` 和 `IMAGE=rock-server`；如需推送到集群可达的仓库，先将 `IMAGE` 改为目标仓库，再执行 `docker tag "rock-server:$VERSION" "$IMAGE:$VERSION"` 和 `docker push "$IMAGE:$VERSION"`。

建议传 `--set-string image.digest=sha256:...` 固定目标仓库返回的镜像清单摘要，不能使用 Chart 或镜像压缩包的文件校验值。`image.tag` 与 `image.digest` 不可同时指定，服务、迁移和初始化共用同一镜像。

## 开发版源码快照

自 `0.6.0-dev.2` 起可用。默认关闭，不创建或挂载源码 PVC，也不设置 `ROCK_SOURCE_ROOT`。在安装或升级命令中加入 `--set sourceSnapshots.enabled=true`，仅主容器读写 `/var/lib/rock/sources`，环境变量指向同一路径。保持单副本 `Recreate`，禁止手动扩容或启用 HPA。不要向构建 Pod 共享该卷。

- 默认用集群默认 StorageClass 创建 `<release>-source-snapshots`（`ReadWriteOnce`、`5Gi`），容量可用 `--set sourceSnapshots.size=10Gi` 指定。Helm 标记 `helm.sh/resource-policy: keep`，停用或卸载后保留；该标记不防止删除命名空间，也不能代替备份。
- 使用已有卷或重新挂载保留卷时，另加 `--set-string sourceSnapshots.existingClaim=rock-source-snapshots`。Chart 不创建、调整或管理该 PVC。确认同命名空间、专卷专用、UID/GID 65532 可写，禁止与数据库或其他实例共用。

从 `0.5.0`、`0.6.0-dev.1`（Schema 69）或 `0.6.0-dev.2`（Schema 71）升级前，停止写入、排空任务、停旧服务并等待 Pod 退出，核实库版本及 `dirty=0`。成套备份数据库、密钥环、配置和已有源码卷。使用匹配的镜像与 Chart，复核 `--reset-values` 参数并设置 `bootstrap.enabled=false`，升级后核实 Schema 72 和 `dirty=0`。跨版本迁移禁止 `--atomic` 或直接回滚；失败时在隔离环境成套恢复原版本。内置库使用 `databaseRestore=true` 时先关闭快照，待导入完成后再随服务启动接入匹配的源码卷。

### 可选的 S3 快照存储（开发分支）

需要包含 S3 适配器的新 `rock-server` 镜像；不要用旧 `dev.2` 二进制配合新 Chart。仅对 Git 快照生效，构建输出卷不变。`sourceSnapshots.size` 在此模式下为临时 `emptyDir` 上限。默认关闭，现有 PVC 不自动搬迁。

外部 S3：预置专用私有桶和应用 Secret（键 `access-key`、`secret-key`），只允许对 `sources/v1/*` 执行 GetObject、PutObject。目标必须支持 path-style、SigV4 和 `If-None-Match: *` 条件写入。

```yaml
sourceSnapshots:
  enabled: true
objectStorage:
  enabled: true
  endpoint: https://s3.example.org
  region: us-east-1
  bucket: rock
  existingSecret: rock-s3-client
```

内置 MinIO：先按[子 Chart 说明](charts/minio/README.md)启动实例并初始化桶和应用账号，再使用上面的参数，**移除 endpoint**，保留 `minio.enabled=true` 和已审核的子 Chart 配置。内置模式只开放集群内 HTTP，需支持 NetworkPolicy 的网络插件；需要链路加密时使用外部 HTTPS 服务。应用 Secret 不得使用 MinIO 管理员凭证。凭证轮换后重启对应 Pod。

切换 PVC、S3 地址或桶前，排空构建、停止快照写入、成套备份数据库和内容，先禁用 `sourceSnapshots.enabled` 和 `objectStorage.enabled`。根据 `git_snapshots` 将 `<id>/{source.tar,manifest.json}` 与桶内 `sources/v1/<team_id>/<project_id>/<id>/{source.tar,manifest.json}` 一一对应，核对两个文件的 SHA-256 与行内 `archive_hash`、`manifest_hash`，验证后再启用目标配置。没有自动迁移；保留原存储直到恢复演练通过。联机升级检查阻止直接改变已启用快照的 S3 地址或桶，离线渲染及直接回滚不提供此保护。

### 可选的 CI 上下文传输（开发分支）

仅用于已配置 `dockerfilePilot` 的可信工程，需要包含 `ci-fetch` 的镜像和[试点控制器及网络策略](../../dev/k3s/r8-ci.yaml)。与 `objectStorage` 独立：原始 Git 快照可继续使用 PVC，镜像归档仍通过本次 Workflow 的临时 PVC 交接。默认关闭，已有 Run 保留原传输模式。切换桶、地址、账号或停用之前先排空任务。

```yaml
ciStorage:
  enabled: true
  endpoint: "" # 内置 MinIO；外部 S3 必须填写 HTTPS 源地址
  region: us-east-1
  bucket: rock-ci
  existingSecret: rock-ci-transfer
```

预置独立的私有桶、账号及 Secret（`access-key`、`secret-key`），仅授予 `runs/v1/*` 的 GetObject、PutObject、DeleteObject，配置此前缀 1 天过期兜底。要求支持条件写和预签名 GET；服务和构建 Pod 必须能访问同一域名。内置 MinIO 增加仅匹配试点工程构建 Pod 的 9000/TCP 放行规则，DNS、Kubernetes 和基础镜像出站依赖试点网络策略。不要把根账号或快照账号交给 CI。

Rock 仅上传方案指定目录（压缩后上限 64 MiB）。受信初始化容器用有效期 20 分钟的单对象 GET 地址下载并校验 SHA-256，构建主容器只读挂载结果。该地址在有效期内可重复读取，必须像凭证一样保护；不要给团队读取平台安装空间 Secret 的权限。正常结束删除对象和临时 Secret，异常遗留分别依靠桶过期策略和 Workflow TTL 回收。

## 开发版流水线模板

`pipelineTemplates.enabled=true` 默认关闭。仅在已安装 Argo Workflows CRD、试点 Controller、执行身份和隔离策略的专用命名空间启用。需要 `sourceSnapshots.enabled=true`、`ciStorage.enabled=true`、`dockerfilePilot.project`（可信项目 UUID）、`dockerfilePilot.builder`（按 Digest 固定的兼容构建器，包含 `/busybox/sha256sum`）以及按摘要指定的开发镜像。使用现有 `rock-ci` Controller 实例，不安装 Argo Server。每个命名空间只支持一套此模板。

Chart 发布[一套 DAG 和四个组件](files/pipelines)，`rbac.create=true` 时增加仅可 GET 这五个名称的 Role 和绑定。关闭时需自行提供相同的读取授权。仅可信平台管理员可写入这些资源。不要原地修改已发布版本；更改前排空运行。已保存的模板摘要不符时需重新审核并保存新版本。关闭此选项会卸载模板，先停止新投递并等待在途任务完成。

新模板将受信下载移到单独步骤，源码压缩包和镜像分别使用每次运行独享的 128Mi、2Gi 临时卷，不挂载完整源码快照 PVC。旧版流水线仍沿用原有执行逻辑。Schema 72 不会把历史执行自动标为模板运行。

## 准备数据库和密钥

| 安装场景 | `mariadb.enabled` | 必须预置的 Secret |
| --- | --- | --- |
| 新装，使用内置库 | `true`（默认） | `rock-secret`、`rock-mariadb-auth` |
| 使用自有库、从 v0.3.0 及更早版本升级 | `false` | `rock-secret` 或原实例的配置 Secret |
| 已发布的 v0.3.0 | 仅外部库，无此开关 | `rock-secret` 或原实例的配置 Secret |

**已有 Rock 数据库必须复用原来的 `credential-keyring.json`**，否则无法解密已保存的凭证。仅在新库首次安装时生成并安全备份密钥文件。以下 Bash 命令使用仓库外的受保护目录，命名空间已有时跳过创建。

```bash
SECURE=/secure/path
umask 077
mkdir -p "$SECURE"
kubectl create namespace rock
if [ ! -e "$SECURE/credential-keyring.json" ]; then
  printf '{"active_key_id":"v1","keys":{"v1":"%s"},"idempotency_key":"%s"}\n' \
    "$(openssl rand -base64 32)" "$(openssl rand -base64 32)" > "$SECURE/credential-keyring.json"
fi
```

### PostgreSQL（开发预览）

开发分支提供 [Rock 自维护 PostgreSQL 子 Chart 和离线导入手册](charts/postgresql/README.md)。内置新装设置 `mariadb.enabled=false,postgresql.enabled=true`；外部 PostgreSQL 需关闭两个子 Chart 并指定 `externalDatabase.engine=postgresql`。仅支持匹配的开发镜像。不要在现有 MariaDB Release 上直接切换引擎。

### 内置 MariaDB（默认）

Rock 内置的是 Bitnami 子 Chart，不要求集群预先安装数据库 Operator。[MariaDB 官方企业版 Helm 仓库](https://operator.mariadb.com/index.yaml)提供的是 [Enterprise Operator 及其 CRD](https://mariadb.com/docs/tools/enterprise/mariadb-enterprise-operator/installation/helm)，不是独立数据库 Chart。[开源 mariadb-operator 的 mariadb-cluster](https://github.com/mariadb-operator/mariadb-operator/blob/main/docs/helm.md#mariadb-cluster-helm-chart) 也依赖 Operator 处理 `MariaDB` 自定义资源。已有 Operator 的团队可独立管理数据库，按下文外部数据库模式接入 Rock。

Bitnami Chart `26.2.0` 声明下列版本，原始镜像引用为 `latest`。Rock 按 [values.yaml](values.yaml) 的多架构摘要固定版本，不使用浮动标签。镜像仓库前缀为 `registry-1.docker.io/bitnami/`。

| 镜像 | 版本 | 使用条件 |
| --- | --- | --- |
| `mariadb` | `12.3.2` | 默认启用 |
| `mysqld-exporter` | `0.19.0` | `mariadb.metrics.enabled=true`，另需在认证 Secret 中配置 `mariadb-metrics-password` |
| `os-shell` | `5` | `mariadb.volumePermissions.enabled=true` |

使用同一源码版本的 Chart 和 `rock-server` 镜像，旧镜像不支持等待数据库的启动参数。默认申请 8Gi PVC，需要可用的默认 StorageClass，或设置 `mariadb.primary.persistence.storageClass`。可通过 `mariadb.primary.persistence.size` 指定初始容量。此模式不是高可用部署。

仅为全新数据卷生成两份独立的随机密码，不带换行。使用已有 PVC 时必须恢复对应的密码、库名、用户名和密钥环。不要把密码放进 values 或 `--set`。

```bash
DB_ARGS=()
for key in mariadb-password mariadb-root-password; do
  if [ ! -e "$SECURE/$key" ]; then
    openssl rand -hex 32 | tr -d '\n' > "$SECURE/$key"
  fi
done
kubectl -n rock create secret generic rock-mariadb-auth \
  --from-file="$SECURE/mariadb-password" --from-file="$SECURE/mariadb-root-password"
kubectl -n rock create secret generic rock-secret --from-file="$SECURE/credential-keyring.json"
```

子 Chart 创建 `rock` 库和 `rock` 用户。Rock 自动引用 Service 地址和应用密码，不读取 root 密码。默认 NetworkPolicy 允许同一发布的 Rock Pod 访问数据库，需网络插件支持。默认卸载保留 PVC；删除命名空间可能删除数据，PVC 不能替代备份。

### 从 v0.3.1 内置库迁移

**本段为历史迁移步骤，必须使用已核对的 v0.4.x Chart 和对应镜像，在 Schema 58 停下复核，不要用 R5 包直接启动旧库。** 下例的 `CHART` 指历史包。完成后再按照下文 R5 原地升级流程选择目标 Chart。

**禁止让 MariaDB 12.3.2 直接打开 13.1.2 的数据目录。** 外部库无需此步骤，继续设置 `mariadb.enabled=false`。联机 Helm 渲染检查目标 PVC 的 `rock.dev/mariadb-version`，拒绝接管旧版未标记或版本不符的卷。需要读取 PVC 的权限；离线 `helm template`、直接应用 YAML 和 `helm rollback` 不执行联机保护。不要手工改卷标记、复用旧库镜像覆盖项或使用 `--reuse-values`。

以下为默认库名、账号、发布名和命名空间的示例。先在隔离环境演练。保存旧包、密钥环、Secret 和备份，暂停入口、所有写入及后台任务。为新发布保留独立 PVC；同命名空间示例沿用原 Secret，**不要重新生成密钥环**。核对自定义设置，目标发布先不开放 Ingress，禁用 bootstrap。

```bash
set -euo pipefail
umask 077
kubectl -n rock scale deploy/rock-server --replicas=0
kubectl -n rock wait --for=delete pod -l app.kubernetes.io/instance=rock,app.kubernetes.io/name=rock --timeout=120s
backup=$(mktemp "$SECURE/rock-13.XXXXXXXX.sql")
dump() {
  kubectl -n rock exec "$1" -c mariadb -- sh -c 'MYSQL_PWD=$(cat "$MARIADB_PASSWORD_FILE") mariadb-dump -h 127.0.0.1 -u rock --single-transaction --hex-blob --skip-comments --order-by-primary "$@" rock' sh "${@:2}"
}
dump rock-mariadb-0 --skip-add-drop-table > "$backup"
helm install restored "$CHART" -n rock --set databaseRestore=true,bootstrap.enabled=false --wait --timeout 10m
target() {
  kubectl -n rock exec -i restored-mariadb-0 -c mariadb -- sh -c 'MYSQL_PWD=$(cat "$MARIADB_PASSWORD_FILE") mariadb -N -h 127.0.0.1 -u rock rock'
}
test "$(target <<< 'SELECT VERSION()' | cut -d- -f1)" = 12.3.2
empty=$(target <<< 'SHOW TABLES')
test -z "$empty"
target < "$backup"
read_db() {
  kubectl -n rock exec -i "$1" -c mariadb -- sh -c 'MYSQL_PWD=$(cat "$MARIADB_PASSWORD_FILE") mariadb -B --quick -h 127.0.0.1 -u rock rock'
}
tables=$(read_db rock-mariadb-0 <<< 'SHOW TABLES' | tail -n +2 | LC_ALL=C sort)
target_tables=$(target <<< 'SHOW TABLES' | LC_ALL=C sort)
test -n "$tables"
test "$tables" = "$target_tables"
queries=$(awk '!/^[a-zA-Z0-9_]+$/ {exit 1} {printf "SELECT \047%s\047, t.* FROM `%s` t;\n", $0, $0}' <<< "$tables")
before=$(read_db rock-mariadb-0 <<< "$queries" | LC_ALL=C sort | sha256sum)
after=$(read_db restored-mariadb-0 <<< "$queries" | LC_ALL=C sort | sha256sum)
test "$before" = "$after"
helm upgrade restored "$CHART" -n rock --set databaseRestore=false --wait --timeout 10m
```

`databaseRestore=true` 将 Rock 副本数设为 0，仅启动内置数据库，不会自动导入数据。只迁移应用库，不复制系统表。核对 `schema_migrations` 版本与 Chart 的 `rock.dev/database-schema` 一致，核验登录、团队和凭证，确认后才将流量切到 `restored-server:80`。导入或校验失败时，保持目标停止，排查后换空卷重试。新库未接受写入前可停止目标并恢复 `rock-server` 为 1 副本；已有新写入时先停写并对账，不可直接切回旧库。不要同时运行两套控制器。

### 外部 MariaDB

预先创建专用数据库，迁移账号需有建表和修改表结构的权限。将实际连接串分别存入 `$SECURE` 下两个无尾随换行的文件。旧实例继续使用原 Secret，不要重新创建。

| 文件 | 内容示例 |
| --- | --- |
| `database-dsn` | `rock:password@tcp(mariadb.db.svc:3306)/rock?parseTime=true&loc=UTC` |
| `migration-url` | `mysql://rock:password@tcp(mariadb.db.svc:3306)/rock?multiStatements=true` |

```bash
DB_ARGS=(--set mariadb.enabled=false) # 使用已发布的 v0.3.0 包时可改为 DB_ARGS=()
kubectl -n rock create secret generic rock-secret \
  --from-file="$SECURE/database-dsn" \
  --from-file="$SECURE/migration-url" \
  --from-file="$SECURE/credential-keyring.json"
```

## 首次安装

空库默认只创建 `admin` 平台管理员，不创建特殊团队或业务授权。无需管理员 Secret，不支持通过 values 指定密码。初始密码应视为已公开，**首次改密前仅允许安装者访问服务**，不要先暴露 Ingress 或 NodePort。关闭自助注册；普通账号允许零团队，业务权限需显式授予。以下命令使用默认的集群权限，外部授权模式请同时传入下文审查过的 SA 和 RBAC 配置。

```bash
helm install rock "$CHART" -n rock --wait --timeout 10m "${DB_ARGS[@]}" \
  --set-string image.repository="$IMAGE"
kubectl -n rock port-forward --address 127.0.0.1 svc/rock-server 8090:80
```

打开 `http://127.0.0.1:8090/login`，以 `admin` 输入初始密码。服务返回 `PASSWORD_CHANGE_REQUIRED`，不签发会话。按页面提示设置新密码，成功后进入工作台。内置库使用 init containers，外部库使用安装前 Job。已有账号时跳过初始化，Pod 重建、升级和回滚不会重置密码。使用已有数据库或恢复备份时显式设置 `bootstrap.enabled=false`。旧版邮箱账号沿用原登录方式。

第二步填写新密码、确认新密码和图形验证码。验证码不能确认安装者身份，首次改密前仍须限制访问。

## 原地升级

**先停写、备份并验证恢复，不要直接复用旧 values。** 详情见 [R5 升级手册](../../docs/rock/r5-acceptance.md)。在恢复副本演练后再处理原实例。

**从 Schema 64、65、66、67 或 68 升至 69 只允许前进。** 确认 `schema_migrations` 与当前 Chart 一致、`dirty=0`，核对 `namespace_grants` 的团队、Namespace、UID、环境和 `revision`，遇到重复 `revision` 先停下核查。保存数据库、密钥环、配置、Chart 和镜像摘要。先停止所有旧服务和控制器并等待 Pod 退出，尤其外部库的迁移 Job 会在替换 Deployment **之前**运行。用同一版本的服务镜像和 Chart，按下文复核 `migrated.yaml` 并禁用 bootstrap。完成后检查版本 `69`、`dirty=0`、授权记录、环境绑定和平台镜像仓库同步范围，再恢复写入。不要使用 `--atomic`、自动降级或跨版本 `helm rollback`；迁移一旦开始，禁止旧二进制访问该库。需要退回时，只能在隔离库恢复升级前的完整备份并核验后，配套使用旧版本。

`0.5.0-rc.3`（Schema 69）将平台和团队仓库分为容器镜像和 Helm Charts（仅 OCI）两种独立连接。旧平台仓库保留原镜像授权和凭证；本地未分类的 Tag 缓存会清空并重新同步，不触及远端。使用 Helm Charts 时需另建连接并单独授权。

`0.5.0-dev.6`（Schema 68）新增平台镜像仓库同步范围，页面路由与 `0.5.0-dev.5`（Schema 67）一致：保留仓库管理页 `/admin/registries`，访问 `/admin/artifacts` 返回 404。从 `0.5.0-dev.4`（Schema 66）升级时，请同步更新书签和探测路径。

以下四步针对 **Schema 58** 实例，更早版本先按历史发布手册分段迁移。Schema 65 的多团队授权不改变旧数据的离线审查要求。

1. 在受保护位置保存 `helm get values rock -n rock --all`、旧 manifest、Chart、镜像摘要、数据库逻辑备份、密钥环及 SA、Secret、PVC UID。核查旧 RoleBinding 和 ClusterRoleBinding，特别是手工绑定的 `cluster-admin`。外部授权由其所有者处置，不能依赖旧高权限通过验收。
2. 先只读盘点团队、成员、授权、环境和部署目标，按[旧团队离线切换](../../docs/rock/r5-acceptance.md#r5-02-旧团队离线切换)运行 `/controlplane-bootstrap -review-platform-team`。确认停写、排空或登记在途操作后才按报告执行切换。多授权、UID 缺失、归属不明或外部目标未解决时阻止切换。历史授权不是创建证明，legacy 空间不能自动回收。
3. 只把核实过的配置写入受保护的 `migrated.yaml`，设置 `bootstrap.enabled=false`。移除整个 `headlamp`、`resourcePolicyConfigMap` 和 `serviceAccountName`，即使旧值为 false 或空串也会拒绝渲染。原外部账号改用 `serviceAccount.create=false` 和 `serviceAccount.name`，外部管理授权还要设 `rbac.create=false`。原 `namespaces.json` 导入应在旧版完成，先核对数据库授权。不要复制整个子 Chart 默认值。
4. 关闭旧 Headlamp 入口和代理，只清理本 release 持有的 Deployment、Service、NetworkPolicy、旧绑定和挂载。**保留外部 Token Secret**，由凭证所有者处理旧令牌。用 `--reset-values` 升级，不用 `--reuse-values`。切换后核对 Secret UID、绑定、数据及授权，确认 `/runtime/headlamp`、`/headlamp/` 不再提供旧功能，再开放写入。

**从 v0.3.0 及更早版本升级或继续使用外部库时，必须在 `migrated.yaml` 保留以下配置：**

```yaml
mariadb:
  enabled: false
```

原地升级会拒绝在内置库和外部库之间切换。若需迁移数据，请另行备份、恢复到目标库并验证后切换发布。内置库升级保留原发布名、存储配置、数据库身份和 Secret。

开发分支仅为内置 MariaDB → 内置 PostgreSQL 18 提供停写切换入口。先排空任务，将 Server 缩至 0，确认无剩余写入，备份数据库、密钥及源码，按子 Chart 手册导入新卷并校验。仅在验证通过后，由操作人给旧 Server Deployment 加 `rock.dev/verified-postgresql-pvc-uid` 注解，值为已校验且 Bound 的目标 PVC UID。禁用初始化与恢复任务，用 `--reset-values` 和完整目标配置先 `--dry-run=server`，再升级。切换后移除注解，检查就绪、连接和历史记录。注解是人工确认，不会复制或校验数据。保留旧卷；新库开始写入后不能用 Helm 回滚替代数据恢复。

历史兼容项：从 v0.2.0 迁移的实例保留原 Service、`compatibility.legacyApi`、数据库、密钥及业务设置，更新 Rock 镜像版本或摘要。从 v0.1.0 迁移的实例需移除 `nginx`，保留原 `publicOrigin`、运行开关和外部 Secret。以下是**需要合并**的兼容项，后续升级也须保留：

```yaml
compatibility: {legacyApi: true}
service: {port: 8090}
existingSecret: rock-config # 替换成旧实例实际引用
bootstrap: {enabled: false}
```

如旧版由 Chart 管理 Ingress，开启下文 Ingress 并用 `ingress.name` 保留旧对象名（默认 `rock-nginx`），复核域名、证书和注解。自管入口先切到 `rock-api:8090` 并复测。自定义代理规则、多个主机或其他无法直接映射的配置应先迁移到外部网关。暂停写入并安排单副本维护窗口。使用有权读取原 Deployment、Service 和 Ingress 的账号执行联机预检，离线渲染不能验证资源归属。

```bash
helm upgrade rock "$CHART" -n rock --reset-values -f migrated.yaml --set-string image.repository="$IMAGE" --dry-run=server
# 复核预检结果后执行
helm upgrade rock "$CHART" -n rock --reset-values -f migrated.yaml --set-string image.repository="$IMAGE" --wait --timeout 10m
```

内置库在每次 Rock Pod 启动时检查并应用待执行的迁移；外部库在安装和升级前执行迁移。由外部工具管理迁移时设 `migrations.enabled=false`，可省略 `migration-url`。更新 Secret 后重启对应 Deployment 加载新配置。

**Helm 回滚不能还原数据库或已删除的 Namespace。** 先停写和控制器，确认集群副作用和在途操作。若不兼容，成套恢复旧库、密钥、Chart、镜像与配置，复核授权和资源差异后再启用，不能直接恢复旧共享代理。

## 访问

默认仅暴露 ClusterIP。新装用 `kubectl -n rock port-forward svc/rock-server 8090:80`，旧版升级用 `kubectl -n rock port-forward svc/rock-api 8090:8090`，打开 `http://127.0.0.1:8090/login`。就绪检查路径为 `/readyz`。

`publicOrigin` 对应 `ROCK_CONTROL_PLANE_PUBLIC_ORIGIN`：

- 未配置或 `publicOrigin: ""`（新默认值）：Rock 登录和会话写操作不校验固定平台地址，不从 Host 或转发头推算地址。旧 values 保留了地址时，升级需显式设为空，例如追加 `--set-string publicOrigin=`。
- 配置地址：严格匹配浏览器 `Origin` 的协议、主机和端口，省略默认端口，不带路径、查询参数或片段。缺失、重复或不匹配会返回 `INVALID_ORIGIN`。启用内置 Ingress 时，非空值须与 `https://<ingress.host>` 一致。

两种模式都要求 `X-Rock-CSRF: 1`，拒绝浏览器标记为跨站或不同源的写请求，不开放 CORS。生产环境建议显式配置 HTTPS 地址并保留网关转发的 `Origin`。

**内网测试**：如果已有内网 NodePort 或其他转发入口，可以在 values 文件里显式指定一个 RFC1918 IPv4 地址，例如：

```yaml
publicOrigin: http://10.0.0.1:31887
```

Chart 会去掉一个末尾斜杠，不会创建 NodePort。上例仅允许指定地址，同网段其他 IP 或不同端口也会被拒绝。HTTP 不加密密码和会话，仅限隔离可信的测试网络。不要与不可信服务共用同一 IP（Cookie 不按端口隔离）。生产、共享集群管理和 Workspace 接入请使用 HTTPS。

使用 HTTPS 时，在安装或升级命令中追加 `-f rock-values.yaml`。下例复用同一命名空间中的 TLS Secret。

```yaml
publicOrigin: https://rock.example.com
ingress:
  enabled: true
  className: traefik
  host: rock.example.com
  tlsSecretName: rock-example-tls
```

私有镜像可设置 `imagePullSecrets: [{name: rock-pull}]`。

## 服务账号和权限

Rock 在当前集群使用发布命名空间的 ServiceAccount（SA）。Pod 关闭自动挂载，仅给主容器只读投射 `/var/run/secrets/kubernetes.io/serviceaccount/{token,ca.crt,namespace}`。Token 请求有效期 3600 秒，由 kubelet 轮换。不要把平台 SA 交给业务负载或用共享管理员令牌补齐权限。

| `serviceAccount.create` | `serviceAccount.name` | `rbac.create` | Rock 资源 |
| --- | --- | --- | --- |
| true | 空（默认）或指定新名称 | true | 创建 SA（默认与服务同名）、ClusterRole 和 ClusterRoleBinding |
| true | 空或指定新名称 | false | 只创建 SA，由外部管理授权 |
| false | 必填，已有 SA | true | 不接管 SA，**仍创建集群角色并绑定该 SA** |
| false | 必填，已有 SA | false | 只引用 SA，不创建角色和绑定 |

`databaseRestore=true` 时不生成 Rock 角色和绑定。外部 SA 和权限均由运维管理时，安装和升级都要显式保留以下配置：

```yaml
serviceAccount:
  create: false
  name: rock-existing
rbac:
  create: false
```

**默认权限上限。** [模板](templates/rbac.yaml)使用命名空间和发布名组成前缀，截断后追加两者的摘要以避免重名。角色不引用内置 `admin` 或 `cluster-admin`，无通配符。安装账号需有权创建并绑定所列权限。先核查同名资源归属和 SA 上已有的所有绑定；停用 Chart 的 RBAC 不撤销外部授权。系统运行状态通过 SelfSubjectAccessReview 检查能力，不要用实际删除来探测权限。

- 集群：Namespace 的 `get/list/create/delete`（RC.2 比 RC.1 新增 `list`，供平台管理员查看集群清单；外部管理 RBAC 时若仅有 `get`，可按完整名称精确查询），SelfSubjectAccessReview 的 `create`，IngressClass 的 `get/list`。不管理节点、PV、CRD、配额或 RBAC，不授予终端执行权限。
- 所有命名空间：Pod 日志 `get`，Pod、事件、ServiceAccount、工作负载、服务及端点等按模板读取。可创建 PVC、ConfigMap、Service、Deployment、DaemonSet、StatefulSet、Job、CronJob、Ingress；仅对 Service、Deployment、Ingress 额外授予 `patch`。权限也覆盖安装、系统和第三方空间。
- 回收盘点另需列出 Role、RoleBinding、ResourceQuota、Lease 等命名空间资源，仅用于清点，不允许管理这些对象。默认不授予 Secret 读取。

**普通 RBAC 不识别 Rock 的数据库归属、UID 或创建记录。** SA 可删除集群内其他 Namespace，也可通过创建工作负载间接接触其他身份或机密。平台日志必须由应用限定为本实例 Pod，`get pods/log` 本身不提供此隔离。团队筛选、UI 和功能开关都不是集群安全边界。无法接受这一上限时，设置 `rbac.create=false`，由集群管理员按需使用目标命名空间的 RoleBinding 等收窄权限，接受功能降级。应用不会代为补授权。发布前验证安装空间、系统空间、第三方空间、legacy 及同名不同 UID 的负例。

### 回收盘点

删除环境不等于删除 Namespace。只有已核实本集群创建记录、授权和 UID 的环境才可进入受控回收。预检需发现并列出所有可列举的命名空间资源（不含临时指标），核对 PVC 风险，确认时重新校验。缺权限、发现不完整或无法取得元数据时必须停止。

**默认授权本身不足以完成盘点。** 即使没有 Secret，也需要对目标命名空间 `list secrets`。该权限实际上可读取完整 Secret，不能限制为元数据。仅在能接受这一风险的业务命名空间由运维单独授权，否则保持回收阻断。不要授予集群级 Secret 读取。

额外 API（如命名空间级自定义资源）可在 `rbac.create=true` 时按需声明。以下仅演示语法，须替换为实际 API 组和资源复数名：

```yaml
rbac:
  inventory:
    - group: example.org
      resources: [widgets]
```

此配置在 ClusterRole 中增加 `list`，不是仅限某一命名空间或元数据的权限。Chart 不验证资源作用域。只填写已核实的命名空间类型，不可用来扩大集群级资源访问；无法安全授权时使用外部 RBAC。

## 服务日志

`kubectl -n rock logs -f deployment/rock-server -c server` 查看逐行 JSON。Helm `logLevel` 对应 `ROCK_CONTROL_PLANE_LOG_LEVEL`，可选 `debug`、`info`（默认）、`warn`、`error`，升级后随 Pod 生效。请求记录包含路由模板、状态码、耗时、`request_id` 和 `trace_id`。不要在关联 ID 中传递敏感内容。

服务自身日志不依赖 `runtimeLogs`、业务 Pod 日志授权或外部日志系统。内置库初始化问题请分别检查 `-c wait-database` 和 `-c migrate`。日志代理须支持 SSE。

## 原生资源局部变更

[详情页局部变更](../../docs/rock/resource-workspace.md#详情页局部变更)需要 `get/patch` 目标 Deployment、Service 或 Ingress，修改副本需 `list` HPA，修改 Ingress 后端需 `get` Service。升级前核对团队、环境和 SA 权限。

## 原生资源只读访问

「运行环境 → 资源管理」位于 `/runtime/resources`。授权保存在 Rock 数据库。访问需同时满足团队权限、Namespace UID 和 Kubernetes RBAC。平台身份本身不是业务授权。旧版 `namespaces.json` 导入参见[原地升级](#原地升级)。

Schema 65 的 `namespace_grants` 以 `(namespace, team_id)` 为主键，`(uid, team_id)` 和 `revision` 分别唯一。同一 Namespace 可独立授权给多个团队。撤销前核对团队和 Namespace UID，按该条授权的 `revision` 解除，不影响其他团队。环境绑定仍然独占；共享资源访问权不授予环境归属或回收权。

检查日志、事件消息、资源 YAML 的注解和明文环境变量是否包含敏感数据。[资源变更历史](../../docs/rock/resource-workspace.md#资源变更历史)可采集 ConfigMap 正文，需 SA 能 `get` 目标 Namespace、`list/watch` 相应资源。缺少密钥环时不采集。Secret 详情需要独立的 `get` 权限；即使角色允许，也不能绕过 SA 限制。请按[字段权限](../../docs/rock/resource-workspace.md#配置字段)复核可见范围。

## 检查和重新打包

```bash
export HELM=${HELM:-helm} # 本地工具可改为 .local/k3s/tools/helm
"$HELM" lint charts/rock --strict
OUT=$(mktemp -d)
"$HELM" package charts/rock --destination "$OUT"
VERSION=$("$HELM" show chart charts/rock | awk '/^version:/ {print $2}')
PKG="$OUT/rock-$VERSION.tgz"
"$HELM" template rock "$PKG" -n rock
python3 -B dev/k3s/check-chart.py "$PKG" charts/rock-0.3.0.tgz charts/rock-0.2.0.tgz charts/rock-0.1.0.tgz
```

可追加已校验的历史包作为基线，如 `python3 -B dev/k3s/check-chart.py "$PKG" /path/to/rock-0.5.0-rc.2.tgz /path/to/rock-0.4.0.tgz`。检查会比较内置库及外部库的服务选择器、RBAC、镜像及内置库 PVC 模板，并核对旧代理配置退出。离线渲染不执行迁移或联机归属检查，也不能证明实际升级会保留外部 Secret 或运行时拒绝越权访问。

[Bitnami MariaDB](https://artifacthub.io/packages/helm/bitnami/mariadb) 子 Chart 26.2.0 随包分发，见 [Chart.lock](Chart.lock) 和 [Apache 2.0 许可](THIRD-PARTY-LICENSES.txt)。常规打包无需联网拉取依赖。仅重建依赖时执行 `helm dependency build charts/rock`，核对 `mariadb-26.2.0.tgz` 的 SHA-256 为 `7dd53457aac52a904793ff77eb83afc1c002e12d40de0f2d953b7c89d6749afe`。离线部署仍需另行准备 [values.yaml](values.yaml) 指定摘要的数据库镜像。验证步骤见 [K3s 演练](../../dev/k3s/README.md#mariadb-drill)。
