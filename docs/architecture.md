# nss-nemo 架构

## 设计原则

1. **生产引擎目标**：`nss-nemo` 是面向生产的嵌入式数据库引擎，C++ Nemo 是设计参考与存量文件兼容对象，不是项目边界。
2. **结构对齐是约束**：磁盘格式、类型编号、元数据结构尽量按 C++ Nemo 实现，以保持存量 `.nm` 文件互通。
3. **单一有意差异**：SCHEMA 是 Go 相对 C++ 的唯一新增能力差异；其余差异应尽量收敛到标准 SQL 语义。
4. **语义先于微优化**：先保证事务可见性、SAVEPOINT、DML 与 NULL/类型语义正确，再处理 SIMD 与性能基线。
5. **API 兼容用于验证**：Python facade 的目标是无修改运行 py-nemo 测试集，并作为 v0.1 口径的验收基线。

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
| `transaction::*` | `engine/tx.go` | Read-Committed、事务私有 copy-on-write view、SAVEPOINT 全量 view 快照 |
| `wal::*` / checkpoint | `engine/wal.go`、`engine/engine.go` | 完整 WAL 记录、ARIES analysis/redo/undo、CLR、checkpoint、`master.nm` |
| `python/module.cpp` | `bindings/go/main.go` + `python/nemo/_nemo.py` | c-shared C ABI + ctypes facade |
| `api::api_internal` | `driver/driver.go` | `database/sql` 驱动 |

## 并发模型

- `DB.mu` 保护表/序列/视图/索引映射；`Table.mu` 保护共享表行、标志与记录 ID。
- 索引分两层：`IndexMeta` 持久化到 NST1/NCAT1；`Table.indexCache` 是当前视图的运行时索引（按规范化键映射到行，数值键用 `big.Rat` 保证精确比较）。DML 使缓存失效，下次查询按当前行重建；事务私有 view 持有独立缓存，互不污染。锁序固定为 `d.mu` → `t.mu`，避免与提交路径反转。
- 索引探测覆盖单列 `=`/`>`/`>=`/`<`/`<=`/`BETWEEN`（含操作符翻转写法）；候选集只是 WHERE 的超集，最终语义仍由 WHERE 完整求值保证。多列索引与 ORDER BY 利用索引尚未实现。
- `DB.txMu` 独立分配事务 ID，避免与 `DB.mu` 形成锁序反转；写事务不再全局串行。
- `Begin()` 捕获 `DB.commitTS` 作为快照。每行有内存版本链（`rowVersionStore`），`visibleRows(ts)` 按 rowID 重建快照，包含已删除但快照仍可见的旧行。
- 每个事务持有 `views map[string]*Table` 与每表的 `dirty` 逻辑行集合；写操作只修改私有 view，`diffRows()` 只按 `dirty` 生成变更，避免把别人已提交的修改当成自己的写入回退。
- `publishViews()` 在 `DB.mu` 内完成按行写写冲突检测与合并：行的 `begin/end` 晚于事务快照即报冲突；只更新改动行及其版本链，并按最老活跃快照回收旧版本。
- 可见性由 `DB.commitTS` 控制，只在 WAL commit 记录写完后按连续已提交前缀推进；`DB.publishTS` 表示已安装版本的 newest 时间戳。读路径发现 `snapshotTS < publishTS` 时从版本链物化，消除提交期间的提前可见窗口。
- SAVEPOINT 保存并恢复完整 view set 与 `dirty` 集合，因此 UPDATE/DELETE 的 savepoint 回滚同样有效。
- advisory lock 为 best-effort，与 C++ 一致；版本链不跨进程重启，磁盘记录头布局保持不变。

## 持久化路径

1. 写页前先由 `PagedFile.walHook` 追加 `PageWrite`（before/after 全页镜像），保证 WAL 先于数据页落盘。
2. `Flush()`：在隐式事务中将可见行写入表页链，重写 `NEMOSTA1` 状态链与 `NEMOCAT1` catalog 链，刷新 `DatabaseHeader`（page 0 也走 WAL hook）。
3. `Checkpoint()`：刷新数据与 WAL，写 `CheckpointBegin/CheckpointEnd`，更新 `DatabaseHeader.CheckpointLSN` 与 `master.nm`，再截断安全 WAL 段。
4. `Open()`：校验 `data.nm` 头与页，执行 `recoverWAL()` 的 analysis/redo/undo，再加载状态、catalog 与表页；损坏 WAL 记录会直接拒绝打开。
5. `TablePage` 的 slot offset 与 upper bound 使用 C++ `sizeof(PageHeader)`（40）而非序列化头长（36）作为坐标原点；Go 保留这一 4 字节偏移以读取 C++ golden 文件。
6. 行可见性由 1 字节标志表达：`committed` 与 `deleted`；回滚行不会进入持久化页链。
7. SCHEMA：NST1 表名保持裸名，schema 注册表与 `table -> schema` 映射写入保留 sequence 条目；catalog 写真实 `schema_id` + 裸表名。Go 加载时把裸表名还原为内部 `schema.table` 键。

## 多 SCHEMA 实现

- Go 内部表名键为 `schema.table`，`main.t` 规范化为 `t`。
- `DB.schemas` 保存 schema 名到 catalog schema id 的映射，`main` 固定为 1；新 schema id 从当前最大 id 递增，不受 DROP 后编号空洞影响。
- `CREATE SCHEMA` / `DROP SCHEMA` 在 NST1 中以保留 sequence 名 `__nemo_schema__<name>` 持久化；`DROP SCHEMA` 对非空 schema 返回错误。
- 表到 schema 的关系以 `__nemo_table_schema__<bare_table>` 持久化，Go 加载时恢复内部限定名。
- 为了被 C++ `state_storage` 接受，NST1 与 catalog 中的表名都写裸名；catalog 保留真实 `schema_id`。
- 因为 C++ 按裸表名索引 SQL state，Go 侧拒绝跨 schema 同名裸表；C++ SQL 层不能解析 `schema.table`，只能按裸名访问非 main 表。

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

当前验证覆盖 `go test`、`go vet`、`go test -race`、py-nemo 全量 Python 测试、C++ ↔ Go golden `.nm` 双向读取、双向 crash/loser undo、32 用例 SQL/错误类型差分矩阵（12 个 C++ 已知差异标记）、P0 事务/并发回归、P1 谓词/NULL/BIGINT/NUMERIC/窗口/索引/范围索引/日期时间/派生表副作用回归、崩溃恢复后自动 checkpoint、SCHEMA 跨引擎读取以及 10,000 行只读扫描/聚合基线。`fromRows` 现在在物化 FROM 时一次性返回列元数据，避免派生表/视图被二次执行（修复 `nextval()` 多调）。多值 `VALUES` 批量写入已验证；行级 MVCC 回归覆盖快照隔离、读自己的写、不同行并发写、同行写冲突、删除/插入对快照的影响、长读不阻塞写与并发插入。SIMD 仍暂不启用，advisory lock 保持与 C++ 一致的 best-effort 语义。剩余重点是把内存版本链落盘并升级为增量持久化，把内存索引升级为 B+ 树页结构以支持多列索引与 ORDER BY 利用索引，详见 `docs/performance.md`。
