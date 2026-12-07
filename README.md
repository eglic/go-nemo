# nss-nemo

`nss-nemo` 是用 **Go 重新实现的嵌入式关系型数据库引擎**，以 C++ Nemo 为参考蓝本，按它的命名、架构、算法与磁盘布局对齐。项目有两条接入路径：

1. **Go 应用**：通过标准 `database/sql` 原生驱动接入；
2. **Python 应用**：通过 `ctypes` facade + Go `c-shared` 动态库，复用 py-nemo 的 API 形态与测试集。

## 项目定位（务必先读）

这是一个**兼容性工程 / 测试夹具**，目标是把外部契约做通：

- py-nemo 的 90 个 Python 测试跑通；
- C++ ↔ Go 的 golden `.nm` 文件双向可读；
- WAL/ARIES、崩溃恢复、SQL 差分矩阵有可验证的骨架与测试。

它**不是一个自洽、可用于生产的数据库引擎**。内部的事务、存储、并发三条主线存在可复现的系统性缺陷（详见 [已知限制](#已知限制) 与仓库内的 `DS.md` 评审报告）。下表把"已落地"和"仅骨架/未实现"分开陈述，避免把测试覆盖范围内的通过误读为通用正确性。

| 领域 | 状态 |
|---|---|
| py-nemo 测试集 | 已通过：90 passed / 0 failed / 0 skipped |
| C++ ↔ Go 文件双向读取 | 已在极小 golden 矩阵内验证（2 行 × 2 列、单页） |
| WAL / ARIES 恢复链 | 骨架真实存在，双向 crash/loser undo 测试通过；但存在崩溃窗口与恢复健壮性缺口 |
| SQL 功能覆盖面 | DDL/DML/JOIN/聚合/集合运算/UPSERT 可用；窗口、索引、约束为空壳或静默丢弃 |
| 类型系统 | 30 个 `TypeID` 数值与 C++ 对齐；NUMERIC、BIGINT 运算等存在已知缺陷 |
| 事务与隔离 | **仅 INSERT 路径的回滚有效**；UPDATE/DELETE 回滚不生效，未提交删除对其他连接可见 |
| 并发 | 实测存在数据竞争与锁序反转死锁；`go test -race` 只因缺少并发用例而"通过" |
| 持久化模型 | 全库常驻内存，每次提交全表重写；页面是快照导出格式，不是活存储结构 |

---

## 快速开始

### Go

```go
package main

import (
    "database/sql"
    "log"

    _ "nss-nemo/driver"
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

### Python

```bash
go build -buildmode=c-shared -o python/nemo/_nemo_native.so ./bindings/go
python tools/run_python_tests.py
```

Windows 下产物为 `_nemo_native.dll`，`python/nemo/_nemo.py` 会自动选择可用库。

```python
import nemo

db = nemo.connect("mydb")
conn = db.connect_sync()
conn.execute("CREATE TABLE t (id INTEGER, name TEXT)")
conn.execute("INSERT INTO t VALUES (?, ?)", [1, "alpha"])
for row in conn.execute("SELECT id, name FROM t ORDER BY id").fetchall():
    print(row[0], row[1])
```

数据库目录布局与 py-nemo 一致：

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

驱动层还提供 `INT`/`FLOAT`/`STRING`/`BOOL`/`BYTES` 等别名。注意：**类型被定义不等于语义正确**——`NUMERIC` 的解析/取值、`BIGINT` 运算精度、复合类型的运行时处理都有已知缺陷（见 [已知限制](#已知限制)）。

---

## SQL 能力

### DDL

- `CREATE TABLE` / `DROP TABLE` / `ALTER TABLE`
- `CREATE VIEW` / `DROP VIEW`、`CREATE INDEX` / `DROP INDEX`、`CREATE SEQUENCE` / `DROP SEQUENCE`
- 列约束：`PRIMARY KEY`、`AUTOINCREMENT`、`NOT NULL`、`DEFAULT`、`UNIQUE`、`REFERENCES`、`CHECK`、`GENERATED`

注意：索引只是元数据、查询从不使用；列级 `UNIQUE`/`CHECK`/`FOREIGN KEY` 解析后直接丢弃；`ALTER COLUMN ... TYPE` 被接受但无动作。

### DML

- `INSERT ... VALUES`，支持**单语句多值**（`(1,'a'),(2,'b')`）、`INSERT ... SELECT`
- `UPDATE ... SET ... WHERE ...`、`DELETE FROM ... WHERE ...`
- `RETURNING`（INSERT/UPDATE/DELETE）
- `ON CONFLICT (...) DO NOTHING / DO UPDATE SET ...`，`EXCLUDED.*` 引用
- 目标列写法：`INSERT INTO t (name, id) VALUES (?, ?)`

注意：多值 INSERT 在后续行冲突时会**部分成功**（前面的行已入库）；UPDATE 不检查主键/唯一冲突，可造出重复主键。

### 查询

- `SELECT` 投影、限定名（`t.col`）、表/列别名
- `JOIN`：`INNER` / `LEFT` / `RIGHT` / `FULL` / `CROSS`
- `GROUP BY` / `HAVING`
- 聚合：`COUNT`、`SUM`、`AVG`、`MIN`、`MAX`、`TOTAL`
- `ORDER BY` / `LIMIT` / `OFFSET` / `FETCH`、`DISTINCT`
- 集合运算：`UNION` / `INTERSECT` / `EXCEPT`
- 表达式：`CASE WHEN`、`CAST`、算术/比较/逻辑运算、`IN`、`BETWEEN`、`IS NULL`、`LIKE`（标准 `%` / `_` 双端锚定）
- 子查询：`FROM (SELECT ...)` 派生表

注意：`ORDER BY` 只对出现在投影中的列生效，非投影列会导致排序失效；`5-2` 等减法被词法器误吞；`NOT IN`/`NOT LIKE`/`NOT BETWEEN` 不解析且被静默丢弃；`x IS FALSE` 被解析成 `x = TRUE`；`ILIKE` 与 `LIKE` 行为相同。CTE（`WITH ... AS`）未实现。

### 窗口与事务控制

- `OVER (...)` 子句可解析，但聚合窗口求值基本是死代码：`ROW_NUMBER()` 未注册，`SUM() OVER()` 被当普通聚合塌成 1 行，`PARTITION BY` 被忽略。
- SQL 层有 `BEGIN` / `COMMIT` / `ROLLBACK` / `SAVEPOINT` / `ROLLBACK TO` / `RELEASE`，但语义仅对 INSERT 正确（详见 [已知限制](#已知限制)）。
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
| 日期 / 时间 | `current_date` `current_time` `current_timestamp` `now` `date_part` |
| UUID | `uuid_generate` `uuid_parse` `uuid_to_string` |
| 网络 | `is_ipv4` `is_ipv6` `host` `netmask` |
| 范围 | `range` `range_lower` `range_upper` `range_contains` |
| 序列 | `nextval` `currval` `nextval_range` |
| 聚合 | `count` `sum` `avg` `min` `max` `total` |

覆盖的是 py-nemo 测试集所用集合；`substr` 存在 nil 函数 panic 风险，日期时间模型自相矛盾。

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

## 事务与并发（存在已知缺陷）

设计意图：

- 隔离级别 Read-Committed；事务内写自见，提交可见，回滚不可见。
- 行可见性用 1 字节标志（`committed` / `deleted`）。
- `DB.mu` 保护表/序列/视图/索引映射，`Table.mu` 保护单表行与标志。
- SAVEPOINT 以 `pending` 快照实现。
- advisory lock 为 best-effort，与 C++ 一致。

**实际状态**（已实测）：事务 `pending` 只在 INSERT 时登记，UPDATE/DELETE 不登记 before image，因此 UPDATE/DELETE 的回滚与 savepoint 回滚不生效，未提交删除对其他连接可见；读路径共享存储层 row slice 而 UPDATE 原地改写，构成数据竞争；`insertX`（持 `t.mu` 后取 `d.mu`）与 `Flush`（持 `d.mu` 后取 `t.mu`）锁序反转，可死锁。请勿依赖事务隔离性。

---

## WAL、checkpoint 与崩溃恢复

`engine/wal.go` 实现了 C++ 兼容的恢复链骨架：

- **WAL 段**：`.nemo/<name>/wal/0000000000000001.wal` 起，24 字节段头（magic `0x4b4c5741`），41 字节记录头，CRC32/IEEE。
- **记录类型**：事务 Begin/Commit/Abort/End、Insert/Update/Delete、`PageWrite`、`CheckpointBegin/End`、CLR、页分配/释放。
- **WAL-before-data**：写数据页前先追加 `PageWrite`（before/after 全页镜像）。
- **恢复**：`Open()` 执行 ARIES `analysis → redo → undo`；loser 事务按 `prev_lsn` 倒序回滚，先写 CLR 再写 before image。
- **checkpoint**：写 `CheckpointBegin/End`、更新 `DatabaseHeader.CheckpointLSN`、发布 32 字节 `master.nm`（magic `NEMOMCP1` + CRC32C）、截断安全 WAL 段。
- **损坏拒绝**：校验失败会在 `Open()` 时显式报错。

**已知缺口**：事务 ID 把 LSN 当 ID、重启后不恢复 `maxTxnID`，导致未提交数据可能跨崩溃存活；Commit 存在"刷页完成、commit 记录未追加"的崩溃窗口；尾部残 WAL 记录或空段会让 `Open` 永久失败；page 0 绕过 WAL 原地写。

---

## Go 驱动与 Python 接入

**Go 驱动**：`driver` 包提供标准驱动，`sql.Open("nss-nemo", dsn)` 使用；实现 `ExecContext` / `QueryContext` / `BeginTx` / `Ping`；`engine.Value` 按 `TypeID` 映射到 `driver.Value`。已知不足：`LastInsertId` 恒 0、不支持 `time.Time`、无 `RowsColumnType*`、`ctx` 只在入口检查。

**Python 接入**：Go `-buildmode=c-shared` 导出 `nemo_open/close/flush/checkpoint/begin/commit/rollback/exec/version/free_string`，`nemo_exec` 用 JSON-over-C ABI 传参。导出 API：

- `connect()`、`Database`
- 同步：`SyncConnection`、`SyncConnectionPool`、`SyncPreparedStatement`、`SyncResult`、`SyncTransaction`、`SyncConnector`、`SyncConnectorPool`
- 异步：`AsyncConnection`、`AsyncConnectionPool`、`AsyncPreparedStatement`、`AsyncResult`、`AsyncTransaction`、`AsyncConnector`、`AsyncConnectorPool`
- 错误分层：`NemoError`、`DatabaseError`、`OperationalError`、`IntegrityError`、`ProgrammingError`、`TransactionError`、`ConcurrencyError`、`TimeoutError`
- 日志：`LoggingConfig`、`configure_logging`、`enable_debug`

注意 Python facade 中部分 API 是占位：`buffer_pool_mb` 不被 C 侧接收，`statistics()`/`explain()`/`has_rows()` 有恒值或错误行为，`set_autocommit`/`cancel`/pool/`PreparedStatement.bind` 不完整。

---

## 验证

```bash
go test ./...
go vet ./...
go test -race ./...                                                # 仅因缺少并发用例而通过
go build -buildmode=c-shared -o python/nemo/_nemo_native.so ./bindings/go
python tools/run_python_tests.py                                   # 90 passed / 0 failed / 0 skipped
python tools/run_diff_tests.py                                     # 需先构建 tools/cpp/nemo_golden.exe
python tools/run_bench.py
python tools/run_readonly_bench.py
go test ./engine -run '^$' -bench 'Benchmark(Scan|Aggregate)10k' -benchtime=1s
```

差分矩阵：`passed=32 failed=0 known=12 total=32`（12 个差异均为 C++ 已知宽松/错误行为）。

**重要**：上述测试是"功能走查"而非"边界验证"。覆盖率约 44.5%，没有并发/UPDATE-DELETE 回滚/崩溃窗口测试，因此 `DS.md` 中的 P0 问题全部未被 CI 捕获。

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

**P0 — 数据正确性 / 可用性**

- UPDATE/DELETE 回滚与 savepoint 回滚不生效；未提交删除对其他连接可见（脏读）。
- 事务 ID 撞号 + 不跨重启恢复 → 未提交行可能在恢复后存活；Commit 存在崩溃窗口。
- 自增插入与 Flush 并发死锁（`t.mu` / `d.mu` 锁序反转）。
- 两处数据竞争（map 无锁读、共享行 slice 被原地改写）。
- 多行 INSERT 部分成功；`DELETE FROM t LIMIT 1` 静默删除全表。
- 崩溃残尾 WAL 记录/空段让 `Open` 永久失败；page 0 绕过 WAL 原地写。
- `substr(...)` 因别名注册顺序可 panic。

**P1 — 静默错误答案**

- `SELECT 5-2` → `5`；`NOT IN`/`NOT LIKE`/`NOT BETWEEN` 被静默丢弃；`IS FALSE` 解析为 `= TRUE`。
- 语法结束后不校验 EOF，尾随垃圾被忽略。
- `ORDER BY` 非投影列导致完全不排序；窗口函数不可用。
- 索引不生效、约束被丢弃、UPDATE 可造重复主键。
- BIGINT 运算过 `float64` 丢精度；NUMERIC 基本不可用；`NULL = NULL` 为真。
- 视图/子查询被重复执行（`nextval()` 多调）；日期时间模型矛盾。

**P2 — API / 风格**

- 驱动与 Python facade 的占位 API（见上）；JSON 参数静默转换、大整数被 float64 截断。
- 两代解析器/执行器并存，约 450 行死代码；错误分类靠字符串匹配；内存只增不减。

### 若继续推进的优先级

1. **重做事务核心**：利用 record header 的 32B MVCC 位存 txn id / undo next；`pending` 改为"touched 行 + before image"，覆盖 INSERT/UPDATE/DELETE；提交才置可见，回滚走 undo log。
2. **事务 ID 单一来源**：用 `wal.maxTransactionID()` 初始化 `nextTx`，禁止拿 LSN 当 txn id。
3. **锁纪律**：所有 map 访问走 RLock；`nextVal` 移出 `t.mu`；读路径用不可变行 + 版本化。
4. **解析器急救**：修 `-` 词法、补 `NOT IN/LIKE/BETWEEN`、强制 EOF，引入 SQL 差分 fuzz。
5. **WAL/恢复**：允许截断尾部残记录；page 0 纳入 WAL；恢复后自动 checkpoint。
6. **对齐文档承诺**：窗口、索引、`EXPLAIN`、`statistics` 要么实现要么删除；修复前不宣称 Read-Committed 与 `-race` 全绿。

---

## 目录结构

```text
engine/     分页格式、类型系统、SQL 解析与执行、事务、WAL/checkpoint
driver/     database/sql 驱动
bindings/   Go c-shared C ABI
python/     ctypes facade 与 py-nemo API 层
tests/      从 py-nemo 移植的 Python 测试集与 golden 数据库目录
tools/      pytest 兼容 runner、C++/Go golden helper、差分与基准脚本
docs/       架构、兼容性边界与性能基线
DS.md       第三方项目评审报告（缺陷清单与优先级建议）
```

---

## 归属

本项目派生思路来自 Apache-2.0 许可的 Nemo 项目，详见 [NOTICE](NOTICE) 与 [LICENSE](LICENSE)。
