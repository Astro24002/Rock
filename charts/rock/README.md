# Rock Helm Chart

`rock` 将 Web 控制台、API、项目 CI、制品核验、联合验证、部署与观测控制器部署为一个单副本 Deployment。包内包含 [Bitnami NGINX](https://artifacthub.io/packages/helm/bitnami/nginx) 子 Chart `25.2.22`，请求经 `rock-nginx:80` 转发到 `rock-api:8090`。以下命令使用 `rock` 作为发布名和命名空间。

项目验证和联合验证默认关闭。按[运行配置](../../docs/rock/artifact-plan.md#运行配置)准备现有 ConfigMap 的 `policies.json` 和 Argo 服务账号后，使用 `--set verificationPolicyConfigMap=rock-verify-v1` 启用。策略变更时使用新的 ConfigMap 名称。先完成迁移 45 及所有控制器升级，再按[联合验证](../../docs/rock/operations.md#测试部署联合验证)配置测试绑定的专用验证器。

`directDeployments` 默认 `false`，只开放部署、恢复、维护预演和记录查询。按下文完成数据库迁移，配置验证器、隔离命名空间和最小权限凭证后，可用 `--set directDeployments=true` 启用非生产直接部署、历史恢复、滚动重启和扩缩容。此开关也启动后台消费，重新启用时会继续核对未结动作。维护和已有副本数调整还要求目标连接凭证可在目标命名空间 `list horizontalpodautoscalers.autoscaling`。参见[部署运行说明](../../docs/rock/operations.md#直接部署)及[运行详情维护](../../docs/rock/operations.md#运行详情维护)。生产环境审批在团队内单独授权，批准不会开启生产执行。

`runtimeObserver` 和 `runtimeLogs` 独立控制采样与日志，均默认关闭。采样在只读预演的权限上需要目标命名空间内的 ReplicaSet、Pod 列表权限；日志另需 `get pods/log`。Chart 不给目标集群授权。当前只适用于单副本及隔离测试环境，参见[运行数据](../../docs/rock/operations.md#运行数据)。

v0.1.0 需要迁移至 **52**，包含预发审批消费记录。`telemetry.prometheusURL`、`telemetry.lokiURL`、`telemetry.alertmanagerURL`、`telemetry.jaegerURL` 为空时分别停用对应查询。填写受信任的 HTTPS 基地址，不带用户信息、凭证或查询串；身份认证交给受控网关，采集侧必须提供三个范围标签，Jaeger 另需组件标签。`runtimeLogs` 不控制 Loki。参见 [D6 接入与观测](https://github.com/Astro24002/Rock/blob/v0.1.0/docs/rock/operations.md#d6-接入与观测)。

需要外部 MariaDB、集群可拉取的镜像和预先创建的 Secret。Argo Workflows 由平台管理员另行接入。当前 Docker Workspace Worker 和 Web IDE / SSH Gateway 需要单独部署，此包不会挂载 Docker Socket 或创建用户工作区 Pod。

## 准备镜像

从 [GitHub Release](https://github.com/Astro24002/Rock/releases/tag/v0.1.0) 下载三个附件到同一个空目录。镜像归档为 Linux/amd64，不包含 MariaDB、NGINX 和 Argo 的镜像。离线部署还需单独镜像同步这些依赖。首次使用旧预览版的节点请改用新摘要或确保节点的本地标签已替换。

```bash
gh release download v0.1.0 -R Astro24002/Rock
sha256sum -c SHA256SUMS
docker load -i rock-controlplane-0.1.0-linux-amd64.tar.gz
CHART=./rock-0.1.0.tgz
IMAGE=registry.example.com/rock/controlplane
docker tag rock-controlplane:0.1.0 "$IMAGE:0.1.0"
docker push "$IMAGE:0.1.0"
```

将 `IMAGE` 改为实际镜像仓库路径。若所有集群节点均已导入 `rock-controlplane:0.1.0`，设置 `IMAGE=rock-controlplane` 并跳过打标签和推送。生产形态的镜像管理建议传 `--set-string image.digest=sha256:...` 固定目标仓库返回的 manifest 摘要；该值不是附件校验和。`image.tag` 与 `image.digest` 不可同时指定，API、迁移和初始化共用同一镜像。

也可以从源码根目录自行构建：

```bash
IMAGE=registry.example.com/rock/controlplane
CHART=./charts/rock
docker build -f backend/Dockerfile.controlplane -t "$IMAGE:0.1.0" backend
docker push "$IMAGE:0.1.0"
```

## 准备数据库和密钥

在 MariaDB 中预先创建专用数据库。新库需要迁移账号具备建表和修改表结构的权限。准备集群可达的连接串，在仓库外的受保护目录 `$SECURE` 下分别保存为两个无尾随换行的文件，替换下方示例中的主机、库名和账号密码。

| 文件 | 内容示例 |
| --- | --- |
| `database-dsn` | `rock:password@tcp(mariadb.db.svc:3306)/rock?parseTime=true&loc=UTC` |
| `migration-url` | `mysql://rock:password@tcp(mariadb.db.svc:3306)/rock?multiStatements=true` |

**已有 Rock 数据库必须复用原来的 `credential-keyring.json`**，否则无法解密已保存的凭证。仅在新库首次安装时生成并安全备份密钥文件。

```bash
SECURE=/secure/path
umask 077
if [ ! -e "$SECURE/credential-keyring.json" ]; then
  printf '{"active_key_id":"v1","keys":{"v1":"%s"},"idempotency_key":"%s"}\n' \
    "$(openssl rand -base64 32)" "$(openssl rand -base64 32)" > "$SECURE/credential-keyring.json"
fi
```

命名空间已有时跳过创建。Secret 必须在 Helm 执行安装前存在。

```bash
kubectl create namespace rock
kubectl -n rock create secret generic rock-config \
  --from-file="$SECURE/database-dsn" \
  --from-file="$SECURE/migration-url" \
  --from-file="$SECURE/credential-keyring.json"
```

## 首次安装

空库需初始化首个管理员和团队。在 `$SECURE/bootstrap.json` 写入以下结构，使用新生成的两个 UUID 和实际管理员邮箱。将初始密码单独存入权限为 `0600` 的 `$SECURE/admin-password.txt`。

```json
{
  "user": {"id": "11111111-1111-4111-8111-111111111111", "email": "admin@example.com", "display_name": "Admin"},
  "team": {"id": "22222222-2222-4222-8222-222222222222", "slug": "platform-team", "name": "Platform"},
  "platform_admin": true,
  "grant_reference": "initial-governance-bootstrap"
}
```

```bash
kubectl -n rock create secret generic rock-bootstrap \
  --from-file="$SECURE/bootstrap.json" --from-file="$SECURE/admin-password.txt"
helm install rock "$CHART" -n rock --wait --timeout 10m \
  --set-string image.repository="$IMAGE" --set bootstrap.enabled=true
```

迁移和初始化按顺序执行。初始化成功后删除临时 Secret 和初始密码文件。若初始化已成功但安装后续步骤失败，重试时关闭 `bootstrap.enabled`，避免在已有账号的库上重复初始化。

```bash
kubectl -n rock delete secret rock-bootstrap
```

## 已初始化的数据库或升级

```bash
helm upgrade --install rock "$CHART" -n rock --wait --timeout 10m \
  --set-string image.repository="$IMAGE" --set bootstrap.enabled=false
```

升级前备份数据库、密钥与当前 values，升级时显式传入自定义 values。默认在安装和升级前执行迁移，Helm 回滚不会撤销数据库变更。数据库不兼容旧版本时不要直接降级，先停止写入并在独立库恢复备份。由外部工具管理迁移时设 `migrations.enabled=false`，可省略 `migration-url`。更新 `rock-config` 后重启 `rock-api` Deployment 加载新配置。

## 访问

默认仅暴露 ClusterIP。运行 `kubectl -n rock port-forward svc/rock-nginx 8090:80` 后打开 `http://127.0.0.1:8090/login`，就绪检查路径为 `/readyz`。

使用 HTTPS 时，在安装或升级命令中追加 `-f rock-values.yaml`。下例复用同一命名空间中的 TLS Secret。`publicOrigin` 应与浏览器访问的协议、主机和端口一致，不带路径或末尾斜杠。

```yaml
publicOrigin: https://rock.example.com
nginx:
  ingress:
    enabled: true
    ingressClassName: nginx
    hostname: rock.example.com
    extraTls:
      - hosts: [rock.example.com]
        secretName: rock-example-tls
```

私有控制面镜像可设置 `imagePullSecrets: [{name: rock-pull}]`。默认不挂载 Kubernetes API 令牌。需要平台映射 Secret 时，通过 `serviceAccountName` 指定已按目标命名空间授权的账号，Chart 不创建 RBAC 授权。

## 检查和重新打包

```bash
helm lint charts/rock --strict --with-subcharts
helm package charts/rock --destination charts
helm template rock charts/rock-0.1.0.tgz -n rock --set bootstrap.enabled=true
```

依赖已随源码打包。需要按 `Chart.lock` 重新下载时运行 `helm dependency build charts/rock`。
