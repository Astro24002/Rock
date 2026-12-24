# Rock Helm Chart

预发布版 `0.4.0-rc.9` 使用 Schema 58，升级前备份数据库和凭证密钥环。新增[资源变更历史](../../docs/rock/resource-workspace.md#资源变更历史)，在已授权 Namespace 采集配置（包括 ConfigMap 正文），需 SA 可以 get 目标 Namespace、list/watch 对应资源。Chart 不增加集群级授权。缺少密钥环时不采集。

历史策略默认每个资源 10 条、最多 14 天、删除后最多 7 天。从 Schema 57 升级时，仅 `5/14/7` 这一组旧值会改为 `10/14/7`。此前手动保存的同值策略无法与旧默认值区分，如需保持 5 条，请在升级后重新保存。

本文对应开发分支，已发布版本见 [v0.4.0-rc.8 安装手册](https://github.com/Astro24002/Rock/blob/v0.4.0-rc.8/charts/rock/README.md)和 [v0.3.1 安装手册](https://github.com/Astro24002/Rock/blob/v0.3.1/charts/rock/README.md)。新装由 `rock-server:80` Service 直连 Go 进程的 8090 端口。一个单副本 Deployment 提供 Web、API、项目 CI、制品核验、联合验证、部署与观测控制器，无内置 NGINX。以下示例的发布名和命名空间均为 `rock`。

**RC.8 升级前复核：** 四种角色可查看获授权资源的事件正文与来源。除 Secret 外，资源 YAML 保留注解和明文环境变量。请先检查这些位置是否含有敏感信息。

**RC.7 升级前复核：** 非只读成员现在可见 ConfigMap 原文，团队管理员和开发人员可逐字段验证后查看 Secret。审查已授权 Namespace 和 Rock 服务账号的读取范围，避免把平台自身的凭证暴露给业务团队。使用 HTTPS，日志代理须支持 SSE。

**RC.5 授权变更：** 安装或升级默认在发布所在命名空间为专用服务账号创建 `RoleBinding`，引用内置 `ClusterRole/admin`，包含该命名空间的写权限、Secret 和 Pod 日志读取权限。建议使用独立命名空间。已有外部授权或安装者无权绑定 `admin` 时设置 `--set rbac.create=false`。已发布的 RC.4 包不创建该绑定。

Pod 通过 `kubectl.kubernetes.io/default-container` 指定主容器。`kubectl -n rock logs deployment/rock-server` 默认读取 `server` 日志；查看迁移日志时指定 `-c migrate`。旧版兼容模式的默认容器为 `api`。

项目验证和联合验证默认关闭。按[运行配置](../../docs/rock/artifact-plan.md#运行配置)准备现有 ConfigMap 的 `policies.json` 和 Argo 服务账号后，使用 `--set verificationPolicyConfigMap=rock-verify-v1` 启用。策略变更时使用新的 ConfigMap 名称。先完成迁移 45 及所有控制器升级，再按[联合验证](../../docs/rock/operations.md#测试部署联合验证)配置测试绑定的专用验证器。

`directDeployments` 默认 `false`，只开放部署、恢复、维护预演和记录查询。按下文完成数据库迁移，配置验证器、隔离命名空间和最小权限凭证后，可用 `--set directDeployments=true` 启用非生产直接部署、历史恢复、滚动重启和扩缩容。此开关也启动后台消费，重新启用时会继续核对未结动作。维护和已有副本数调整还要求目标连接凭证可在目标命名空间 `list horizontalpodautoscalers.autoscaling`。参见[部署运行说明](../../docs/rock/operations.md#直接部署)及[运行详情维护](../../docs/rock/operations.md#运行详情维护)。生产环境审批在团队内单独授权，批准不会开启生产执行。

`runtimeObserver` 和 `runtimeLogs` 独立控制采样与日志，均默认关闭。采样在只读预演的权限上需要目标命名空间内的 ReplicaSet、Pod 列表权限；日志另需 `get pods/log`。Chart 不给目标集群授权。当前只适用于单副本及隔离测试环境，参见[运行数据](../../docs/rock/operations.md#运行数据)。

RC.5 至 RC.8 数据库版本均为 **56**（已发布 RC.4 为 55）。`telemetry.prometheusURL`、`telemetry.lokiURL`、`telemetry.alertmanagerURL`、`telemetry.jaegerURL` 为空时分别停用对应查询。填写受信任的 HTTPS 基地址，不带用户信息、凭证或查询串；身份认证交给受控网关，采集侧必须提供三个范围标签，Jaeger 另需组件标签。`runtimeLogs` 不控制 Loki。参见 [D6 接入与观测](../../docs/rock/operations.md#d6-接入与观测)。

新装默认部署单实例 MariaDB，也可接入自有 MariaDB。两种模式都需要集群可拉取的镜像和预先创建的 Secret。Argo Workflows 由平台管理员另行接入。当前 Docker Workspace Worker 和 Web IDE / SSH Gateway 需要单独部署，此包不会挂载 Docker Socket 或创建用户工作区 Pod。

## 准备镜像

[v0.4.0-rc.9](../../docs/rock/releases/v0.4.0-rc.9.md) 的 Chart 默认指向 GHCR 的 Linux amd64 镜像。请显式选择预发布版本，勿搭配旧镜像。

```bash
VERSION=0.4.0-rc.9
IMAGE=ghcr.io/astro24002/rock-server
helm pull oci://ghcr.io/astro24002/charts/rock --version "$VERSION"
CHART=./rock-$VERSION.tgz
```

使用 [GitHub Release 附件](https://github.com/Astro24002/Rock/releases) 时，选定 `VERSION`，校验 `sha256sum -c SHA256SUMS`，执行 `docker load -i "rock-server-$VERSION-linux-amd64.tar.gz"`。设置 `CHART=./rock-$VERSION.tgz` 和 `IMAGE=rock-server`；如需推送到集群可达的仓库，先将 `IMAGE` 改为目标仓库，再执行 `docker tag "rock-server:$VERSION" "$IMAGE:$VERSION"` 和 `docker push "$IMAGE:$VERSION"`。

也可在源码根目录自行构建。将 `IMAGE` 换成自己的仓库，前端由独立构建阶段生成，运行时不需要 Node。

```bash
IMAGE=registry.example.com/rock/rock-server
CHART=./charts/rock
docker build -f backend/Dockerfile.controlplane -t "$IMAGE:0.4.0-rc.9" .
docker push "$IMAGE:0.4.0-rc.9"
```

建议传 `--set-string image.digest=sha256:...` 固定目标仓库返回的镜像清单摘要，不能使用 Chart 或镜像压缩包的文件校验值。`image.tag` 与 `image.digest` 不可同时指定，服务、迁移和初始化共用同一镜像。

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

空库默认创建 `admin` 平台管理员和「平台管理」团队，不需要管理员 Secret，也不支持通过 values 指定管理员密码。初始密码是固定的，请视为已公开。**首次改密前仅允许安装者访问服务**，不要先暴露 Ingress、NodePort 或共享 Headlamp 凭证。数据库和平台密钥仍需按上文准备。

Schema 54 起关闭自助注册。先在平台管理后台建立业务团队，再创建用户并指定团队和角色。首次启动时，只有管理员、没有业务数据和 Namespace 授权的旧内置「默认团队」原地转换为「平台管理」；否则保留原 ID、标识和业务数据，更名为「原业务团队」并另建「平台管理」。升级须保留原资源策略挂载。没有有效团队的旧账号须分配后才能登录。

```bash
helm install rock "$CHART" -n rock --wait --timeout 10m "${DB_ARGS[@]}" \
  --set-string image.repository="$IMAGE"
kubectl -n rock port-forward --address 127.0.0.1 svc/rock-server 8090:80
```

打开 `http://127.0.0.1:8090/login`，以 `admin` 输入初始密码。服务返回 `PASSWORD_CHANGE_REQUIRED`，不签发会话。按页面提示设置新密码，成功后进入工作台。内置库使用 init containers，外部库使用安装前 Job。已有账号时跳过初始化，Pod 重建、升级和回滚不会重置密码。使用已有数据库或恢复备份时显式设置 `bootstrap.enabled=false`。旧版邮箱账号沿用原登录方式。

**rc.4 之后的开发版**只验证一次初始密码。第二步填写新密码、确认新密码和五位图形验证码，改密成功后才建立会话。改密凭证仅在当前服务进程内有效，5 分钟到期；刷新图片或输错验证码都会换发凭证，不延长有效期。连续输错 5 次、凭证过期或服务重启后需重新登录。图形验证码不能确认安装者身份，首次改密前仍须限制访问。

## 原地升级

**不要直接覆盖旧版本的 values。** 先备份数据库、密钥、旧包、镜像和生效配置，确认能恢复。按[迁移清单](../../docs/rock/server-web.md#从-v010-升级)人工核对 `helm get values rock -n rock --all`，将自定义配置整理到受保护的 `migrated.yaml`，不要复制整个旧子 Chart 的默认值。使用已初始化数据库首次安装时跳过 bootstrap，按新装资源命名安装。

**从 v0.3.0 及更早版本升级或继续使用外部库时，必须在 `migrated.yaml` 保留以下配置：**

```yaml
mariadb:
  enabled: false
```

原地升级会拒绝在内置库和外部库之间切换。若需迁移数据，请另行备份、恢复到目标库并验证后切换发布。内置库升级保留原发布名、存储配置、数据库身份和 Secret。

从 v0.2.0 升级保留原 Service、`compatibility.legacyApi`、数据库、密钥及业务设置，更新 Rock 镜像版本或摘要；不指定 `headlamp` 时只显示入口。从 v0.1.0 升级需移除 `nginx`，保留原 `publicOrigin`、账号、运行开关、策略和外部 Secret。以下是**需要合并**的兼容项，后续升级也须保留：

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

内置库在每次 Rock Pod 启动时检查并应用待执行的迁移；外部库在安装和升级前执行迁移。Helm 回滚不会撤销数据库变更。旧版兼容时可 `helm rollback rock <旧 revision> -n rock --wait` 并恢复旧网关和策略；不兼容时停止写入并在独立库恢复备份。由外部工具管理迁移时设 `migrations.enabled=false`，可省略 `migration-url`。更新 Secret 后重启对应 Deployment 加载新配置。

## 访问

默认仅暴露 ClusterIP。新装用 `kubectl -n rock port-forward svc/rock-server 8090:80`，旧版升级用 `kubectl -n rock port-forward svc/rock-api 8090:8090`，打开 `http://127.0.0.1:8090/login`。就绪检查路径为 `/readyz`。

**v0.4.0-rc.3** 需同时更新 Chart 和 `rock-server`。`publicOrigin` 对应 `ROCK_CONTROL_PLANE_PUBLIC_ORIGIN`：

- 未配置或 `publicOrigin: ""`（新默认值）：Rock 登录和会话写操作不校验固定平台地址，不从 Host 或转发头推算地址。旧 values 保留了地址时，升级需显式设为空，例如追加 `--set-string publicOrigin=`。
- 配置地址：严格匹配浏览器 `Origin` 的协议、主机和端口，省略默认端口，不带路径、查询参数或片段。缺失、重复或不匹配会返回 `INVALID_ORIGIN`。启用内置 Ingress 时，非空值须与 `https://<ingress.host>` 一致。

两种模式都要求 `X-Rock-CSRF: 1`，拒绝浏览器标记为跨站或不同源的写请求，不开放 CORS。生产环境建议显式配置 HTTPS 地址并保留网关转发的 `Origin`。Headlamp 共享凭证代理另有同源检查，未设置平台地址时按直连协议和 Host 检查；使用 TLS 终止网关接入该代理时须显式设置外部 HTTPS 地址并保留 Host。

**内网测试（自 rc.2 起，需同时更新 Chart 和 rock-server）**：如果已有内网 NodePort 或其他转发入口，可以在 values 文件里显式指定一个 RFC1918 IPv4 地址，例如：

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

私有镜像可设置 `imagePullSecrets: [{name: rock-pull}]`。默认创建与服务同名的独立 ServiceAccount；指定现有 `serviceAccountName` 或 `databaseRestore=true` 时不创建 RoleBinding。Pod 关闭自动挂载，仅给主容器只读投射 `/var/run/secrets/kubernetes.io/serviceaccount/{token,ca.crt,namespace}`。Token 请求有效期 3600 秒，由 kubelet 轮换。不要将该身份交给 Headlamp。

## 服务日志

`kubectl -n rock logs -f deployment/rock-server -c server` 查看逐行 JSON，时间带时区。Helm `logLevel` 对应 `ROCK_CONTROL_PLANE_LOG_LEVEL`，可选 `debug`、`info`（默认）、`warn`、`error`，升级后随 Pod 生效。正常探针、静态资源和正常 Headlamp 代理请求仅在 DEBUG 下记录；启动、关闭和一般请求为 INFO，HTTP 4xx 为 WARN，5xx 和异常为 ERROR。请求记录使用路由模板、状态码、耗时、`request_id` 和 `trace_id`，不记录请求正文、查询参数、认证凭证或 SQL。不要在关联 ID 中传递敏感内容。

服务自身日志不依赖 `runtimeLogs`、业务 Pod 日志授权或外部日志系统。初始化问题请分别检查 `-c wait-database` 和 `-c migrate`。

## 原生资源局部变更

RC.9 提供[详情页局部变更](../../docs/rock/resource-workspace.md#详情页局部变更)。升级前核对团队、环境及 SA 权限。Deployment、Service、Ingress 三类样板需要 `get/patch` 目标资源，修改副本需 `list` HPA，修改 Ingress 后端需 `get` Service。不要求 cluster-admin，Chart 不额外授予其他 Namespace 写权限。

## 原生资源只读访问

「运行环境 → 资源管理」位于 `/runtime/resources`。Schema 55 起，授权保存在 Rock 数据库，新装无需配置 ConfigMap。原生读取仅使用 Rock 主容器挂载的 ServiceAccount 短期 Token 和集群 CA，独立检查 Rock 团队权限、Namespace UID 和 Kubernetes RBAC，不使用 Headlamp 或交付凭证。

RC.3 新增「诊断 → Events」入口。需在授权命名空间授予 `list events`，不需要 `watch`。仅展示受支持对象的脱敏摘要，不返回 Secret 事件或消息原文；定位对象时复核 UID。

1. 默认绑定只覆盖安装所在 Namespace。没有 `list namespaces` 权限时，管理页回退到按名查询 Pod 所在 Namespace，仍校验状态和 UID。其他命名空间需管理员在 Chart 外授权，支持按完整名称查询，须有目标 Namespace 的 `get` 权限。
2. 平台管理员进入「平台管理后台 → 命名空间」，选择业务团队。保存时检查真实 UID。一个 Namespace 只能归属一个业务团队；转移或同名重建后重新授权会清除旧环境绑定。集群离线时仍可撤销。
3. 团队管理员在「团队管理 → 环境管理 → 命名空间绑定」选择环境。一个环境可以绑定多个 Namespace。环境归类不授予部署权；未绑定环境的授权也可用于团队只读浏览。删除环境前须先解绑。

**Schema 56 升级注意：** 先备份数据库，复核现有 Namespace、环境和服务账号权限。新旧授权均按[固定角色](../../docs/rock/resource-workspace.md#权限边界)生效，旧的日志、Secret 元数据、创建开关不再限制访问。团队管理员和开发人员在未绑定环境或绑定普通开发、测试、预发环境的 Namespace 可预检和创建资源。需要 Rock SA 能 `get` 目标 Namespace 和 `create` 所需类型。仅对隔离的业务 Namespace 授予写权限，避免与 Rock、共享凭证或生产负载混用。与 `directDeployments` 独立，不需要 Headlamp 或集群管理员身份。参见[提交边界](../../docs/rock/resource-workspace.md#新增资源)。

**从 Schema 53/54 升级：** 先备份数据库。若从逻辑备份恢复到另一实例，请在迁移前确认目标数据库默认字符集和排序规则与 `teams.id`、`team_delivery_environments.team_id` 和 `id` 一致，否则新表外键可能创建失败。内置库使用 `utf8mb4_unicode_ci`。

已有授权的安装首次升级必须保留原 `resourcePolicyConfigMap` 和 `namespaces.json`，否则以空授权完成初始化。启动事务一次性导入团队、名称和 UID，忽略旧开关，记录审计；无效文件或非活动业务团队会阻止初始化，修正后重试。所有旧 Pod 退出并核对导入结果后，在下一次 Helm 更新移除该值，再删除旧挂载。此后即使保留原文件，更新和重启也不会重新导入。回滚到旧镜像会重新使用旧文件而忽略数据库内的撤权，必须先对齐授权或禁用旧挂载。

RC.1 的原生模式与代理互斥；RC.2 可同时显示两个入口。原生策略只约束原生资源读取，**不能限制 Headlamp 共享身份**。升级前检查旧凭证引用；仅保留入口时设置 `headlamp.enabled=true`、`headlamp.existingSecret=""` 和 `headlamp.trustedUsersOnly=false`。需完全隐藏兼容入口时设 `headlamp.enabled=false`。

**Chart 不创建 ClusterRoleBinding，也不按团队创建 RBAC。** 调整团队归属无需改动已有集群权限。以下是由管理员在 Chart 外为 `demo` 配置受限访问的可选示例。使用 `rock` 命名空间的 `rock-server`，若改过发布名或 `serviceAccountName`，请核对两处绑定。示例不包含 Secret、写权限或 `cluster-admin`。详见[权限边界](../../docs/rock/resource-workspace.md#权限边界)。

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: rock-namespace-check}
rules:
  - apiGroups: [""]
    resources: [namespaces]
    resourceNames: [demo]
    verbs: [get]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: rock-namespace-check}
subjects:
  - {kind: ServiceAccount, name: rock-server, namespace: rock}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: rock-namespace-check}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: rock-workload-reader, namespace: demo}
rules:
  - apiGroups: [""]
    resources: [events]
    verbs: [list]
  - apiGroups: [""]
    resources: [pods, configmaps, services, persistentvolumeclaims]
    verbs: [get, list]
  - apiGroups: [metrics.k8s.io]
    resources: [pods]
    verbs: [get]
  - apiGroups: [networking.k8s.io]
    resources: [ingresses]
    verbs: [get, list]
  - apiGroups: [apps]
    resources: [deployments, replicasets, daemonsets, statefulsets]
    verbs: [get, list]
  - apiGroups: [batch]
    resources: [jobs, cronjobs]
    verbs: [get, list]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: rock-workload-reader, namespace: demo}
subjects:
  - {kind: ServiceAccount, name: rock-server, namespace: rock}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: rock-workload-reader}
```

**Pod 日志。** 仅在允许排障的命名空间增加 Role 规则 `{apiGroups: [""], resources: [pods/log], verbs: [get]}`。四种团队角色均可查看，按快照或连接审计，默认末 200 行、不限时间，最多 5000 行。当前实例使用 SSE 跟随；上次实例只读快照。不受 D4 绑定实例日志开关控制。敏感行过滤不能识别所有业务秘密，业务应避免输出凭证。缺少 metrics API 或样本时显示不可用。

**资源 YAML。** 每类对象的 YAML 需要 `get`。所有资源均省略 `metadata.managedFields`，非 Secret 保留其他字段，包括明文环境变量与注解。创建 Ingress 时，服务与端口候选使用命名空间内的 `list services`。如需 Class 候选，由平台管理员额外为 Rock SA 授予集群级 `list ingressclasses.networking.k8s.io`；未授权仍可手填或留空，Chart 不自动授予。

**配置读取。** 只读成员不能访问 ConfigMap 和 Secret。其他角色可直接查看 ConfigMap 数据。仅团队管理员和开发人员可查看 Secret 键名；查看单个值须验证登录密码和图形验证码。列表使用元数据宽表（`DATA` 为数量）或 `PartialObjectMetadataList`，详情和 YAML 通过 `get` 读取。见[字段权限](../../docs/rock/resource-workspace.md#配置字段)。

**事件可见性。** 团队的四种角色均可查看已授权资源的 Events 宽表，包含消息原文和来源主机。请勿在事件中写入敏感信息。

Kubernetes RBAC 的 `list secrets` 实际可读取该 Namespace 内完整的 Secret，不能把权限限制为元数据。只有在能接受该服务账号具有完整读取权限时，才在对应命名空间另行授予 `apiGroups: [""]`、`resources: [secrets]`、`verbs: [get, list]`。不要使用集群级 Secret 授权。其他资源查询不需要 Secret 权限。

## Headlamp

默认另行显示「运行环境 → Headlamp（兼容模式）」（`/runtime/headlamp`）。未指定 `headlamp.existingSecret` 时只显示未配置提示，不部署 Headlamp，不注册代理，不改变自助注册。旧配置显式设置了 `headlamp.enabled=false` 时需改为 `true` 才能看到入口。

**凭证接入仅限隔离试用集群，禁止生产和多租户。** 配置代理后 Rock 关闭自助注册，但所有现有登录者（包括只读成员）共享所配置的 Kubernetes 身份，团队切换不改变权限。若使用管理员凭证，所有登录者均获得集群管理员权限。必须确认所有登录者可信；仅隔离命名空间不够。先确认网络插件执行 NetworkPolicy、没有其他策略放宽入站、非受信任用户不能创建或改标同命名空间的 Pod，且 `default` 服务账号无额外授权。详见[接入边界](../../docs/rock/headlamp.md)。

由凭证所有者在同命名空间预置专用 Secret，键名 `token`。只将以下配置合并到安装或升级 values，勿将 Token 写入 values、命令行或仓库。不要复用交付或观测凭证。

```yaml
headlamp:
  enabled: true
  trustedUsersOnly: true
  existingSecret: rock-headlamp-credential
```

默认按摘要拉取 `ghcr.io/headlamp-k8s/headlamp:v0.47.0`，见 [values.yaml](values.yaml)。镜像同步到私有仓库时使用 `headlamp.image.repository`（不含标签）和已核验的 `headlamp.image.digest`。Headlamp 用 `default` 服务账号加载集群配置，不挂载管理员 Secret。`rock-headlamp:4466` 仅为 ClusterIP，入站策略仅允许同发布的 Rock 服务 Pod。不得为其另设 Ingress 或直接转发端口。

仅 Rock 服务只读挂载 `/headlamp/token`。必须指定 Secret 名称，但对象或键缺失不阻塞 Rock 启动，代理应返回 503。停用时按上文 `--reset-values` 升级，移除整个 `headlamp` 配置，复核临时 Deployment、Service、NetworkPolicy 和挂载消失。Chart 不删除外部 Secret；凭证所有者须撤销专用 Token、确认失效并清理 Secret。不要直接回滚到已启用的 revision。

## 检查和重新打包

```bash
helm lint charts/rock --strict
OUT=$(mktemp -d)
helm package charts/rock --destination "$OUT"
helm template rock "$OUT/rock-0.4.0-rc.9.tgz" -n rock
python3 dev/k3s/check-chart.py "$OUT/rock-0.4.0-rc.9.tgz"
```

[Bitnami MariaDB](https://artifacthub.io/packages/helm/bitnami/mariadb) 子 Chart 26.2.0 随包分发，见 [Chart.lock](Chart.lock) 和 [Apache 2.0 许可](THIRD-PARTY-LICENSES.txt)。常规打包无需联网拉取依赖。仅重建依赖时执行 `helm dependency build charts/rock`，核对 `mariadb-26.2.0.tgz` 的 SHA-256 为 `7dd53457aac52a904793ff77eb83afc1c002e12d40de0f2d953b7c89d6749afe`。离线部署仍需另行准备 [values.yaml](values.yaml) 指定摘要的数据库镜像。验证步骤见 [K3s 演练](../../dev/k3s/README.md#mariadb-drill)。
