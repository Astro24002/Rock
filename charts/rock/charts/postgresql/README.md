# Rock PostgreSQL

开发预览，适用于 Rock Schema 71、72。离线导入工具仍要求源库为 71，导入后由父 Chart 升级到 72。单实例 PostgreSQL 18.7，镜像按摘要固定。此子 Chart 只负责数据库；Rock 父包负责应用连接、迁移、初始化及 NetworkPolicy。默认安装仍使用 MariaDB。不要用正式版 0.5.0 镜像或原数据库卷测试。

## 内置新装

从仓库根目录按[父包说明](../../README.md)构建匹配的 Rock 镜像，准备 `rock-secret` 中的 `credential-keyring.json`。另建 `rock-postgresql-auth` Secret，包含两个非空、不同的随机密码：`postgres-password` 仅供数据库管理员使用，`password` 供 Rock 及迁移程序使用。通过密钥管理系统注入，不写入 values 或命令行。

```yaml
mariadb:
  enabled: false
postgresql:
  enabled: true
  auth:
    existingSecret: rock-postgresql-auth
    username: rock
    database: rock
  persistence:
    size: 8Gi
```

将以上配置合入新安装的 values。保留 `externalDatabase.engine` 默认值，内置模式不使用外部连接。Rock 等待数据库后，从镜像 `/postgresql` 执行迁移，再创建初始管理员。应用账号不是超级用户，在专用库有 CONNECT 和 public schema 的 USAGE、CREATE 权限，拥有其创建的业务表。

- 内置服务仅供集群内部使用，不启用 TLS。需要支持 NetworkPolicy 的网络插件；父包仅为同命名空间的 Rock Server Pod 放行入站，其他策略可叠加。独立安装子包时需自行配置隔离。
- 数据目录挂载在 `/var/lib/postgresql`。默认 RWO 卷随 StatefulSet 删除而保留，不防止命名空间删除。`persistence.existingClaim` 只接受已核实的专用 PostgreSQL 18 卷。联机渲染检查 `rock.dev/postgresql-major: "18"`，离线渲染不能代替数据核对。扩容前备份，通过支持扩容的 StorageClass 扩展实际 PVC，不直接修改 StatefulSet 卷模板。
- 初始化 SQL 仅在空数据目录执行。更改 Secret 不会更新数据库中已有角色；轮换时同步修改角色密码和 Secret，再重启客户端。不要在原卷上切换数据库主版本。

## 外部新装

设置 `mariadb.enabled=false`、`postgresql.enabled=false`、`externalDatabase.engine=postgresql`。使用独立 PostgreSQL 18 数据库，public schema 可建表，时区 UTC。Rock Secret 另需 `database-dsn` 和 `migration-url`，两者均使用指向同一库的 `postgres://` URI，密码按 URL 编码，使用受信任证书和 `sslmode=verify-full`。迁移账号需保证运行账号能访问表、序列；建议使用同一非超级用户。父包在安装或升级前执行迁移 Job。

## MariaDB 离线导入

仅用于隔离验证。禁止通过原 Release 的 `helm upgrade` 切换引擎。预检会拒绝数据库模式变更；不要绕过检查。导入工具不包含在服务镜像中，使用匹配的源码运行。

1. 先在副本上把 MariaDB 升到干净的 Schema 71。停止所有写入者、控制器和迁移任务，备份并验证可恢复性，保留原库、密钥环、源码卷或对象存储。工具仅复制数据库，不复制对象、卷或密钥。
2. 准备全新的 PostgreSQL 18 专用空库。内置模式使用独立 Release 和独立 PVC，在上面的配置中额外设置 `databaseRestore=true`、`bootstrap.enabled=false`、`sourceSnapshots.enabled=false`，此时 Rock 副本数为零。外部模式在安装 Rock **之前** 导入。使用受控连接，例如管理员临时端口转发，不公开数据库端口。
3. 通过受保护的环境变量设置 `ROCK_IMPORT_MARIADB_DSN`（原生 MySQL DSN，只读账号）和 `ROCK_IMPORT_POSTGRES_URL`（PostgreSQL URI，使用应用账号，可通过 `PGPASSWORD` 传密码）。从仓库根目录执行：

   ```bash
   go -C backend run ./cmd/rock-pg-import
   go -C backend run ./cmd/rock-pg-import -apply
   ```

   第一条执行全部复制与约束检查后回滚；核对表数、行数和来源后才执行第二条。工具在单个目标事务中建立基线、复制数据、校验计数与外键、恢复自增序列并写入版本 71。提交结果不明时先检查目标，禁止清空后盲目重试。
4. 核对登录、团队、凭证解密、快照原文和历史集成。启动目标时沿用原密钥环，内置模式关闭 `databaseRestore`，两种模式均保持 `bootstrap.enabled=false`。恢复匹配的源码存储，先隔离外部业务副作用，再验证可写性。不要让两套控制器同时消费同一批业务记录。
5. 切流前失败可停掉目标并恢复原实例；切流后若已有新写入，先停写并对账，不能直接切回。无反向同步、无跨引擎降级脚本。后续 PostgreSQL 备份应在独立空库演练逻辑恢复，保留匹配的密钥环和对象备份。
