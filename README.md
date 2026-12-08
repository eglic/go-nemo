# nss-nemo

## 定位

nss-nemo 是用 Go 实现的嵌入式关系型数据库，以库的形式链接进 Go 应用，不启动独立服务进程。项目使用自有磁盘格式，不追求任何外部引擎或旧 facade 的二进制兼容；当前版本为 0.4 开发线，尚未达到生产可用标准。

读者是准备在 Go 应用中嵌入 SQL 存储的开发者。SQL 类型与语法见[SQL 参考](docs/sql.md)，内部设计从[架构](docs/architecture.md)读起；当前实现边界见[兼容性](docs/compatibility.md)。

## 解决的问题

- 嵌入式场景不想引入独立数据库服务与额外运维。
- 希望沿用 `database/sql` 与标准 Go 生态，减少业务侧适配。
- 需要本地事务、崩溃恢复和可演进的自有存储格式，而不是只读文件或内存数据库。

## 核心能力

| 能力 | 说明 |
| --- | --- |
| SQL | DDL、DML、JOIN、聚合、窗口、集合运算、UPSERT、RETURNING、多 schema |
| 事务 | 快照隔离、savepoint；提交先写 WAL 再发布 |
| 存储 | 自有 `data.nm` 格式；页缓存、粗粒度行窗口、磁盘 B+ 树 |
| 完整性 | 主键、复合 UNIQUE/PRIMARY KEY（CHECK 语义）、NOT NULL、CHECK、外键；约束随 state 提交 |
| 元数据 | 表/列 COMMENT、VARCHAR(N) 长度、全局 ENUM；state v7 自描述 |
| JSON | JSON TABLE、PROTOTYPE 默认/校验、顶层/嵌套/数组下标路径、对象数组隐藏子表 |
| 外部数据 | 只读 SQLite schema，简单 SELECT 下推；CSV 通过 load/import |
| 版本 | content version 在 header；MVCC 水位与可选版本日志 |
| 接入 | `database/sql`；独立 CLI 与本地 Web 控制台 |

## 快速开始

前置条件为 Go1.27 及以上，在仓库根目录执行：

```bash
go test ./...
go vet ./...
go test -race ./engine ./driver
```

`-race` 需要可用的 C 工具链。

在 Go 代码中嵌入：

1. 导入驱动 `git.ziima.cn/eglic/nss-nemo/driver`。
2. 用 `sql.Open("nss-nemo", "./data/mydb")` 打开数据库目录。
3. 通过 `database/sql` 执行 SQL。
4. 关闭 `*sql.DB` 释放资源；最后一个句柄关闭时触发 checkpoint。

数据库目录包含 `data.nm`、`wal/`、进程锁文件和 checkpoint 后的 `master.nm`；不再生成 JSON sidecar。默认打开会取独占进程锁，同一目录不能被第二个进程同时打开，关闭时释放。

命令行工具与 Web 控制台已合并到主线：

```bash
go build -o nss-nemo ./cmd/nss-nemo
./nss-nemo --create ./data/mydb
./nss-nemo web ./data/mydb
```

Web 默认绑定 `127.0.0.1:8888`，模板和 assets 通过 `go:embed` 打进二进制。

## 适用边界

- 单进程、本地目录使用；不是多用户服务端，也不提供网络协议。数据库目录默认加独占进程锁，多进程打开会返回 `ErrLocked`。
- 适合中等数据量；checkpoint 只写元数据，VACUUM 才做全表压缩，大库启动仍要扫描表页。
- autocommit、显式事务和旧快照读取都使用惰性快照；带索引表的写入增量持久化并失效索引根，查询回退哈希缓存，checkpoint 再重建 B+ 树。
- 主线包含 `nss-nemo` CLI 和本地 Web 控制台；不提供 Python 绑定。
- 不建议直接承载生产数据；容量、故障注入和长期恢复矩阵仍在建设中。

## 文档

从[架构](docs/architecture.md)开始读；写 SQL 前查[SQL 参考](docs/sql.md)，评估性能看[性能基线](docs/performance.md)。

| 文档 | 内容 | 读者 |
| --- | --- | --- |
| [架构](docs/architecture.md) | 分层、存储、事务与 WAL 设计 | 开发者 |
| [SQL 参考](docs/sql.md) | 类型、语句、表达式、窗口与限制 | 使用与迁移 |
| [CLI 工具](docs/tools.md) | 命令、导入导出与开发进展 | 使用者与维护者 |
| [函数参考](docs/functions.md) | 聚合、窗口、标量函数与边界 | 使用与迁移 |
| [兼容性](docs/compatibility.md) | 格式版本、API 边界与升级规则 | 迁移与集成 |
| [性能](docs/performance.md) | 本机读写基线与测量方法 | 评估者 |
| [Web 控制台](docs/web.md) | 页面、查询历史、探活与关闭 | 使用与运维 |
| [SQL 待办](docs/sql-todo.md) | 已知未实现/受限能力 | 开发与迁移 |
| [实现来源](docs/provenance.md) | 独立实现与代码来源声明 | 评审与合规 |

## 许可

许可为 MIT，原文在[许可证](LICENSE)。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 0.4 | 自有格式、粗粒度行存储、B+ 树与稀疏写路径；移除外部兼容承诺 |
| 2026-12-07 | 0.4 | CLI/Web 合并主线；移除 Python 绑定与旧分支 |
| 2026-12-08 | 0.4 | SQLite 只读下推、CHECKPOINT、state v7、ENUM、JSON TABLE |
