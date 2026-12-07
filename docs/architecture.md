# nss-nemo 架构

读者是维护引擎、评审设计与排查存储问题的开发者。SQL 类型与语法见[SQL 参考](sql.md)，性能口径见[性能基线](performance.md)。

## 背景与目标

nss-nemo 是用 Go 实现的嵌入式关系型数据库，以库的形式运行在应用进程内，不提供独立服务。0.4 起使用自有磁盘格式，不再以 C++ Nemo 或 nemo-py 的二进制兼容为目标；设计优先级依次为数据正确性、可验证性、可演进性，最后才是性能。

## 范围与非目标

当前范围包括 SQL 解析与执行、事务与 MVCC、页缓存与粗粒度行存储、磁盘 B+ 树、WAL 与恢复、`database/sql` 驱动、C ABI。

当前非目标如下：

- 独立服务端、网络协议、多租户与权限系统。
- C++/nemo-py 双向格式兼容；旧 Go 格式不提供迁移器。
- 多进程写协调；当前锁是 best-effort 的本地文件锁。
- 生产级容量承诺、百万行基准和完整故障注入矩阵。
- 已发布的 Python 包；`nemo` 包仍在重新设计。
- 命令行工具已在新分支开发，但尚未合并到主线。

## 总体结构

```mermaid
flowchart LR
    APP[Go 应用] --> DRV[database/sql 驱动]
    APP --> API[C ABI]
    DRV --> ENG[engine]
    API --> ENG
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
| `engine/index.go`、`btree.go` | 索引探测与磁盘 B+ 树 |
| `engine/wal.go` | WAL 段、记录、analysis/redo/undo、checkpoint |
| `engine/engine.go` | 打开/关闭、刷页、checkpoint、恢复入口 |
| `driver` | `database/sql` 适配、DSN、进程内句柄 registry |
| `bindings/go` | c-shared C ABI，JSON 边界 |

## 关键流程

### 提交

事务在 `Begin` 时捕获 `commitTS` 作为快照。写操作修改事务私有视图，并按逻辑 rowID 记录 dirty 行；读自己的写优先看私有视图。

提交在 `DB.mu` 内执行：

1. `computeDeltasLocked` 生成行级变更并做按行写写冲突检测。
2. 无索引表的 insert-only 提交走页追加；update/delete 走页内追加与 slot 擦除。其它表生成完整 overlay 并重写页链。
3. 追加 WAL commit 记录。
4. `installDeltasLocked` 把已持久化的变更安装到共享表与版本链。
5. 推进 `publishTS` 与 `commitTS`，新快照才能看到本次提交。

快速路径只写受影响的页，不 compact 已有 record slot，因此旧快照持有的 RecordID 仍然有效。索引表的 B+ 树在 state 序列化前重建，根写入 state，WAL 成功后才发布到内存索引。

页写或 WAL append 失败时追加 abort/end，不安装内存版本；Checkpoint、Close 与 TRUNCATE 在存在活跃事务时拒绝执行。

### 读取

共享表只保留 RecordID/RowID/Flags 等句柄，行值通过 `rowAt` 从磁盘页解码，并放入有界行窗口。page cache 命中时 `rowAt` 借用只读镜像，避免每行复制 8KB。

显式事务首次访问表时用 `lazySnapshotView` 记录可见 RowID，行值在 `rowAt` 时从版本链解析；更老的只读快照仍可能退回 `snapshotTable`。非事务查询直接读共享表。当快照早于 `publishTS` 时走版本链，否则读当前行。索引探测只产生候选超集，最终结果仍由 WHERE 完整求值。

### 恢复与检查点

`Open` 校验 `data.nm` 头与页，执行 WAL 的 analysis/redo/undo，再加载 state。state 包含表、约束、索引根；逻辑 RowID 写在记录头，Open 扫描表页重建 `RecordID`/`RowID`。version-log 根与 content version 在数据库 header。

`Checkpoint` 刷新数据与 WAL，写 `CheckpointBegin/CheckpointEnd` 与 `master.nm`，更新 `DatabaseHeader.CheckpointLSN`，再截断安全 WAL 段。

## 数据与存储

`data.nm` 页 0 是 128 字节 `DatabaseHeader`，页大小 8192 字节。表页是 slotted page；记录由记录头、null bitmap、定长区与变长 offset 数组组成。表数据由表页 slot 定位，记录头保存逻辑 RowID；state 只保存根页与 schema。

数据库目录只有 `data.nm`、`wal/` 和 checkpoint 后的 `master.nm`。约束、逻辑行 ID、B+ 树根、version-log 根和 content version 都在 `data.nm` 内；不再生成 JSON sidecar。

WAL 记录包含事务控制、页写、CLR 与 checkpoint 状态；页写保存 before/after 全页镜像，page 0 也纳入 WAL。

## 风险与取舍

| 风险 | 现状 | 取舍 |
| --- | --- | --- |
| Open 成本 | 从表页扫描重建 RecordID/RowID | 大库启动是 O(rows)，后续做增量句柄加载/校验 |
| checkpoint/Close | 仍重写表页与 state | 和 VACUUM/压缩一起做增量维护 |
| UPDATE/DELETE | 无索引时扫描全表定位目标 | 写只改目标 slot，但读放大仍是 O(N) |
| 索引表 | B+ 树每次提交重建 | 先保证根与 WAL 一致，后续做增量索引 |
| 旧快照读取 | 早于 publishTS 的只读路径仍可能整表物化 | DML 已用惰性视图，只读快照后续再做按需解析 |
| 快照物化 | `snapshotTable` 复制可见行 | 长事务内存与表大小相关 |
| 多进程 | advisory lock 为 best-effort | 本地单进程优先 |
| C ABI | JSON 传参/结果 | 大整数和类型映射仍需收紧 |

## 验证

`go test ./...`、`go vet ./...` 与 `go test -race ./engine ./driver` 通过。C++ golden、双向 crash 和差分矩阵已随兼容目标一起退役；当前测试覆盖自有格式的恢复、约束、索引根、稀疏写路径与无 sidecar 目录。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 2.0 | 按自有格式与稀疏写路径重写架构文档 |
