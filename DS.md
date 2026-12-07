# nss-nemo 项目评审报告（2026-12-07 复审）

> **范围**：Go 引擎（`engine/`）、`database/sql` 驱动、C ABI（`bindings/go`）、测试与文档；末尾附 CLI/WebUI 新需求。
> **方法**：全量阅读 + 本地实测。实际执行 `go vet ./...`、`go test ./...`、`go test -race ./...`、覆盖率、`tools/run_diff_tests.py`、C++/Go golden 与崩溃恢复测试；对疑点注入临时探针验证，验证后已删除，工作树保持绿色。
> **快照**：HEAD `19bfb2f`（MIT + 移除 nemo-py + 行级 MVCC）。`go test ./...`、`go test -race ./...` 全绿；`engine` 覆盖率 **55.7%**；差分矩阵 **32/32（12 KNOWN）**；golden/双向 crash 恢复通过。
> **说明**：本报告取代上一版 [DS.md](DS.md) 的结论与状态表。上一版 9 项 P0 已逐项复核为“已修复”；本次复审发现的是**旧清单之外的新 P0**，因此“P0 清零”的说法不再成立。Python 兼容测试集已不随仓库发布，README 所述 90/0/0 无法在干净 checkout 复现。

---

## 0. 结论

**进步是实质性的：事务从“只有 INSERT 能回滚”升级为内存行级 MVCC + 快照隔离，旧 P0/P1 大部分有回归测试，MIT 许可与 nemo-py 排除完成，窗口/索引/范围索引/日期时间/派生表副作用都已落地。** 但本次复审发现 **MVCC 的“发布（publish）”与“持久化（persist）”边界被接错**：未提交的行会被别的事务/checkpoint 写进数据文件，失败的发布会让可见性水位永久卡住，导致已提交事务在重启前不可见；此外 `TRUNCATE` 与版本链的集成有崩溃级缺陷。

结论：**已经超过“玩具/兼容性夹具”，接近可内测的工程化原型；但离“生产可用”仍差一次事务/持久化边界的重构。**

| 维度 | 本次 | 上版 | 依据 |
|---|---:|---:|---|
| SQL 功能覆盖面 | 7.0/10 | 6.5 | 窗口、等值/范围索引、UNIQUE/PK、SCHEMA、日期时间已落地；CTE/CHECK/FK/ILIKE/ALTER COLUMN 仍缺 |
| 实现深度（存储/事务/恢复） | 4.5/10 | 3.0 | MVCC 进步大；但存储仍是“全内存 + 全表快照导出”，且新 P0 出在提交协议 |
| 并发设计 | 4.5/10 | 2.0 | `-race` 通过、按行冲突检测真实；但发布/持久化与语句级快照仍有洞 |
| 代码风格 | 7.0/10 | 6.5 | SPDX、MIT、注释质量提升；旧解析器/死标记/`Extra any` 仍在 |
| 工程与验证 | 7.0/10 | 6.0 | 覆盖率 44.5%→55.7%，MVCC/索引/窗口/恢复测试增加；失败路径与边界仍缺 |
| 文档可信度 | 5.0/10 | 4.0 | 大量限制写得更诚实；但“原子提交/读不阻塞写/P0 清零”与实测不符 |

综合 **5.5/10**：适合作为“可内测的嵌入式数据库原型”，不建议直接承载生产数据。

**五个最高风险**：

1. 未提交的已发布行可能被其他事务/checkpoint 持久化（原子性/持久性破坏）。
2. 发布后刷页/写 commit 失败会让可见性水位永久停滞，之后已提交事务在重启前不可见。
3. `TRUNCATE` 不清理 MVCC 状态：后续 `UPDATE` 可 panic，截断数据可在快照中“复活”。
4. 空表聚合错误：`COUNT(*)` 返回 1，带列聚合报 `unknown column`；`NOT NULL` 不生效。
5. 存储模型未变：全库常驻内存 + 每次提交全表重写，内存与写放大有硬上限，直接影响 CLI 的 dump/load/archive 能力。

---

## 1. 已修复/已改进（已复核）

| 上版问题 | 现状 | 证据 |
|---|---|---|
| UPDATE/DELETE/savepoint 回滚失效；脏读 | **已修复**：事务私有 COW 视图 + 行级版本链；读自己的写；回滚丢弃私有视图 | `p0_test.go`、`mvcc_test.go` |
| 事务 ID 撞号、跨重启复用 | **已修复**：`allocTxID` 单一分配器，Open 时从 WAL `maxTransactionID()` 恢复 | `engine.go`、`tx.go` |
| 自增插入与 Flush 的锁序死锁 | **已修复**：先取序列号再进表临界区；`writeMu` 仅用于发布 | `execx.go` |
| 读路径与 DDL/更新的数据竞争 | **已修复**：map 加锁；行不可变 + 版本链；`go test -race` 通过 | 全仓 `-race` |
| 多行 INSERT 部分成功 | **已修复**：候选行先在私有视图构建，冲突时不发布 | `TestP0MultiRowInsertAtomic` |
| `DELETE ... LIMIT` 静默删全表 | **已修复**：解析器拒绝尾随 token | `TestP0DeleteLimitRejected` |
| 减法词法（`5-2`→5）、NOT IN/LIKE/BETWEEN、`IS FALSE`、NULL 比较、ORDER BY 非投影列 | **已修复** | `p1_test.go` |
| BIGINT 过 float64、NUMERIC 解析 | **已修复（引擎侧）**；Go 驱动 Numeric 仍返回 `v.F` | `TestP1BigIntPrecision`、`TestP1NumericArithmetic` |
| WAL 残尾、page 0 未入 WAL、恢复后 WAL 增长 | **已修复**：尾部残记录截断、page 0 写 WAL、Open 后自动 checkpoint | `TestP0TruncatedWALTailTolerated`、`TestP0HeaderPageIsWALLogged` |
| `substr` nil 函数 panic | **已修复** | `TestP0SubstrNoPanic` |
| 窗口函数、运行索引、范围索引、UNIQUE/PK、日期时间、视图/派生表 `nextval` 双调 | **已实现并有测试** | `window_test.go`、`index_test.go`、`range_index_test.go`、`temporal_test.go`、`sideeffect_test.go` |
| 许可与模块路径 | **MIT**、模块改为 `git.ziima.cn/eglic/nss-nemo`、nemo-py 文件已从索引移除、`docs/provenance.md` 已补 | `LICENSE`、`git ls-files`、`docs/provenance.md` |

需要保留的客观限制：

- golden fixture 仍是 2 行 × 2 列；C++ 侧测试依赖本地 `tools/cpp/nemo_golden.exe`，干净 clone 会跳过。
- Python 兼容层与 90 个测试不随仓库发布；本地通过不等于可复现基线。
- 差分矩阵 32 例以微查询为主，不覆盖事务/并发/类型边界。

---

## 2. 当前实现概览

- **分层**：`engine`（页格式、SQL、事务、WAL）→ `driver`（`database/sql`）→ `bindings/go`（C ABI）→ 本地 Python facade（不发布）。
- **存储**：`data.nm` 为 8 KB 页链；`persistPages` 在每次提交/checkpoint 时遍历所有表，序列化全部可见行，重写页链；WAL 记录 before/after 全页镜像。
- **事务**：`Tx` 在 Begin 时取 `snapshotTS = commitTS`；写操作进入私有 COW 视图（`viewFor` → `snapshotTable`）；提交时 `publishViews` 生成行级 delta、做按行冲突检测、安装到共享表与版本链；随后 `flushInTxn` 写页、`wal append commit`、`advanceCommitTS` 推进可见性水位。
- **并发**：`publishViews`、`flushInTxn`、`checkpointLocked` 都在 `DB.mu` 下串行；表级 `Table.mu` 保护行切片；版本链由 `rowVersionStore.mu` 保护。
- **可见性**：`commitTS` 是连续已提交前缀；`publishTS` 是已安装版本的最大时间戳；`readTable` 在 `ts < publishTS` 时从版本链物化快照，否则直接读共享表。
- **CLI**：`cmd/` 尚不存在；本节末尾的“新需求”是待实现范围。

这套设计的**意图**是对的：快照读、按行冲突、发布后推进水位。问题出在**发布与持久化的顺序**以及**共享表的双重语义**：共享表既是“已提交状态”，又暂时承载“已发布未提交”的行。

---

## 3. 系统性设计问题

### 3.1 新 P0：MVCC 的 publish/persist 边界错误

**代码路径**（[tx.go](engine/tx.go#L200)、[engine.go](engine/engine.go#L298)、[tx.go](engine/tx.go#L278)）：

```text
Commit:
  publishViews(views)          // 把 delta 写进 shared.Rows / RowIDs / 版本链
  flushInTxn(t.id)             // persistPages() 序列化 shared.Rows（全部可见行）
  wal.append(TxnCommit)
  advanceCommitTS(ts)          // 推进可见性水位
```

`publishViews` 会给新插入行打上 `flagCommitted`，并立即写进共享表；`persistPages` 只看 `isRowVisible(t.Flags, i)`，不看 `commitTS`/`publishTS`。因此：

1. **事务 A 已发布但未提交**（`publishViews` 之后、WAL commit 之前）时，事务 B 提交会调用 `persistPages`，把 A 的行一起写进 B 的页镜像/WAL。A 回滚后，这些行仍在磁盘上。
2. **checkpoint/Close** 也会调用 `persistPages`，同样会把当前已发布未提交的行落盘。`Close` 不等待活跃事务。
3. **发布后刷页或写 commit 记录失败**（`flushInTxn`/WAL append）后，A 的版本已安装、`publishTS` 已递增，但 `advanceCommitTS` 不执行；`completed[ts]` 永远缺失，水位按“连续前缀”推进的循环会**永久卡住**。之后所有已提交事务的 `begin > commitTS`，读取路径会走 `snapshotTable`，看不到它们；而 `completed` map 还会为每个新提交累积条目。
4. 失败事务的版本/共享行没有回滚路径，后续同行写会持续报冲突，内存中的“幽灵行”也无法清除。

**实测**（临时探针，已删除；用 `applyViews` 模拟 Commit 在 publish 之后、WAL commit 之前的中间态）：

```text
# 模拟事务 A 到达“已发布、未提交”状态
after publish:            commitTS=0 publishTS=1
# 事务 B 正常提交（它自己的行 + A 的幽灵行一起被 persist）
after committed tx2:      commitTS=0 publishTS=2
visible rows after tx2:   []                # 已提交的 B 行不可见！
# 崩溃（不 checkpoint）后重开
after crash reopen:       [[1] [2]]         # A 的未提交行存活
```

这说明三件事同时成立：**未提交数据可持久化、已提交数据会不可见、重启后状态与提交语义相反**。这不是“某个边界没处理”，而是当前提交协议的根缺陷。

**修复方向**（建议优先于一切功能）：

- 严格区分“私有写集 / 已提交共享状态 / 持久化输入”三层；共享表只承载已提交行。
- 提交顺序改为：WAL 记录（含页写与 commit）→ 发布到共享表 → 推进水位；或保持页写在前，但**持久化输入必须是 commitTS 水位内的已提交版本**，而不是 `shared.Rows`。
- 发布失败必须可回滚（或让进程进入不可继续状态并强制恢复），不能留下已发布未提交的版本。
- 提交/发布/刷页需要一个明确的串行化边界，避免 B 的 flush 看到 A 的未提交行。
- 增加“发布后崩溃、flush 失败、checkpoint 与活跃事务并发、Close 与活跃事务并发”四类故障注入测试。

### 3.2 存储模型仍是“全内存 + 全表重写”

`persistPages` 仍然是 O(N) 全表序列化 + 整页重写 + 每页 before/after 全页 WAL。结果是：

- 内存 O(全库行数)，不是 O(buffer pool)；`FreePageRoot`、页缓存、B+ 树页结构仍未使用。
- 单行 autocommit 的累积代价仍是 O(N²)；WAL 写放大接近数据量的 2 倍。
- 被 DROP 的表、缩链后的旧页不回收到空闲页链，文件只增不减；没有真正的 VACUUM。
- 版本链又叠加了一层内存占用（见 3.3）。

README 已承认这是“目标中的活页缓存/增量刷盘”，这一点是诚实的；但它也是 CLI `dump/load/archive` 的内存上限来源（见第 8 节）。

### 3.3 版本链的 GC 与内存泄漏

[mvcc.go](engine/mvcc.go#L167) 的 `gc` 只裁剪 chain 内部版本，**从不删除 chain 本身**，并且总是保留 `chain[:1]`。因此：

- 删除一行后，`shared.Rows` 为空，但该 rowID 的 chain 仍留一条完整行副本。
- 实测：插入 100 行后全部 DELETE，`live rows = 0`，`chains = 100`。
- 长期 insert/delete 负载下，`chains` map 只增不减；每次 `snapshotTable` 的 `visibleRows` 还要遍历并按 rowID 排序所有历史 chain，查询成本随历史行数增长。
- `gc` 只在某个表有 delta 的发布时对该表执行；其他表可能长期不回收。
- `publishViews` 每次提交都调用 `gc(min)`，而 `gc` 是 O(chain 数 + 版本数)，进一步放大提交成本。

版本链不落盘是设计选择（重启从磁盘重建单版本），但内存回收必须补齐：删除所有“最新版本已结束且早于最小活跃快照”的 chain；对已删除 rowID 不再需要 `changedAfter` 时可安全丢弃。

### 3.4 语句级快照没有固定

`readTable` 在非事务查询里每次调用都重新读 `commitTS`（[execx.go](engine/execx.go#L1069)）。一次 SELECT 内：

- `fromRows` 物化 FROM；
- `indexCandidates` 再 `readTable` 一次做索引探测；
- JOIN 的每个表、派生表/子查询各自 `selectX` 再读。

如果在这些调用之间有一次并发提交，不同子步骤会看到不同快照；索引探测返回的 rowIndex 来自另一份行布局，可能过滤掉/多选行。显式事务用 `tx.snapshotTS`，不受影响；**autocommit 的 SELECT 没有 statement snapshot**，与“快照隔离”的直觉不符。

修复方向：在语句入口取一次 `snapshotTS`，作为参数贯穿 `selectX/fromRows/indexCandidates/tableRowsForJoin`；或让 autocommit 也走一个只读 `Tx`。

### 3.5 DDL 与约束绕过 MVCC

- **`TRUNCATE`** 直接清 `shared.Rows/Flags/RecordIDs`，不清 `RowIDs`、不清版本链、不发布、不推进水位（[execx.go](engine/execx.go#L278)）。
  - 实测：`TRUNCATE; INSERT; UPDATE` → `panic: index out of range [2] with length 1`（`diffRows` 用旧 `RowIDs` 索引新 `Rows`）。
  - 实测（用发布钩子模拟“已发布未提交”窗口）：`TRUNCATE` 后若另一事务发布（`publishTS > commitTS`），读取路径走快照，**被截断的旧行会“复活”**（读到 `[1,2]`）。
  - `TRUNCATE` 也不回滚、不参与事务；与“行级 MVCC”不一致。
- **`ALTER TABLE ... ALTER COLUMN ... TYPE`** 解析为 `ALTER_COL`，但 `ddlX` 没有对应分支，静默 no-op（[sqlx.go](engine/sqlx.go#L1324)）。
- **`CHECK` / `FOREIGN KEY`** 解析后丢弃（[sqlx.go](engine/sqlx.go#L988)），`CREATE TABLE ... CHECK` 可建表但不约束；实测向 `CHECK (a > 0)` 插入 -1 成功。
- **`NOT NULL` 不生效**：`insertX` 只处理 AUTOINCREMENT/DEFAULT/PK，未检查 `Nullable`（[execx.go](engine/execx.go#L500-L530)）；实测插入缺失/显式 NULL 均成功，`UPDATE` 也未检查。
- **`TRUNCATE`/DDL 的 Flush** 会走 `persistPages`，同样会把其他已发布未提交行落盘（3.1 的另一个触发点）。

### 3.6 库 API、驱动与可观测性

`engine` 的公共面仍只有 `Open/Exec/Query/Begin/Flush/Checkpoint/Close/EngineVersion`。缺：

- Catalog（schemas/tables/columns/views/indexes/sequences）——CLI 的 `.tables/.schema`、DDL dump、Web 列表都需要；
- 流式 `Scan`、批量 `InsertRows`——dump/load 的必要条件；
- 类型化错误（syntax/conflict/notfound/readonly/needs-recovery/locked）；
- 只读打开、跨进程锁；
- `ContentVersion` 与 `SELECT @@content_version`；
- `SplitStatements`（CLI 多语句）。

驱动侧仍存在：`LastInsertID` 从未赋值（[driver.go](driver/driver.go#L175)）；NUMERIC 返回 `v.F`（通常 0，[driver.go](driver/driver.go#L225)）；不支持 `time.Time`；无 `RowsColumnType*`；`ctx` 只在入口检查；所有结果全量 materialize。这些是“库化 + CLI”的直接前置（详见第 8 节）。

---

## 4. 缺陷清单

### P0：数据正确性 / 可用性（本次新发现）

| # | 缺陷 | 位置 | 证据 / 影响 |
|---|---|---|---|
| 1 | 未提交的已发布行被其他提交/checkpoint/Close 持久化 | `publishViews` + `persistPages`（[tx.go](engine/tx.go#L278)、[engine.go](engine/engine.go#L298)） | 探针：崩溃重开后未提交行存活；原子性/持久性被破坏 |
| 2 | 发布后失败使可见性水位永久停滞，已提交事务不可见 | `advanceCommitTS`、`completed`（[tx.go](engine/tx.go#L356)） | 探针：tx2 已提交但 `commitTS=0`，SELECT 返回空；之后所有提交都不可见 |
| 3 | `TRUNCATE` 不清 `RowIDs`/版本链/水位，后续 UPDATE panic | `TRUNCATE_TABLE`（[execx.go](engine/execx.go#L278)）、`diffRows`（[mvcc.go](engine/mvcc.go#L282)） | 实测 `TRUNCATE; INSERT; UPDATE` → index out of range [2] with length 1 |
| 4 | `TRUNCATE` 后旧行可被快照“复活” | `snapshotTable`/`visibleRows` + `TRUNCATE` | 实测（发布钩子模拟未提交窗口）：TRUNCATE 后另一事务发布，读取到 `[1,2]` |
| 5 | `Close`/`Checkpoint` 不等待活跃事务，会把已发布未提交行落盘 | `Close`/`checkpointLocked`（[engine.go](engine/engine.go#L572)） | 与 #1 同根；无“活跃事务时拒绝 checkpoint/close”的防护 |

### P1：静默错误答案 / 语义缺口

| # | 缺陷 | 位置 | 实测 / 说明 |
|---|---|---|---|
| 6 | 空输入聚合错误：`COUNT(*)` 返回 1；`COUNT(col)/SUM/AVG/MIN/MAX` 报 `unknown column` | `groupRows` 合成空行（[execx.go](engine/execx.go#L1412)）、`evalAggregate`（[execx.go](engine/execx.go#L2375)） | 实测；`COUNT(*) FROM t WHERE false` 也返回 1 |
| 7 | 聚合 `DISTINCT` 被忽略 | `evalAggregate` 未使用 `x.Distinct` | `COUNT(DISTINCT x)` 与 `COUNT(x)` 等价 |
| 8 | `NOT NULL` 不生效（INSERT/UPDATE） | `insertX` 默认值分支、`updateX` | 实测插入 NULL 成功；约束形同虚设 |
| 9 | `CHECK`/`FOREIGN KEY` 解析后丢弃；`UPDATE` 对 PK/NULL 的约束边界仍不完整 | `parseColumnDef`（[sqlx.go](engine/sqlx.go#L988)） | 实测 CHECK 不生效；README 的约束说明中“UPDATE 不检查主键”已过时（index 测试显示 update 会检查） |
| 10 | `ILIKE` 与 `LIKE` 完全相同（大小写敏感） | `likeMatch`（[execx.go](engine/execx.go#L2228)） | 实测 `'ABC' ILIKE 'abc'` → false |
| 11 | `ALTER COLUMN ... TYPE` 静默 no-op | `ALTER_COL` 解析后无执行分支（[sqlx.go](engine/sqlx.go#L1324)） | 代码确定；用户以为改类型成功 |
| 12 | `EXPLAIN` 因“尾随 token”校验被拒绝；`CTE` 未实现 | `parseX` 尾随校验（[sqlx.go](engine/sqlx.go#L482)）、`WITH` 跳过逻辑 | 实测 `EXPLAIN SELECT` → `unexpected trailing token "SELECT"`；`WITH ...` 报解析错 |
| 13 | 空 WAL 段文件仍导致 `Open` 失败 | `readWALRecords`（[wal.go](engine/wal.go#L142)） | 实测：0 字节 `0000000000000002.wal` → `header too short`；崩溃在段头写入前可触发 |
| 14 | 语句级快照不固定；索引 rowIndex 可能来自另一快照 | `readTable` 每次读 `commitTS`（[execx.go](engine/execx.go#L1069)） | 代码路径确定；并发提交时 FROM/索引/JOIN 可看到不同快照 |
| 15 | 版本链只增不删（删除行永久保留一条版本 + chain 条目） | `gc`（[mvcc.go](engine/mvcc.go#L167)） | 实测 100 行删除后 `chains=100`；长期负载内存与扫描成本增长 |
| 16 | 驱动 API 缺口：`LastInsertID`=0、NUMERIC=0、无 `time.Time`、无列类型、ctx 不可取消、全量 materialize | [driver.go](driver/driver.go#L175)、[driver.go](driver/driver.go#L225)、[exec.go](engine/exec.go#L21) | 代码确定；库化阻塞项 |
| 17 | `@@content_version`/`ContentVersion` 不存在（CLI 新需求） | 无 | `grep '@@'` 为空；CLI 归档命名/展示依赖它 |

### P2：工程与风格

| # | 问题 | 位置 |
|---|---|---|
| 18 | 旧解析器/执行器死代码（约 400+ 行）仍在：`tokenize/parse/stmt/createStmt`、`exec.go` 的 `createTable` | [sql.go](engine/sql.go)、[exec.go](engine/exec.go#L43) |
| 19 | 死标记：`_ = visible`、`_ = keys`、`var _ = strconv.Itoa`；`writeMu` 未使用；`checkpointState.Dirty` 从未填充 | `engine.go`、`value.go`、`sqlx.go`、`wal.go` |
| 20 | `Value.Extra any` 承载 ARRAY/DICT/ENUM/JSON，序列化/比较/显示各写一套 switch；`Table` 字段导出多 | [value.go](engine/value.go) |
| 21 | 只有 `fmt.Errorf`，无 sentinel/类型化错误；错误措辞大小写不统一；驱动无法程序化判错 | 全局 |
| 22 | `readTable`/`versionStore` 的惰性初始化在 RLock 下写 `t.mvcc`，理论上有初始化竞态（现有测试未稳定触发） | [mvcc.go](engine/mvcc.go#L203)、[execx.go](engine/execx.go#L1069) |
| 23 | 文档漂移：README 称“原子提交”“读不阻塞写”“P0 已修复”；实测提交/flush 持有 `d.mu`+`t.mu` 会阻塞读，且 3.1 的 P0 未覆盖；README 的 UPDATE 约束描述过时 | [README.md](README.md) |
| 24 | C ABI 仍用 JSON 传参/结果：大整数经 `[]any` 落为 float64 会丢精度；错误分类靠字符串 | [bindings/go/main.go](bindings/go/main.go) |
| 25 | Python facade 的占位 API（buffer_pool/statistics/explain/autocommit/cancel/pool/bind）仍在本地文件；已不发布，但 README 仍列 C ABI 路径 | `python/nemo`（未跟踪） |

> 旧清单中的 #24–#32 有些已被部分处理（例如删除行已从共享表物理移除），但“全库常驻内存 + 版本链不落盘 + 错误/类型/API 缺口”仍是根问题，故保留在 P1/P2。

---

## 5. 语言与风格

**做得好的**：

- SPDX/MIT 头统一，`docs/provenance.md` 把“独立实现”的边界写清楚了。
- 关键注释（页头偏移、提交可见性、行级冲突、WAL 尾截断）质量高，读代码能看懂“为什么”。
- 测试命名与断言语义比上一版扎实；MVCC/窗口/索引/恢复都有专门文件。
- 错误路径开始成体系（`insertAbort`/`dmlAbort`、冲突错误、tail 截断）。

**仍然不好的**：

- `x` 后缀的 `xparser/xexpr/execX/selectX` 仍暴露“第二套实现”的历史；旧 `sql.go`/`exec.go` 死代码没有清掉，读代码要先分辨哪套是活的。
- `Extra any` 是类型系统退化的核心；每次新增复合类型都要在 4–5 处 switch 里补分支，容易出现 NUMERIC 这类漏网。
- 死标记与死字段（`_ = visible`、`_ = keys`、`writeMu`、`Dirty`）说明重构还没收尾。
- `Table` 的 `Rows/RowIDs/mvcc/dirty` 等状态堆在一起，锁契约靠注释；MVCC 的“共享表/私有视图/版本链”三层关系没有集中封装，3.1 的 bug 正是这种状态分散的直接结果。
- 错误模型仍是字符串；对库消费者和 Web/CLI 的退出码/HTTP 状态映射不友好。

---

## 6. 测试与验证

**实际执行结果**：

| 项目 | 结果 |
|---|---|
| `go vet ./...` | 通过 |
| `go test ./...` | 通过 |
| `go test -race ./...` | 通过 |
| `go test ./engine -cover` | **55.7%** |
| `tools/run_diff_tests.py` | **32/32，12 KNOWN** |
| golden：C++→Go、Go→C++、Go schema→C++ | 通过 |
| 双向 crash/loser undo | 通过 |
| `TestP0TruncatedWALTailTolerated`、`TestP0HeaderPageIsWALLogged` | 通过 |
| Python 90/0/0 | **仓库外本地测试**，干净 clone 无法复现 |

**测试缺口**（正是本次 P0/P1 的来源）：

- 没有“发布后 commit 失败 / 并发 flush / checkpoint 遇活跃事务 / Close 遇活跃事务”的故障注入。
- 没有空表/空输入聚合、`NOT NULL`、`CHECK`、`ILIKE`、`ALTER COLUMN`、`EXPLAIN/CTE` 的用例。
- 没有 `TRUNCATE` 与 MVCC/RowIDs 的用例。
- 没有语句级快照一致性的并发用例（FROM vs 索引 vs JOIN）。
- 没有空/残段 WAL、段头半写、目录 rename 的恢复用例。
- 没有驱动 API（LastInsertID、Numeric、time.Time、ctx 取消）的用例。
- 没有版本链 GC/长跑内存的用例。

覆盖率 55.7% 对数据库引擎仍偏低；关键事务/持久化路径的分支覆盖不足。

---

## 7. 优先级建议

1. **重构 MVCC 提交协议**（最高优先）：
   - 共享表只放已提交行；持久化输入按 commitTS 水位过滤，不按 `shared.Rows` 全量。
   - 提交/发布/刷页串行化，失败可回滚；水位只由真正持久化的提交推进。
   - 补 4 类故障注入测试（3.1）。
2. **修 `TRUNCATE` 与 DDL/MVCC 的集成**：清 RowIDs/版本链、按事务语义发布/回滚；或明确 DDL 需要独占且拒绝活跃事务。
3. **语句级快照**：入口取一次 snapshotTS，贯穿 FROM/索引/JOIN/子查询。
4. **聚合与约束**：空输入语义、DISTINCT、NOT NULL/CHECK/FK、UPDATE 的 NULL/PK 边界。
5. **版本链 GC 与内存上限**：删除无用 chain；把“全内存 + 全表刷盘”列为下一阶段架构升级。
6. **库 API/驱动/错误模型**：Catalog、Scan、InsertRows、Split、typed errors、ReadOnly、Lock、ContentVersion（CLI 前置）。
7. **CLI**：在 API 就绪后按第 8 节落地；不要先写 CLI 再反向侵入 engine。
8. **文档对齐**：删除“原子提交/读不阻塞写/P0 清零”等已被实测推翻的表述；README 的约束描述同步。

---

## 8. 新需求：`nss-nemo` CLI / WebUI

> 本节把 [CLI.md](CLI.md) 的剩余设计并入本报告；CLI.md 保留完整命令/协议细节。许可已落地为 **MIT**，nemo-py 代码已从仓库移除；CLI 发布遵循 MIT + `docs/provenance.md`。

### 8.1 定位与边界

- 仓库同时是**库**和**命令行工具**：`engine` 供 Go 嵌入；`cmd/nss-nemo` 提供 shell/dump/load/web/archive。
- CLI 只依赖 `engine` 公共 API，不 import `bindings/go`，不白盒访问内部状态。
- 二进制名 **`nss-nemo`**；Python 兼容层不随发布；WebUI 仅本地开发调试，无登录。
- 当前 `cmd/` 尚未创建，属于待实现需求。

### 8.2 命令面（定稿）

```text
nss-nemo [db]                                # shell；裸名 = <cwd>/.nemo/<name>，路径 = 目录
nss-nemo -c "SQL" [db]
nss-nemo -f script.sql [db] [--bail] [--echo]
nss-nemo dump <db> --ddl  [-o schema.sql]
nss-nemo dump <db> --data --table T --format sql|csv [-o out|-]
nss-nemo load <db> --table T --csv file [--header] [--null '\N'] [--delimiter ,] [--columns a,b] [--batch N]
nss-nemo web <db> [--bind 127.0.0.1] [--port 8888] [-r|--readonly]
nss-nemo archive <db> [-o name.nmz]
nss-nemo extract file.nmz -o dir [--force]
nss-nemo info <db|file.nmz>
nss-nemo checkpoint <db>
nss-nemo vacuum <db>                         # 占位：明确报未实现（退出码 3）
```

设计约束：

- 不使用两个可选位置参数；schema/table 一律走 flag。
- `dump` 必须显式 `--ddl` 或 `--data`，避免误导出整库。
- `--format` 只作用于 `--data`；结构导出固定为 SQL。
- 退出码：0 成功、1 SQL/运行时错误、2 用法、3 未实现。

### 8.3 dump / load

- **`--ddl`**：`CREATE SCHEMA`（非 main）→ `CREATE SEQUENCE` → `CREATE TABLE`（列/类型/NOT NULL/UNIQUE/PK/AUTOINCREMENT/DEFAULT）→ `CREATE INDEX` → `CREATE VIEW`。
  - 已知保真度：视图当前用 token 拼接 SQL，可能丢字符串字面量；CHECK/FK 不导出；ARRAY/DICT 无字面量。
- **`--data --format sql`**：`BEGIN;` + 多行 `INSERT ... VALUES`（**默认 128 行/条**，`--batch-rows` 可调，单语句约 1 MiB 上限）+ `COMMIT;`；可被 `nss-nemo -f` 直接回放。
- **`--data --format csv`**：标准 `encoding/csv`；`--header`；`--null` 默认 `\N`；ARRAY/DICT v1 明确报错。
- **`load --csv`**：表必须已存在；单文件单事务；错误报行号+列名；`--batch N` 为内存/原子性折中。
- 文本编解码（DATE/TIME/TIMESTAMP/UUID/BYTEA/JSON）放在共享层，CLI/Web/未来 COPY 复用。

### 8.4 WebUI

- 本地单用户；默认 `127.0.0.1`；不做登录/TLS/多用户；非回环地址需显式 `--allow-remote`。
- API 只收 JSON POST，校验 `Origin`/`Sec-Fetch-Site`，不开 CORS；启动 token 放 URL，防跨站/误连（不是登录）。
- 所有引擎调用串行化（一个 mutex）；结果截断（默认 10k 行）。
- **`-r` / `--readonly`**：引擎只读打开；不 checkpoint、不写 WAL；WAL 非空时拒绝启动并提示先 `checkpoint`；拒绝 import/DDL/DML。
- 语法高亮只在 Web：透明 `textarea` + 只读高亮 `<pre>` + vendored Prism（MIT），不做构建链。

### 8.5 archive / vacuum

- `archive`：独占锁 → `Checkpoint()` → 打包 `data.nm` + `manifest.json`（+ `meta.json`），**不打包** `wal/master/lock`。
- 容器 **zip + deflate level 5**（不是 tar+gz）：zip 的 central directory 支持**不解压列目录**与随机访问；gzip 是流，必须解压全量才能确认列表。`archive/zip` 自动 ZIP64；固定 mtime、排序 entry 保证可复现。
- 文件名 `<db>-v<contentVersion>-<sha8>.nmz`；`nss-nemo info foo.nmz` 走 central directory 列目录；`extract` 校验 sha/format，重建空 `wal/`，按 manifest 写 `meta.json` 并重算指纹。
- `vacuum` 暂为占位：明确报未实现，建议 `checkpoint`/`archive`；真正的“重建+孤儿页回收”等增量存储落地后再做，且不要宣称“优化索引”。

### 8.6 内容版本与 `@@content_version`

- DB 级持久化计数器（sidecar `meta.json`），**不是 Go 全局变量**；每次成功提交（DML/DDL）+1；回滚/只读/checkpoint/archive/vacuum 不 +1；允许空洞。
- SQL：`SELECT @@content_version`（BIGINT，单调可比）、`@@engine_version`（TEXT）、`@@database`（TEXT）；同一条语句内只求值一次；`SET @@` 不支持。
- 崩溃/指纹：Open 时用 `data.nm` 指纹与 sidecar 比对，不一致就 +1；extract 时按解包后文件重算指纹，避免 mtime 变化导致误增。
- 归档命名使用已提交版本 + `sha8`；不要用 Go 包级变量或数据库头/NST1 扩展字段（会被 C++ 覆盖/破坏兼容）。
- 依赖：这与 3.6 的 `ContentVersion`/`@@` 是同一批引擎工作。

### 8.7 引擎 API 前置（CLI 开工条件）

| 优先级 | API | 用途 |
|---|---|---|
| P0 | 模块路径可 `go get`；`SplitStatements` | CLI import/multi-statement |
| P1 | Catalog（schemas/tables/columns/views/indexes/sequences）、`Scan`、`InsertRows`、类型化错误 | `dump --ddl/--data`、`load` |
| P2 | `OpenOptions{ReadOnly}`、`OpenOptions{Lock}` | `web -r`、`archive`、互斥 |
| P2 | `ContentVersion` + `@@` 变量 | `info`、归档命名、SQL 读取 |
| P3 | ctx 贯穿、错误位置 | 可取消、友好报错 |

语义要求：Catalog 返回快照；Scan 行不可引用内部 slice 且逐行检查 ctx；InsertRows 整批原子；只读不写盘、WAL 非空返回 `ErrNeedsRecovery`；锁为 OS 级、崩溃可回收；错误 kind 可映射退出码/HTTP 状态。

### 8.8 分工、里程碑与验收

- **分工**：WorkBuddy 独占 `engine/driver/bindings`；CLI 线（lead）独占 `cmd/nss-nemo`、`internal/cli`、`CLI.md`；用独立 git worktree（`.worktrees/cli`）隔离 index；共享文件（`go.mod`/README/.gitignore）只由引擎线改。CLI 线先对 `internal/cli.Backend` 接口 + FakeBackend 开发，等 `engine/api-v1` 再接真实 adapter。
- **里程碑**：
  - P0：主干绿、模块路径、Catalog/Scan/InsertRows/Split/错误（4–6d）
  - P1：shell（readline、事务控制、`-c/-f`/stdin、元命令）（3–4d）
  - P2：dump `--ddl/--data`（SQL 128 行/CSV）、load CSV、文本编解码（6–8d）
  - P3：Web（单页、高亮、catalog/query/export、token/Origin、`-r`）（4–5d）
  - P4：archive/extract/info + ContentVersion + `@@`（3–4d）
  - P5：vacuum 占位、发布脚本（1d）
- **验收**：`go test ./...`、`-race` 绿；`CGO_ENABLED=0 go build ./cmd/nss-nemo`；dump→load→dump 往返；CSV 边界语料；`info foo.nmz` 不解压列目录；`-r` 拒绝写；`SELECT @@content_version` 写/回滚/重启/归档一致；`git archive` 不含 dev 目录。
- **测试**：`internal/cli.Run()` 表驱动 + FakeBackend；CLI golden；httptest；并发冒烟；引擎集成后补 e2e。

### 8.9 明确不做 / 待定

- 不做：XML、SQL `COPY`、Web 登录/TLS/多用户、GNU readline（GPL+cgo）、CLI 内语法高亮、`vacuum` 性能叙事、可选位置参数、多表 CSV 单文件。
- 待定：`@@schema/@@txid` 是否扩展；archive 是否暴露 `--level`；`.nmz` 扩展名最终确认；是否用 `git filter-repo` 清理历史中的 nemo-py 文件。

---

## 9. 变更记录

| 日期 | 变更 |
|---|---|
| 2026-12-07 | 初版评审（P0/P1/P2 清单，5/10） |
| 2026-12-07 | WorkBuddy 更新状态列；旧 P0 9/9 修复 |
| 2026-12-07 | 本次复审：旧 P0 复核通过；新增 MVCC publish/persist P0、TRUNCATE/MVCC P0、空聚合/NOT NULL/ILIKE/空 WAL 段等 P1；合并 CLI 新需求 |
