# R8 PostgreSQL 本地演练

2026-12-28，开发分支 Schema 71。运行 `HELM=.local/k3s/tools/helm bash dev/k3s/drill-postgresql.sh`，仅使用临时 Docker 数据库，未读写 K3s 或业务数据库。

- 源库 MariaDB 11.4 从空库执行迁移 1 至 71，目标使用子 Chart 渲染出的 PostgreSQL 18.7 镜像与初始化 SQL。独立空库从基线 71 初始化并建立管理员。
- 源库额外字段被拒绝。非法布尔值导致事务回滚，目标不残留表。默认预演也不保留表。正式导入 `tables=84 rows=15 committed=true`，包含空表和样例数据，并非 84 张表都有数据。再次导入被拒绝，迁移器再次执行显示 `no change`。
- 核对中文团队名、团队重复约束、成员生成列、分支大小写、摘要与二进制字段、历史自增序列。普通 PostgreSQL 账号启动服务，`/readyz` 成功，管理员登录返回 `PASSWORD_CHANGE_REQUIRED`。
- 未验收：K3s 重建和备份恢复、真实 MariaDB 数据、大小写与排序兼容、并发事务、原密钥解密及快照读取、完整 CI 和发布回归。开发预览不改变默认数据库。
