# nss-nemo 架构

读者是维护引擎、评审设计与排查存储问题的开发者。SQL 类型与语法见[SQL 参考](sql.md)，性能口径见[性能基线](performance.md)。

## 背景与目标

nemo 是用 Go 实现的嵌入式关系型数据库，以库的形式运行在应用进程内，不提供独立服务。0.4 起使用自有磁盘格式，不再以 外部参考引擎 或 nemo-py 的二进制兼容为目标；设计优先级依次为数据正确性、可验证性、可演进性，最后才是性能。

## 范围与非目标

当前范围包括 SQL 解析与执行、事务与 MVCC、页缓存与粗粒度行存储、磁盘 B+ 树、WAL 与恢复、`database/sql` 驱动、CLI 与本地 Web 控制台。

当前非目标如下：

- 独立服务端、网络协议、多租户与权限系统。
- 外部/nemo-py 双向格式兼容；旧 Go 格式不提供迁移器。
- 多进程写协调；当前锁是 best-effort 的本地文件锁。
- 生产级容量承诺、百万行基准和完整故障注入矩阵。
- Python 绑定；主线不再维护 Python 包或 C ABI。

## 总体结构

```mermaid
flowchart LR
    APP[Go 应用] --> DRV[database/sql 驱动]
    CLI[CLI / Web] --> ENG[engine]
    DRV --> ENG
    ENG --> SQL[SQL 解析与执行]
    ENG --> TX[事务与 MVCC]
    ENG --> ST[页缓存、B+ 树、WAL 与恢复]
```

| 模块 | 职责 |
| --- | --- |
| `engine/format*.go` | 8KB 页、记录、类型序列化、state/header 编解码 |
| `engine/sqlx.go` | 词法、递归下降解析、AST |
| `engine/execx.go` | DDL、DML、查询、聚合、窗口、集合运算、索引探测 |
| `engine/tx.go` | 事务生命周期、私有写集、保存点、提交协议 |
| `engine/mvcc.go` | 行版本链、快照物化、冲突检测、版本回收 |
| `engine/row_access.go` | 共享表的按需行解码与有界 LRU 行窗口 |
| `engine/external*.go` | 只读 SQLite schema、简单查询下推与回退 |
| `engine/engine_json_encoding.go` | JSON 文档编解码 v1：ord 键序、off 表、嵌套数组、重复键拒绝 |
| `engine/engine_json_doc.go` | JSON chunk 页（PageType=7）、DocRef、链读/写/释放 |
| `engine/engine_json_engine.go` | JSON 引擎：main.jb、J*.wal、集合目录 JSC1、CRUD、恢复 |
| `engine/engine_json_sql.go` | JSON 集合的 SQL 表面：虚拟表、INSERT/UPDATE/DELETE、原型校验 |
| `engine/engine_json_access.go` | DB 懒加载 JSON 引擎与元数据暴露 |
| `engine/engine_json_patch.go` | v2 原地补丁：标量槽/字符串余量覆盖、跨 chunk 回退 |
| `engine/btree_mutate.go` | B+ 树增量 put/remove（分裂/删除，供 JSON 与索引使用） |
| `engine/index.go`、`btree.go` | 索引探测与磁盘 B+ 树 |
| `engine/wal.go` | WAL 段、记录、analysis/redo/undo、checkpoint |
| `engine/engine.go` | 打开/关闭、刷页、checkpoint、恢复入口 |
| `engine/engine_nemo_state.go` | state v8：注释、长度、ARRAY 元素类型、复合约束、ENUM、JSON 原型 |
| `nemo` | 每目录共享 Runtime：engine.DB、引用计数、串行执行器、逻辑连接 |
| `exclusive` | 维护专用独占入口：绕过 Runtime 直接打开 engine |
| `driver` | Managed `database/sql` 适配：DSN、Runtime 逻辑连接 |
| `cmd/nemo`、`cmd/nemo/web` | 命令行与本地 Web 控制台 |

## 关键流程

### 提交

事务在 `Begin` 时捕获 `commitTS` 作为快照。写操作修改事务私有视图，并按逻辑 rowID 记录 dirty 行；读自己的写优先看私有视图。

提交在 `DB.mu` 内执行：

1. `computeDeltasLocked` 生成行级变更并做按行写写冲突检测。
2. insert-only 提交走页追加，update/delete 走页内追加与 slot 擦除；表有二级索引时，本次提交失效相关索引根，查询退回哈希缓存。其它无法走快速路径的表生成完整 overlay 并重写页链。
3. 追加 WAL commit 记录。
4. `installDeltasLocked` 把已持久化的变更安装到共享表与版本链。
5. 推进 `publishTS` 与 `commitTS`，新快照才能看到本次提交。

快速路径只写受影响的页，不 compact 已有 record slot，因此旧快照持有的 RecordID 仍然有效。索引根失效后 state 写 0，查询通过 `ensureIndexCache` 扫描当前行兜底；checkpoint 才从全表重建 B+ 树并发布新根。

页写或 WAL append 失败时追加 abort/end，不安装内存版本；Checkpoint、Close 与 TRUNCATE 在存在活跃事务时拒绝执行。

### 读取

共享表只保留 RecordID/RowID/Flags 等句柄，行值通过 `rowAt` 从磁盘页解码，并放入有界行窗口。page cache 命中时 `rowAt` 借用只读镜像，避免每行复制 8KB。

显式事务和非事务旧快照都用 `lazySnapshotView` 记录可见 RowID，行值在 `rowAt` 时从版本链解析。非事务当前查询直接读共享表。当快照早于 `publishTS` 时走版本链，否则读当前行。索引探测只产生候选超集，最终结果仍由 WHERE 完整求值。

### 恢复与检查点

`Open` 校验 `main.nm` 头与页，执行 WAL 的 analysis/redo/undo，再加载 state。state 包含表、约束、索引根；逻辑 RowID 写在记录头，Open 扫描表页重建 `RecordID`/`RowID`。version-log 根与 content version 在数据库 header。

`Checkpoint` 不再重写表页：它刷新 state、索引、free bitmap 与 header，写 `CheckpointBegin/CheckpointEnd` 与 `master.ms`，更新 `DatabaseHeader.CheckpointLSN`，再截断安全 WAL 段。`VACUUM` 才执行全表重写与尾页回收。

## 数据与存储

`main.nm` 页 0 是 128 字节 `DatabaseHeader`，页大小 8192 字节。表页是 slotted page；记录由记录头、null bitmap、定长区与变长 offset 数组组成。表数据由表页 slot 定位，记录头保存逻辑 RowID；state 只保存根页与 schema。

单条记录必须能放进一个空表页（页 8192B 扣页头、表页头、slot 与记录头后约 8KB）。NEMO 表引擎不实现溢出页：超限记录在分配任何页之前就被拒绝并报 `row too large`，因此失败插入不会增长文件。TEXT/BLOB/JSON 这类长内容规划到独立的 FT/LFS/JSON 表引擎，不塞进 NEMO 表。

数据库目录只有 `main.nm`、`wal/`（NEMO 段名 `N*.wal`，JSON/KV 规划为 `J*`/`K*`）和 checkpoint 后的 `master.ms`。约束、逻辑行 ID、B+ 树根、version-log 根和 content version 都在 `main.nm` 内；不再生成 JSON sidecar。

WAL 记录包含事务控制、页写、CLR 与 checkpoint 状态；页写保存 before/after 全页镜像，page 0 也纳入 WAL。

state v8 保存表/列 COMMENT、VARCHAR 长度、`ARRAY(SUBTYPE,LEN)` 声明、表级复合 UNIQUE/PRIMARY KEY、全局 ENUM 定义、JSON TABLE 原型与对象数组子表关系。对象数组的 `$` Doc 仍是真相，隐藏子表是用于关系查询的附加物化结构。

## 风险与取舍

| 风险 | 现状 | 取舍 |
| --- | --- | --- |
| checkpoint/Close | 只写元数据，不压缩表页 | 删除后的空间回收依赖显式 VACUUM |
| UPDATE/DELETE | 无索引时扫描全表定位目标 | 写只改目标 slot，但读放大仍是 O(N) |
| 索引表 | DML 后根失效，checkpoint 重建 B+ 树 | 写入不再全表重写，但首次索引查询/checkpoint 有 O(N) 成本 |
| Open 成本 | 从表页扫描重建 RecordID/RowID | 大库启动是 O(rows)，后续做增量句柄加载/校验 |
| 行窗口容量 | 解码行按 LRU 保留 | 容量过小会重复解码，过大则内存上升 |
| 多进程 | 打开目录默认取独占进程锁；崩溃后按 PID 回收 | 不提供多进程协调；需要服务端模式 |
| 外部 SQLite | 简单单表 SELECT 下推到 SQLite | JOIN/聚合/复杂表达式回退并可能整表物化 |
| JSON 对象数组 | `$` 文档 + 隐藏子表，INSERT/UPDATE 同步 | 子表 JOIN/路径映射尚未自动化，复杂更新仍按父文档重写 |

## 验证

`go test ./...`、`go vet ./...` 与 `go test -race ./engine ./driver` 通过。跨实现 golden、双向 crash 和差分矩阵已随兼容目标一起退役；当前测试覆盖自有格式的恢复、约束、索引根、稀疏写路径与无 sidecar 目录。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 2.0 | 按自有格式与稀疏写路径重写架构文档 |
