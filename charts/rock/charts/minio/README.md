# Rock MinIO

Rock 维护的单实例子 Chart，随父包离线分发。它不依赖 Bitnami Chart、公共模板、Operator 或 CRD。Chart 版本与上游程序版本独立。上游社区仓库已归档；Rock 维护部署逻辑，不代表已有上游安全维护或 Rock 发布的镜像。启用前需审查构建来源和补丁，使用支持非 root 运行、提供 `minio` 命令 的镜像。禁止浮动标签。没有高可用或自动异地备份。

## 安装顺序

1. 在目标命名空间预置管理员 Secret `rock-minio-admin`，键 `root-user`、`root-password`。单独准备应用 Secret `rock-s3-client`，键 `access-key`、`secret-key`。不要通过明文 Helm values 传密码。
2. 默认已启用 `docker.io/cloudpirates/image-minio` 第三方加固镜像，固定摘要见 [values.yaml](values.yaml)。Chart 直接执行 `minio`，避免包装脚本重复添加 server。仅在使用自备且入口已经为 minio 的镜像时设置 `minio.image.command=""`。以下为可选覆盖，`objectStorage.enabled=false` 时不切换快照后端。

```yaml
minio:
  enabled: true
  image:
    registry: registry.example.org
    repository: infrastructure/minio
    digest: "sha256:<64位十六进制摘要>"
  auth:
    existingSecret: rock-minio-admin
  persistence:
    size: 10Gi
```

3. 管理员通过 `kubectl -n <namespace> port-forward svc/rock-minio 19000:9000` 连接（示例 Release 名 `rock`）。使用已安全配置的 `mc` 管理别名建立私有桶 `rock`、创建应用用户并绑定以下策略。Chart 不自动创建桶或用户，管理员 Secret 只供 MinIO 使用。

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Action": ["s3:GetObject", "s3:PutObject"],
    "Resource": ["arn:aws:s3:::rock/sources/v1/*"]
  }]
}
```

4. 按[父 Chart](../../README.md)启用 S3 客户端。更改桶名时同步修改策略，`minio.region` 与 `objectStorage.region` 必须一致。端口默认 9000，镜像拉取凭证使用 `image.pullSecrets` 字符串列表。

## 升级和恢复

`persistence.existingClaim` 指定现有专用 PVC；否则 StatefulSet 使用 `persistence.storageClass` 和 `persistence.size` 创建 `data-<release>-minio-0`。默认使用集群 StorageClass。UID/GID 65532 需可写。卸载保留自动创建的数据卷，但删除命名空间会删除卷。不得与数据库或源码卷共用。调整不可变卷模板参数时需按维护窗口迁移到新卷，不能依赖 Helm 原地替换。升级或回滚前停止写入并成套备份、验证恢复；不要让不同程序版本直接接管未验证的旧目录。
