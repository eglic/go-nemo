# nss-nemo 架构

## 设计原则

1. **结构对齐优先**：磁盘格式、类型编号、元数据结构按 C++ Nemo 实现，而不是另起炉灶。
2. **API 兼容用于验证**：Python facade 的目标是无修改运行 py-nemo 测试集。
3. **兼容边界显式化**：文件结构对齐由 golden 文件双向验证背书，未覆盖的特性仍单独标注。
4. **语义先于微优化**：先保证 Read-Committed、事务可见性、SAVEPOINT 与 DML 语义正确，再处理 SIMD 与性能基线。

## 分层与 C++ 模块映射

| C++ 模块 | Go 对应 | 状态 |
|---|---|---|
| `types::Value` / `types/*` | `engine.Value`、`engine/value.go` | `TypeID` 数值对齐，覆盖测试集类型 |
| `storage::TypeSerializer` | `engine/format_type.go` | 小端二进制序列化，含 JSON tag 编码 |
| `storage::RecordBuilder/RecordView` | `engine/format_record.go` | 40 字节记录头、null bitmap、offset 数组 |
| `storage::Page/TablePage` | `engine/format.go`、`engine/format_record.go` | 8 KB slotted page、CRC32C、页链 |
| `sql::SQLState` / catalog | `engine/format_state.go` | `NEMOSTA1` / `NEMOCAT1` 页链 |
| `sql::Lexer/Parser/AST` | `engine/sqlx.go` | 手写词法 + 递归下降，覆盖测试集 SQL |
| `api::query_engine` | `engine/execx.go` | DDL/DML/SELECT/JOIN/聚合/集合运算/RETURNING |
| `execution::FunctionRegistry` | `engine/functions.go` | 内置函数注册表 |
| `transaction::*` | `engine/tx.go` | Read-Committed、pending 行集、SAVEPOINT 栈 |
| `wal::*` / checkpoint | `engine/wal.go`、`engine/engine.go` | 完整 WAL 记录、ARIES analysis/redo/undo、CLR、checkpoint、`master.nm` |
| `python/module.cpp` | `bindings/go/main.go` + `python/nemo/_nemo.py` | c-shared C ABI + ctypes facade |
| `api::api_internal` | `driver/driver.go` | `database/sql` 驱动 |

## 并发模型

- `DB.mu` 保护表/序列/视图/索引映射；`Table.mu` 保护单表行、标志与记录 ID。
- 读路径允许多连接并发；同一张表写互斥；不同表可并行写。
- 事务 `pending` 表记录新增/变更行下标；读路径用 `rowVisibleForTx` 判断 committed 或本事务 pending。
- SAVEPOINT 保存 `pending` 快照；`ROLLBACK TO` 隐藏其后的新增行并弹出其上层 savepoint。

## 持久化路径

1. 写页前先由 `PagedFile.walHook` 追加 `PageWrite`（before/after 全页镜像），保证 WAL 先于数据页落盘。
2. `Flush()`：在隐式事务中将可见行写入表页链，重写 `NEMOSTA1` 状态链与 `NEMOCAT1` catalog 链，刷新 `DatabaseHeader`。
3. `Checkpoint()`：刷新数据与 WAL，写 `CheckpointBegin/CheckpointEnd`，更新 `DatabaseHeader.CheckpointLSN` 与 `master.nm`，再截断安全 WAL 段。
4. `Open()`：校验 `data.nm` 头与页，执行 `recoverWAL()` 的 analysis/redo/undo，再加载状态、catalog 与表页；损坏 WAL 记录会直接拒绝打开。
5. `TablePage` 的 slot offset 与 upper bound 使用 C++ `sizeof(PageHeader)`（40）而非序列化头长（36）作为坐标原点；Go 保留这一 4 字节偏移以读取 C++ golden 文件。
6. 行可见性由 1 字节标志表达：`committed` 与 `deleted`；回滚行不会进入持久化页链。

## Python 绑定

- Go 侧导出 `nemo_open/close/flush/checkpoint/begin/commit/rollback/exec/version/free_string`。
- `nemo_exec` 使用 JSON-over-C ABI 传递 SQL 参数与结果，避免手写变长结构体跨语言 ABI。
- `_nemo.py` 复现 pybind11 模块的类与属性，包括 `Connection` 上的活动事务状态：SQL `BEGIN/COMMIT/ROLLBACK` 会绑定/结束原生事务，后续 `execute` 自动携带 `txid`。
- `RETURNING` 语句由绑定层路由到 `Query` 路径，确保结果列和行返回给 Python。

## 驱动层

- `driver.Driver.Open` 解析 DSN 并从进程级 registry 获取或创建共享 `engine.DB`。
- `Conn` 实现 `ExecContext`、`QueryContext`、`BeginTx`、`Ping`；`Stmt` 实现 Context 变体。
- `engine.Value` 到 `driver.Value` 的映射按 `TypeID` 完成：整数/日期时间→`int64`，浮点→`float64`，字符串/JSON/网络类型→`string`，字节类型→`[]byte`。

## 验证与剩余工作

当前验证覆盖 `go test`、`go vet`、`go test -race`、py-nemo 全量 Python 测试、C++ ↔ Go golden `.nm` 双向读取、双向 crash/loser undo、32 用例 SQL/错误类型差分矩阵（12 个 C++ 已知差异标记）以及 10,000 行只读扫描/聚合基线。多值 `VALUES` 批量写入已验证，profiling 驱动的 `fromRows` 优化已完成；SIMD 仍暂不启用，advisory lock 保持与 C++ 一致的 best-effort 语义。剩余重点是按需扩展差分矩阵与显式 `BulkInsert` API，详见 `docs/performance.md`。
