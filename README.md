# nss-nemo

`nss-nemo` 是用 **Go 独立实现的面向生产的嵌入式关系型数据库引擎**。Nemo C++ 引擎是行为与磁盘格式兼容的参考对象，但本项目不复制、不翻译其代码，也不是其衍生工程；项目目标是独立演进为一个可生产使用、具备完整 SQL/事务/恢复能力的数据库。当前处于 v0.1 达成前的工程化阶段。

项目有两条接入路径：

1. **Go 应用**：通过标准 `database/sql` 原生驱动接入；
2. **Python 应用**：通过 Go `c-shared` C ABI 接入，API 形态与原 py-nemo 兼容，便于迁移存量应用。Python 兼容层不随仓库发布，仅本地开发使用。

## 项目定位（务必先读）

`nss-nemo` **不是兼容性工程或测试夹具**。兼容性只是工程约束之一：保持存量 `.nm` 文件可被读写、原 py-nemo API 语义可通过，但最终目标是把这些能力做成生产可用的引擎。

当前阶段：

- 本地保留的 Python 兼容测试集 90/0/0 通过（该测试集不随仓库发布，见下方说明）；
- C++ ↔ Go golden `.nm` 文件双向可读；
- WAL/ARIES、崩溃恢复、SQL 差分矩阵有可验证测试；
- `DS.md` 指出的 P0 数据正确性问题已修复并有回归测试。

已完成三批 P1 修复：减法/NOT 谓词/IS 布尔/NULL 比较/ORDER BY 非投影列、BIGINT 精确整数运算、NUMERIC 定点运算；窗口函数真实语义、运行时索引与唯一约束；派生表/视图 `nextval()` 单次求值、日期时间语义一致、索引范围谓词、恢复后自动 checkpoint。行级 MVCC 也已完成：快照隔离、按行写冲突检测、不同行并发写入、读不阻塞写，并消除了提交期间的提前可见窗口。仍需完成的是：存储模型升级、真实 B+ 树页结构、多列索引、API 完整度，以及性能/稳定性工程化。

| 领域 | 状态 |
|---|---|
| Python 兼容测试（本地） | 已通过：90 passed / 0 failed / 0 skipped；测试集不随仓库发布 |
| C++ ↔ Go 文件双向读取 | 极小 golden 矩阵双向通过；带 schema 的 Go 库也可被 C++ 打开 |
| WAL / ARIES 恢复链 | 双向 crash/loser undo 通过；事务 ID 单一分配、WAL 残尾容忍、page 0 写入 WAL 已修复；恢复后自动 checkpoint，WAL 不再跨重启无限累积 |
| SQL 功能覆盖面 | DDL/DML/JOIN/聚合/集合运算/UPSERT/多 SCHEMA、窗口函数、等值+范围索引扫描、UNIQUE/PRIMARY KEY 约束可用 |
| 类型系统 | 30 个 `TypeID` 数值与 C++ 对齐；BIGINT 走 int64 精确运算，NUMERIC 走定点小数运算 |
| 事务与隔离 | 行级 MVCC 快照隔离；事务私有写视图，UPDATE/DELETE/savepoint 回滚、读自己的写、按行写冲突检测、原子提交均有回归测试 |
| 并发 | 写事务不再全局串行，提交时按行检测写写冲突；可见性水位按提交顺序连续推进；并发读写/自增、并发插入与 Flush 竞态用例通过 `-race` |
| 持久化模型 | 全库常驻内存 + 快照导出页链；行版本链在内存中维护，磁盘格式与 C++ 一致；目标是活页缓存与增量刷盘 |

**有意保留的差异**：SCHEMA 是 Go 相对 C++ 的唯一新增能力差异。C++ 不支持 `schema.table`，但能打开带 schema 的 Go 库并按裸表名访问非 main 表。差分矩阵里其余 `KNOWN` 项是 C++ 宽松/错误行为，Go 保持标准 SQL 语义。

## 长期规划

- **v0.1（主线目标）**：达成原 Nemo 项目对外宣称的能力口径——22+ 类型、70+ 内置函数、序列/自增、WAL/ARIES、快照隔离、B+ 树索引、JOIN、窗口函数、集合运算、UPSERT/RETURNING，以及同步/异步 Python SDK。
- **tiny 分支**：从 v0.1 派生，去掉 `JSON`、`JSONB`、`DICT`、`ARRAY` 数据类型支持，聚焦最小关系型核心，降低体积、依赖和复杂度。
- **plus 分支**：从 v0.1 派生，新增 `POINT` 空间类型、`DISTANCE` 函数与 `NEARBY <POINT> RANGE 1000.0` 围栏/近邻查询。
- **主线后续**：扩展函数库，增加 KV 表、向量表、存储过程与触发器，同时继续推进增量持久化。

---

## 快速开始

### Go

```go
package main

import (
    "database/sql"
    "log"

    _ "git.ziima.cn/eglic/nss-nemo/driver"
)

func main() {
    db, err := sql.Open("nss-nemo", "./data/mydb")
    if err != nil {
        log.Fatal(err)
    }
    defer db.Close()

    if _, err := db.Exec(`CREATE TABLE users (id INT, name TEXT, score DOUBLE, active BOOL)`); err != nil {
        log.Fatal(err)
    }
    if _, err := db.Exec(`INSERT INTO users VALUES (?, ?, ?, ?)`, 1, "alice", 9.5, true); err != nil {
        log.Fatal(err)
    }

    var name string
    if err := db.QueryRow(`SELECT name FROM users WHERE id = ?`, 1).Scan(&name); err != nil {
        log.Fatal(err)
    }
    log.Println(name)
}
```

DSN 支持三种写法：目录路径、`file:<path>`、`nss-nemo://<path>`。

### Python（本地开发用，不随仓库发布）

Go `c-shared` 导出 `nemo_*` C ABI，可由任意语言绑定调用。仓库不包含 Python 绑定与测试文件；下方示例仅用于说明 API 形态，运行需自备兼容层。

```bash
go build -buildmode=c-shared -o /tmp/_nemo_native.so ./bindings/go
python tools/run_python_tests.py   # 需自备 tests/python 兼容测试集
```

Windows 下产物为 `_nemo_native.dll`。`tools/run_python_tests.py` 仅作本地开发用，依赖未随仓库发布的测试集。

C ABI 覆盖 `nemo_open/close/flush/checkpoint/begin/commit/rollback/exec/version/free_string`，参数经 JSON 传递。Python facade 的 API 形态示例：

```python
import nemo  # 需自备兼容层，仓库不分发

db = nemo.connect("mydb")
conn = db.connect_sync()
conn.execute("CREATE TABLE t (id INTEGER, name TEXT)")
conn.execute("INSERT INTO t VALUES (?, ?)", [1, "alpha"])
for row in conn.execute("SELECT id, name FROM t ORDER BY id").fetchall():
    print(row[0], row[1])
```

数据库目录布局（与 Nemo C++ 引擎一致）：

```text
<cwd>/.nemo/<name>/
    data.nm
    wal/0000000000000001.wal
    lock
    master.nm       # checkpoint 后生成
```

---

## 类型系统

`TypeID` 的数值是磁盘格式的一部分，与 C++ 逐一对齐（不可重排）。代码定义了全部 30 个类型：

| 类别 | 类型 |
|---|---|
| 标量 | `NULL`、`BOOLEAN`、`SMALLINT`、`INTEGER`、`BIGINT`、`REAL`、`DOUBLE`、`NUMERIC` |
| 字符串/字节 | `CHAR`、`VARCHAR`、`TEXT`、`BYTEA` |
| 时间 | `DATE`、`TIME`、`TIMESTAMP`、`TIMESTAMPTZ`、`INTERVAL` |
| 复合 | `UUID`、`JSON`、`JSONB`、`DICT`、`ARRAY`、`ENUM`、`RANGE` |
| 位/网络 | `BIT`、`VARBIT`、`INET`、`CIDR`、`MACADDR` |

驱动层还提供 `INT`/`FLOAT`/`STRING`/`BOOL`/`BYTES` 等别名。`BIGINT` 运算走 `int64`，`NUMERIC` 以定点小数（scaled `int64` + `big.Int` 运算辅助）实现，解析/比较/加减乘不再经 `float64`。复合类型的运行时处理仍有边界（见 [已知限制](#已知限制)）。

---

## SQL 能力

### DDL

- `CREATE TABLE` / `DROP TABLE` / `ALTER TABLE`
- `CREATE VIEW` / `DROP VIEW`、`CREATE INDEX` / `DROP INDEX`、`CREATE SEQUENCE` / `DROP SEQUENCE`
- `CREATE SCHEMA [IF NOT EXISTS] name` / `DROP SCHEMA [IF EXISTS] name`
- 列约束：`PRIMARY KEY`、`AUTOINCREMENT`、`NOT NULL`、`DEFAULT`、`UNIQUE`、`REFERENCES`、`CHECK`、`GENERATED`

注意：`CREATE INDEX` / `CREATE UNIQUE INDEX` 会构建运行时哈希索引，单列等值谓词与 UNIQUE 检查走索引；列级 `UNIQUE` 会生成内部唯一索引。索引元数据持久化到 NST1/NCAT1，但底层仍是**内存哈希索引 + 全表快照导出**，不是 B+ 树页结构。`CHECK`/`FOREIGN KEY` 解析后丢弃；`ALTER COLUMN ... TYPE` 被接受但无动作。

#### 多 SCHEMA 命名空间

Go 引擎内部用 `schema.table` 作为表键；`main` 是默认 schema，因此 `main.t` 与 `t` 等价：

```sql
CREATE SCHEMA geo;
CREATE TABLE geo.places (id INTEGER, name TEXT);
INSERT INTO geo.places VALUES (1, 'Beijing');
SELECT * FROM geo.places;
DROP SCHEMA geo;  -- 非空 schema 会被拒绝
```

磁盘兼容策略：

- NST1 中的表名仍写**裸表名**，catalog 中写真实 `schema_id` + 裸表名，保证 C++ `state_storage` 能用 catalog 表名找到 SQL state 表；
- schema 注册表和 `table -> schema` 映射编码在 NST1 的保留 sequence 条目中（`__nemo_schema__`、`__nemo_table_schema__`），C++ 会把它们当作普通 sequence 忽略，Go 加载时恢复为内部限定名；
- 因为 C++ 按裸表名索引 SQL state，**不同 schema 不允许出现同名裸表**；`CREATE TABLE geo.t` 在已有 `main.t` 时会被拒绝；
- C++ SQL 解析器没有 schema 限定名语法：C++ 可以打开带 schema 的 Go 库，并按裸名读取 `SELECT * FROM places`，但不能解析 `SELECT * FROM geo.places`。

详见 [docs/compatibility.md](docs/compatibility.md)。

### DML

- `INSERT ... VALUES`，支持**单语句多值**（`(1,'a'),(2,'b')`）、`INSERT ... SELECT`
- `UPDATE ... SET ... WHERE ...`、`DELETE FROM ... WHERE ...`
- `RETURNING`（INSERT/UPDATE/DELETE）
- `ON CONFLICT (...) DO NOTHING / DO UPDATE SET ...`，`EXCLUDED.*` 引用
- 目标列写法：`INSERT INTO t (name, id) VALUES (?, ?)`

注意：多值 INSERT 已改为原子提交，后续行冲突不会留下前半部分已插入行；UPDATE 不检查主键/唯一冲突，仍可造出重复主键。

### 查询

- `SELECT` 投影、限定名（`t.col`）、表/列别名
- `JOIN`：`INNER` / `LEFT` / `RIGHT` / `FULL` / `CROSS`
- `GROUP BY` / `HAVING`
- 聚合：`COUNT`、`SUM`、`AVG`、`MIN`、`MAX`、`TOTAL`
- `ORDER BY` / `LIMIT` / `OFFSET` / `FETCH`、`DISTINCT`
- 集合运算：`UNION` / `INTERSECT` / `EXCEPT`
- 表达式：`CASE WHEN`、`CAST`、算术/比较/逻辑运算、`IN`、`BETWEEN`、`IS NULL`、`LIKE`（标准 `%` / `_` 双端锚定）
- 子查询：`FROM (SELECT ...)` 派生表

注意：`ORDER BY` 可按非投影列、表达式或投影别名排序；`5-2` 减法、`NOT IN`/`NOT LIKE`/`NOT BETWEEN`、`IS TRUE/FALSE/NOT TRUE/NOT FALSE` 已按标准语义修复。`ILIKE` 与 `LIKE` 行为相同。CTE（`WITH ... AS`）未实现。

### 窗口与事务控制

- `OVER (PARTITION BY ... ORDER BY ... [ROWS/RANGE BETWEEN ...])` 已实现真实求值：`ROW_NUMBER` / `RANK` / `DENSE_RANK` / `PERCENT_RANK` / `CUME_DIST` / `NTILE`、`LAG` / `LEAD` / `FIRST_VALUE` / `LAST_VALUE` / `NTH_VALUE`，以及 `COUNT` / `SUM` / `AVG` / `MIN` / `MAX` / `TOTAL` 的帧内聚合。默认帧为有 ORDER BY 时的 `UNBOUNDED PRECEDING .. CURRENT ROW`、无 ORDER BY 时的整分区；带数值偏移的 RANGE 帧暂不支持。
- SQL 层有 `BEGIN` / `COMMIT` / `ROLLBACK` / `SAVEPOINT` / `ROLLBACK TO` / `RELEASE`，INSERT/UPDATE/DELETE 的提交、回滚与 savepoint 语义均已由 P0 回归测试覆盖。
- Go 侧通过 `database/sql` 的 `BeginTx` / `Commit` / `Rollback`；Python 侧通过 `Transaction` / `with` 上下文。

---

## 内置函数

按类别列出（`ceil/ceiling`、`pow/power` 等互为别名），共 126 个注册项：

| 类别 | 函数 |
|---|---|
| 数学 | `abs` `ceil` `ceiling` `floor` `round` `trunc` `sign` `sqrt` `power` `pow` `mod` `greatest` `least` `random` |
| NULL / 类型 | `coalesce` `ifnull` `isnull` `nullif` `typeof` |
| 字符串 | `length` `char_length` `character_length` `octet_length` `bit_length` `bit_count` `lower` `upper` `trim` `ltrim` `rtrim` `lpad` `rpad` `substring` `substr` `replace` `reverse` `repeat` `position` `split_part` `concat` `concat_ws` `starts_with` `ends_with` `contains` |
| 编码 | `hex_encode` `hex_decode` `base64_encode` `base64_decode` `string_to_array` |
| 位运算 | `bit_and` `bit_or` `bit_xor` `bit_not` |
| 数组 | `array_append` `array_prepend` `array_concat` `array_contains` `array_get` `array_length` `array_cardinality` `array_is_empty` `array_first` `array_last` `array_sum` `array_avg` `array_min` `array_max` `array_distinct` `array_sort` `array_reverse` `array_slice` `array_dims` `array_ndims` `array_lower` `array_upper` `array_to_string` |
| 字典 | `dict_size` `dict_is_empty` `dict_has_key` `dict_get` `dict_get_or` `dict_set` `dict_remove` `dict_keys` `dict_values` `dict_merge` |
| JSON / JSONB | `array_to_json` `dict_to_json` `json_to_dict` `json_to_array` `json_valid` `json_length` `json_keys` `json_values` `json_extract` `json_value` `json_get_text` `json_get_int` `json_get_float` `json_get_bool` `json_typeof` `json_pretty` `json_contains` `json_exists` `json_insert` `json_set` `json_remove` `jsonb_extract` `jsonb_contains` `jsonb_set` |
| 日期 / 时间 | `current_date` `current_time` `current_timestamp` `now` `date_part` `extract` |
| UUID | `uuid_generate` `uuid_parse` `uuid_to_string` |
| 网络 | `is_ipv4` `is_ipv6` `host` `netmask` |
| 范围 | `range` `range_lower` `range_upper` `range_contains` |
| 序列 | `nextval` `currval` `nextval_range` |
| 聚合 | `count` `sum` `avg` `min` `max` `total` |

覆盖原 Nemo 测试集所用集合；`substr` 别名注册顺序导致的 panic 已修复。`date_part`/`extract` 现在按参数类型（DATE 天数、TIME 午夜微秒、TIMESTAMP epoch 微秒、ISO 字符串）统一解释，`extract` 作为 `date_part` 别名注册。

---

## 存储引擎与磁盘格式

按 C++ Nemo 的结构契约实现，使存量 `.nm` 文件在极小矩阵内可被双向读取：

- **页**：8192 字节；页 0 是 128 字节 `DatabaseHeader`（magic `NEMODB\0\0`），其余页有 36 字节 `PageHeader`；CRC32C 校验。
- **表页**：32 字节 `TablePageHeader` + 12 字节 `Slot` 槽目录；槽从页首向下增长、记录从页尾向上分配。slot offset/upper bound 保留 C++ `sizeof(PageHeader)=40` 的 4 字节坐标偏移（这是与 C++ golden 互读的关键）。
- **记录**：40 字节 `RecordHeader`（含 32 字节 MVCC 头，目前未使用）、null bitmap、定长字段区、变长 offset 数组与数据区。
- **元数据**：`NEMOSTA1` 状态链与 `NEMOCAT1`/`NCAT` catalog 链。
- **页标识**：`invalid PageID` 为 `0xffffffffffffffff`，与 C++ 一致。

**存储模型**：全库常驻内存，每次 Flush 遍历所有表、序列化全部可见行并重写页链。页面是"快照导出格式"而非活存储结构；`FreePageRoot`、页缓存、脏页表是装饰/死字段；DELETE 只置标志、不压缩内存，长期运行内存只增不减。

---

## 事务与并发

当前实现采用**行级 MVCC + 事务私有写视图**：

- `Begin()` 记录一个提交时间戳作为快照。每行维护内存版本链（创建/失效时间戳），快照读按时间戳物化可见版本；快照能看见之后被删除的旧行，也看不见之后插入的新行。
- 写事务从自身快照建立私有 view。DML 显式记录被修改的逻辑行（`dirty`），提交时只按这些行生成变更；因此两个事务并发修改不同行时不会互相覆盖。
- 提交在 `DB.mu` 临界区内完成按行的写写冲突检测与合并：若某行在事务快照之后被其他事务改过，后提交者报 `write conflict` 并回滚。
- 版本发布与可见性分离：先在内存中安装新版本，写好 WAL commit 记录后才推进可见性水位；水位只能沿已提交时间戳的连续前缀前进，乱序完成的提交不会提前暴露其他未提交事务的写入。读路径在水位落后时自动回退到版本链，消除了提交期间的提前可见窗口。
- 回滚直接丢弃 view；SAVEPOINT 保存完整 view set 与脏行集合，因此 UPDATE/DELETE 的 savepoint 回滚同样有效。
- 事务 ID 从 WAL 的 `maxTransactionID()` 恢复，不再把 LSN 当事务 ID；advisory lock 仍是 best-effort，与 C++ 一致。

版本链仅存在于内存：磁盘记录头保持 C++ 兼容的 40 字节布局，重启后没有活跃快照，所有存活行以单一初始版本开始新的 MVCC 纪元。`engine/mvcc_test.go` 覆盖快照隔离、读自己的写、不同行并发写、同行写冲突、删除/插入对快照的影响、长读不阻塞写、并发插入；`p0_test.go` 覆盖回滚、savepoint、多行 INSERT 原子性；`go test -race ./...` 通过。

仍有边界：版本链不跨进程重启（重启即新纪元）；持久化仍是全表快照导出；版本回收只按最老活跃快照清理，长期高冲突负载下快照物化成本会上升。

---

## WAL、checkpoint 与崩溃恢复

`engine/wal.go` 实现了 C++ 兼容的恢复链骨架：

- **WAL 段**：`.nemo/<name>/wal/0000000000000001.wal` 起，24 字节段头（magic `0x4b4c5741`），41 字节记录头，CRC32/IEEE。
- **记录类型**：事务 Begin/Commit/Abort/End、Insert/Update/Delete、`PageWrite`、`CheckpointBegin/End`、CLR、页分配/释放。
- **WAL-before-data**：写数据页前先追加 `PageWrite`（before/after 全页镜像）。
- **恢复**：`Open()` 执行 ARIES `analysis → redo → undo`；loser 事务按 `prev_lsn` 倒序回滚，先写 CLR 再写 before image。
- **checkpoint**：写 `CheckpointBegin/End`、更新 `DatabaseHeader.CheckpointLSN`、发布 32 字节 `master.nm`（magic `NEMOMCP1` + CRC32C）、截断安全 WAL 段。
- **损坏拒绝**：校验失败会在 `Open()` 时显式报错。

**已修复**：事务 ID 单一分配并从 WAL `maxTxnID` 恢复；尾部残 WAL 记录被容忍并截断；page 0 的 before/after 镜像纳入 WAL；关闭前会清除 WAL hook，避免写已关闭 WAL。

**恢复后自动 checkpoint**：`Open()` 在完成 WAL 恢复后自动发布 checkpoint、更新 `master.nm` 并截断安全 WAL 段，因此重复开库不会让 WAL 无限增长，干净重开无需 redo。已用崩溃注入测试验证：loser 事务即使页已落盘但 commit 记录缺失，恢复后仍被正确回滚，自动 checkpoint 不会复活它。

**行级 MVCC 后的可见性**：行版本先安装、WAL commit 后再推进可见性水位；水位按已提交时间戳的连续前缀前进，因此并发读不会观察到未提交事务或半提交的写入。真实损坏页/中间损坏段仍按设计拒绝打开。

---

## Go 驱动与 Python C ABI

**Go 驱动**：`driver` 包提供标准驱动，`sql.Open("nss-nemo", dsn)` 使用；实现 `ExecContext` / `QueryContext` / `BeginTx` / `Ping`；`engine.Value` 按 `TypeID` 映射到 `driver.Value`。已知不足：`LastInsertId` 恒 0、不支持 `time.Time`、无 `RowsColumnType*`、`ctx` 只在入口检查。

**Python 接入**：Go `-buildmode=c-shared` 导出 `nemo_open/close/flush/checkpoint/begin/commit/rollback/exec/version/free_string`，`nemo_exec` 用 JSON-over-C ABI 传参。导出 API：

- `connect()`、`Database`
- 同步：`SyncConnection`、`SyncConnectionPool`、`SyncPreparedStatement`、`SyncResult`、`SyncTransaction`、`SyncConnector`、`SyncConnectorPool`
- 异步：`AsyncConnection`、`AsyncConnectionPool`、`AsyncPreparedStatement`、`AsyncResult`、`AsyncTransaction`、`AsyncConnector`、`AsyncConnectorPool`
- 错误分层：`NemoError`、`DatabaseError`、`OperationalError`、`IntegrityError`、`ProgrammingError`、`TransactionError`、`ConcurrencyError`、`TimeoutError`
- 日志：`LoggingConfig`、`configure_logging`、`enable_debug`

Python 兼容层不随仓库发布（见 [docs/provenance.md](docs/provenance.md)）。已知占位 API：`buffer_pool_mb` 不被 C 侧接收，`statistics()`/`explain()`/`has_rows()` 有恒值或错误行为，`set_autocommit`/`cancel`/pool/`PreparedStatement.bind` 不完整。

---

## 验证

```bash
go test ./...
go vet ./...
go test -race ./...                                                # 含并发读写、P0 与 P1 回归用例
go build -buildmode=c-shared -o /tmp/_nemo_native.so ./bindings/go  # C ABI 库，本地使用
python tools/run_python_tests.py                                   # 需自备测试集；本地 90/0/0
python tools/run_diff_tests.py                                     # 需先构建 tools/cpp/nemo_golden.exe（开发用）
python tools/run_bench.py
python tools/run_readonly_bench.py
go test ./engine -run '^$' -bench 'Benchmark(Scan|Aggregate)10k' -benchtime=1s
```

差分矩阵：`passed=32 failed=0 known=12 total=32`（12 个差异均为 C++ 已知宽松/错误行为）。

**重要**：上述测试是"功能走查 + P0/P1 回归"而非完整边界验证。`p0_test.go`、`p1_test.go`、`mvcc_test.go`、`sideeffect_test.go`、`temporal_test.go`、`window_test.go`、`index_test.go`、`range_index_test.go` 与 `recovery_checkpoint_test.go` 覆盖事务/并发、SQL 谓词、NULL 语义、BIGINT/NUMERIC 精度、派生表/视图副作用、日期时间语义、窗口帧、等值/范围索引与唯一约束、快照隔离与写写冲突、崩溃恢复后 checkpoint；多列索引与 B+ 树化仍不在当前验证矩阵内。

---

## 性能

本机基线（详见 `docs/performance.md`），10,000 行、两个引擎读同一份 `.nm`：

| 阶段 | C++ | Go | 差异 |
|---|---:|---:|---|
| 聚合查询 | 8.3–8.7 ms | 1.0 ms | Go 约快 8x |
| 全表扫描 | 2.8–3.0 ms | 2.0–4.0 ms | 基本持平 |

100 行逐语句写入的"Go 快 14x"建立在"C++ 每行提交、Go 批量单事务"的不对等对比上。已通过 `pprof` 消除 `fromRows` 逐行深拷贝；瓶颈是对象分配而非数值计算，Go 1.27 实验性 `simd` 经评估未启用。

---

## 已知限制

以下为实测确认的缺陷（详见 `DS.md` 完整清单）：

**已修复的 P0 — 数据正确性 / 可用性**

- UPDATE/DELETE/savepoint 回滚：事务改为私有 copy-on-write view，提交时原子替换共享表。
- 脏读：未提交修改不再对其他连接可见。
- 事务 ID 撞号/重启丢失：`allocTxID()` 单一分配，从 WAL `maxTxnID` 恢复。
- 自增插入与 Flush 死锁、并发数据竞争：`writeMu`/`txMu` 分离，`-race` 覆盖并发用例。
- 多行 INSERT 部分成功：改为整语句原子提交；`DELETE ... LIMIT` 不再被静默吞掉。
- WAL 残尾导致 `Open` 失败：尾部残记录容忍并截断；真实中间损坏仍拒绝。
- page 0 绕过 WAL：header before/after 写入 WAL；关闭前清除 WAL hook。
- `substr(...)` panic、`DELETE ... LIMIT`、SQL 尾随垃圾：均已修复并有回归测试。

**已修复的 P1 — 静默错误答案**

- `SELECT 5-2` 减号被词法器并入数字字面量：`5-2` 现在返回 `3`，`-2` 仍按一元负号解析。
- `NOT IN`/`NOT LIKE`/`NOT BETWEEN` 被静默丢弃：现在进入 AST 并按三值逻辑求值。
- `IS TRUE/FALSE/NOT TRUE/NOT FALSE` 语义错误：现在有独立的 `isBoolExpr`，NULL 也按标准语义处理。
- `NULL = NULL` 为真、`ORDER BY` 非投影列失效：现在比较返回 UNKNOWN（显示 NULL），排序按源行上下文/表达式求值。
- BIGINT 经 `float64` 丢精度：整数运算改为 `int64` 路径，超范围整数字面量直接报错。
- NUMERIC 解析/比较/算术不可用：改为定点小数表示，加减乘与比较不再经 `float64`。

**已修复的 P1 — 窗口与索引**

- 窗口函数不可用：现在支持排名/取值/帧内聚合，`PARTITION BY`、`NULLS FIRST/LAST`、`ROWS BETWEEN` 均按语义求值。
- 索引只是元数据：等值谓词现在走运行时哈希索引；索引元数据持久化，重开后仍生效。
- 列级 `UNIQUE` 被丢弃：现在生成内部唯一索引并在 INSERT/UPDATE 时拒绝冲突；`CREATE UNIQUE INDEX` 会校验已有数据；UPDATE 不再能造出重复主键。
- 普通索引与唯一索引名重复时不再静默覆盖。

**已修复的 P1 — 副作用、时间与索引范围**

- 派生表/视图的 `nextval()` 被重复调用：列发现阶段不再二次执行子查询/视图，`SELECT *` 展开也复用一次物化结果，序列每行列只推进一次。
- 视图 SQL 的字符串字面量丢失引号：重建时恢复单引号与转义，`nextval('s')` 视图可正常解析。
- 日期时间模型矛盾：`date_part`/`extract` 按参数 Kind 统一解释（DATE/TIME/TIMESTAMP/ISO 字符串），`current_date()` 的结果可正确取到年份。
- 索引仅支持等值：现在 `>`/`>=`/`<`/`<=`/`BETWEEN` 与翻转写法走索引范围探测，结果与全表扫描一致。

**P1 — 仍未完成**

- 多列索引、ORDER BY 利用索引尚未实现；索引结构是内存哈希/范围键扫描而非 B+ 树页结构。
- 版本链不跨重启；快照读需要按版本链物化，长事务会抬高旧版本保留成本。

**P2 — API / 风格**

- 驱动与 Python facade 的占位 API（见上）；JSON 参数静默转换、大整数被 float64 截断。
- 两代解析器/执行器并存，约 450 行死代码；错误分类靠字符串匹配；内存只增不减。
- 持久化仍是全表快照导出：每次提交重写所有表页，长期运行内存只增不减。

### 若继续推进的优先级

1. **持久化与版本链落盘**：利用记录头预留的 32B MVCC 位承载事务时间戳，使版本链跨重启保留，并把全表快照导出改为增量刷盘。
2. **索引结构升级**：从内存哈希/范围键演进为 B+ 树页结构，支持多列索引与 ORDER BY 利用索引。
3. **类型边界**：补齐复合类型运行时处理与驱动层大整数/`time.Time` 映射。
4. **对齐文档承诺**：`EXPLAIN`、`statistics` 等占位能力不应表现为可用。

---

## 目录结构

```text
engine/     分页格式、类型系统、SQL 解析与执行、事务、WAL/checkpoint
driver/     database/sql 驱动
bindings/   Go c-shared C ABI
tests/      golden 数据库目录与 Go 回归测试（Python 兼容测试集不随仓库发布）
tools/      差分与基准脚本、C++/Go golden helper（开发用，不随发布打包）
docs/       架构、兼容性边界、来源说明与性能基线
DS.md       第三方项目评审报告（缺陷清单与优先级建议）
```

---

## 来源与归属

本项目是独立实现：Go 引擎依据公开的 `.nm` 文件格式与行为观察编写，不包含 Nemo C++ 项目或 nemo-py 项目的代码。详见 [docs/provenance.md](docs/provenance.md)。

本项目与 Nemo 项目无关联（Not affiliated with the Nemo project）。

### Acknowledgements

格式兼容以 Nemo C++ 引擎的公开行为为参考；对文件格式与 API 形态的研究致谢原始 Nemo 项目。

### 贡献政策

本仓库当前不接受外部贡献，无需 CLA/DCO。将来若开放，将另行评估贡献协议与许可调整。

### License

MIT — 详见 [LICENSE](LICENSE)。
