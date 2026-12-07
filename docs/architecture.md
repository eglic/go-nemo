# nss-nemo 架构

读者是维护引擎、评审设计与排查存储问题的开发者。SQL 类型与语法见[SQL 参考](sql.md)。

## 背景与目标

nss-nemo 是用 Go 实现的嵌入式关系型数据库，以库的形式运行在应用进程内，不提供独立服务。磁盘格式以 Nemo C++ 引擎为兼容对象，目标是在 Go 生态中提供可继续维护的 SQL 存储，并让存量 `.nm` 文件可双向读取。

项目处于 v0.1 前的工程化阶段。设计优先级依次为数据正确性、兼容性、可验证性，最后才是性能优化。

## 范围与非目标

当前范围包括 SQL 解析与执行、事务与多版本并发控制（MVCC）、页与记录编码、预写日志（WAL）与恢复、`database/sql` 驱动、C ABI。

当前非目标如下：

- 命令行工具与 WebUI，尚无 `cmd` 实现。
- B+ 树页结构与多列索引，索引仍是内存结构。
- 增量刷盘、页缓存与空闲页回收，提交时仍重写页链。
- CHECK、FOREIGN KEY、CTE、ALTER COLUMN TYPE 等 SQL 特性。
- Python 兼容层，不随仓库发布，只保留本地验证。

## 总体结构

```mermaid
flowchart LR
    APP[Go 应用] --> DRV[database/sql 驱动]
    APP --> API[C ABI]
    DRV --> ENG[engine]
    API --> ENG
    ENG --> SQL[SQL 解析与执行]
    ENG --> TX[事务与 MVCC]
    ENG --> ST[页、WAL 与恢复]
```

图说明：应用经驱动或 C ABI 进入引擎，引擎内部按 SQL、事务、存储三层协作，三者共享同一套 `Value` 与页格式。

| 模块 | 职责 |
| --- | --- |
| `engine/format*.go` | 8KB 页、记录、类型序列化、NST1/NCAT1 元数据链 |
| `engine/sqlx.go` | 词法、递归下降解析、AST |
| `engine/execx.go` | DDL、DML、查询、聚合、窗口、集合运算、索引探测 |
| `engine/tx.go` | 事务生命周期、私有写集、保存点、提交协议 |
| `engine/mvcc.go` | 行版本链、快照物化、冲突检测、版本回收 |
| `engine/wal.go` | WAL 段、记录、ARIES analysis/redo/undo、checkpoint 状态 |
| `engine/engine.go` | 打开/关闭、刷页、checkpoint、恢复入口 |
| `driver` | `database/sql` 适配、DSN、进程内句柄 registry |
| `bindings/go` | c-shared C ABI，JSON 边界 |

## 关键流程

### 提交

事务在 `Begin` 时捕获 `commitTS` 作为快照。写操作只修改事务私有 COW 视图，并按逻辑 rowID 记录 dirty 行；读路径先看私有视图，因此读自己的写。

提交在 `DB.mu` 内按以下顺序执行：

1. `computeDeltasLocked` 生成行级变更并做按行写写冲突检测。
2. 生成仅含本事务写集的 overlay，`persistPagesWith` 用它序列化页链，不把未提交行写入共享表。
3. 追加 WAL commit 记录。
4. `installDeltasLocked` 把已持久化的变更安装到共享表与版本链。
5. 推进 `publishTS` 与 `commitTS`，新快照才能看到本次提交。

页写或 WAL append 失败时追加 abort/end，不安装内存版本；恢复阶段按 loser 事务回滚页写。`Checkpoint`、`Close` 与 `TRUNCATE` 在存在活跃事务时拒绝执行，避免把中间状态落盘。

### 读取

显式事务使用 `snapshotTS` 从版本链物化快照；非事务语句使用当前 `commitTS`。当 `snapshotTS` 小于 `publishTS` 时，读路径走 `snapshotTable`，否则直接读共享表。

索引是内存哈希与排序键结构，覆盖单列等值与范围探测。索引候选集只是 WHERE 的超集，最终结果仍由 WHERE 完整求值；索引不改变语义，只减少扫描范围。

### 恢复与检查点

`Open` 校验 `data.nm` 头与页，执行 WAL 的 analysis/redo/undo，再加载 NST1 状态与 NCAT1 catalog。最后一条残记录可安全截断；中间损坏或空段仍拒绝打开。

`Checkpoint` 刷新数据与 WAL，写 `CheckpointBegin/CheckpointEnd` 与 `master.nm`，更新 `DatabaseHeader.CheckpointLSN`，再截断安全 WAL 段。每次非干净打开后会自动 checkpoint，避免 WAL 跨重启无限增长。

## 数据与存储

`data.nm` 页 0 是 128 字节 `DatabaseHeader`，页大小为 8192 字节，页头 36 字节。表页为 slotted page，slot offset 与 upper bound 使用 C++ `sizeof(PageHeader)=40` 的坐标原点，Go 保留 4 字节偏移以读取 C++ 文件。

记录由 40 字节记录头、null bitmap、定长区与变长 offset 数组组成。表数据通过 NST1 状态链记录的 `RecordID` 定位；catalog 使用 NCAT1 链描述 schema、表、列、索引与序列。

WAL 段头 24 字节，记录头 41 字节，记录类型包括事务控制、页写、CLR 与 checkpoint 状态。页写保存 before/after 全页镜像，page 0 也纳入 WAL。

多 schema 的内部表名键为 `schema.table`，`main.t` 规范化为 `t`。NST1 与 catalog 仍写裸表名加真实 schema id，schema 与 table→schema 映射编码为保留 sequence，以便 C++ 引擎按裸表名打开。

## 风险与取舍

| 风险 | 现状 | 取舍 |
| --- | --- | --- |
| 全库常驻内存 | 所有行在内存，提交时全表重写页链 | 先保证正确性与格式兼容，增量持久化后置 |
| 版本链回收 | 按最老活跃快照裁剪版本并删除空 chain；长事务会保留更多旧版本 | 版本数量与活跃快照时长成正比 |
| 语句级快照 | 显式事务有固定 snapshotTS，非事务语句每次读 commitTS | FROM、索引探测与 JOIN 可能看到不同提交点 |
| DDL 与约束 | CHECK/FK/CTE/ALTER COLUMN TYPE 未实现，NOT NULL 边界不完整 | 不作为当前 SQL 能力承诺 |
| 索引能力 | 内存索引，单列等值/范围，无 B+ 树、多列与 ORDER BY 利用 | 满足当前测试矩阵，后续替换为页结构 |
| 多进程 | advisory lock 为 best-effort | 与 C++ 行为一致，CLI 需要独占锁 |
| C ABI | JSON 传参/结果，大整数存在精度边界 | 绑定层仍需收紧类型映射 |

## 验证

`go test ./...`、`go vet ./...` 与 `go test -race ./...` 均通过；`engine` 语句覆盖率约 56%。C++ ↔ Go golden `.nm` 双向读取、双向 crash 恢复与 32 用例差分矩阵均有测试。

Python 兼容测试集不随仓库发布，README 所述 90 用例只能在本机自备测试集时运行。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 1.0 | 重写架构文档：补充提交协议、MVCC 读路径、范围与非目标、风险表 |
