# 兼容性边界

## 结论

`nss-nemo` 是面向生产的嵌入式数据库引擎，兼容 C++ Nemo 的磁盘格式与 API 形态只是工程约束之一。它已通过 py-nemo 的 90 个 Python 测试，并通过 C++ ↔ Go golden `.nm` 双向读取验证。因此在本测试矩阵覆盖的 SQL、类型和页布局范围内，存量 C++ `.nm` 文件可以被 Go 引擎打开，Go 新写文件也可以被 C++ 引擎打开。

SCHEMA 是唯一有意保留的能力差异：Go 支持 `CREATE SCHEMA` 与 `schema.table`，C++ 不支持该 SQL 语法，但能打开带 schema 的 Go 库并按裸表名访问非 main 表。

## 已实现且与 C++ 结构对齐

| 层面 | 说明 |
|---|---|
| 数据库头 | `data.nm` 页 0 为 128 字节 `DatabaseHeader`，magic `NEMODB\0\0`，CRC32C 校验 |
| 页格式 | 8192 字节页；36 字节 `PageHeader`；`TablePageHeader` 32 字节；12 字节 `Slot`；slot offset/upper bound 保留 C++ `sizeof(PageHeader)=40` 的 4 字节坐标偏移 |
| 记录格式 | 40 字节 `RecordHeader`（含 32 字节 MVCC 头）、null bitmap、定长区、变长 offset 数组 |
| 类型系统 | `TypeID` 数值与 C++ 一致，序列化小端，覆盖 0–29 的主要类型 |
| SQL 状态 | `NEMOSTA1` 元数据页链，支持 schema/table/column/sequence/view/index 持久化 |
| Catalog | `NEMOCAT1` / `NCAT` catalog 页链 |
| SCHEMA | Go 内部 `schema.table`；NST1/catalog 使用裸表名 + 真实 `schema_id`；schema 与 table→schema 映射编码为保留 sequence |
| WAL 布局 | `.nemo/<name>/wal/0000000000000001.wal` 起，24 字节段头，magic `0x4b4c5741`，41 字节记录头，CRC32/IEEE |
| WAL 恢复 | analysis/redo/undo、PageWrite before/after image、CLR、loser transaction abort/end、损坏记录拒绝 |
| Checkpoint | `master.nm` 32 字节记录，`NEMOMCP1` magic 与 CRC32C |
| Python API | `nemo.connect()`、`Database`、`SyncConnection`、`Transaction`、pool、`_nemo` facade |
| 绑定方式 | Go `-buildmode=c-shared` + `ctypes`，替代 PyBind11 |
| 事务语义 | 快照隔离（行级 MVCC）；事务内写自见；按行写写冲突检测；提交后按连续已提交前缀可见；回滚不可见；SAVEPOINT 嵌套 |
| MVCC 存储 | 行版本链仅在进程内存中，记录头的 32 字节 MVCC 位保持全零以维持 C++ 文件兼容；重启即新 MVCC 纪元 |
| SQL 覆盖 | JOIN、聚合、窗口函数（排名/取值/帧内聚合）、集合运算、RETURNING、UPSERT、DDL、内置函数与复合类型 |
| 索引与约束 | 元数据与 C++ NST1/NCAT1 布局兼容；运行时为内存索引（数值键精确比较），支持单列等值/范围（`>`/`>=`/`<`/`<=`/`BETWEEN`）探测、UNIQUE/PRIMARY KEY 检查；不是 B+ 树，不做多列/ORDER BY 利用 |

## 已验证

- `go test ./...`：通过
- `go vet ./...`：通过
- `go test -race ./...`：通过
- `python tools/run_python_tests.py`：90 passed / 0 failed / 0 skipped
- C++ 生成的 golden `.nm` 由 Go `engine.Open` 读取，`SELECT id, name FROM golden ORDER BY id` 返回 `1|alpha`、`2|beta`
- Go 生成的 `.nm` 由 `tools/cpp/nemo_golden.exe` 读取，返回相同的两行
- Go 创建含 `geo.places` 的 schema 库后，Go 通过 `SELECT id FROM geo.places` 读到 2；C++ 可无错打开，并通过 `SELECT id FROM places` 读到 2
- C++ crash + Go 恢复、Go crash + C++ 恢复均撤销 loser 行并保留 committed golden 行
- `python tools/run_diff_tests.py`：32 个 SQL/错误类型用例通过，12 个 C++ 已知宽松/错误行为显式标记为 `KNOWN`
- 本地性能基线由 `python tools/run_bench.py` 与 `python tools/run_readonly_bench.py` 生成，详见 `docs/performance.md`
- 损坏 WAL 段头与损坏 WAL 记录会在 `Open` 时显式报错，不会把数据库误判为可用

## 尚未验证 / 未实现

| 项目 | 状态 | 影响 |
|---|---|---|
| C++ → Go 读取既有 `.nm` | golden 文件测试通过 | 在本测试矩阵内可迁移存量数据 |
| Go → C++ 读取新写 `.nm` | golden 文件测试通过 | 在本测试矩阵内下游 C++ 工具可读 |
| 完整 WAL 回放 / ARIES | 已实现；C++/Go 双向 crash + loser undo 交叉验证通过 | 覆盖本测试矩阵内的恢复语义 |
| SIMD 聚合 | 已评估，暂不启用 | Go 1.27 `simd` 无 ReduceSum，手工归约更慢；详见 `docs/performance.md` |
| 多进程 advisory lock | best-effort，与上游一致，作为兼容性决策保留 | 不阻止跨进程误开同一目录；本工程不将其改为强约束 |
| C++ schema-qualified SQL | C++ SQL 解析器不支持 `schema.table` | C++ 可以按裸表名访问非 main 表；不能解析限定名 |
| 跨 schema 同名裸表 | Go 侧显式拒绝 | C++ SQL state 按裸表名索引表，无法无损表达 `a.t` 与 `b.t` |
| 全部 70+ 内置函数 | 覆盖 py-nemo 测试集所用函数 | 未覆盖的函数需要按测试补齐 |
| 性能基线 | 已建立：逐语句 INSERT 基线与 10,000 行只读扫描/聚合基线 | 本机可复现，不作为跨机器性能承诺 |

## 差分测试计划

1. ~~建立 golden 数据库目录（含 `data.nm`、WAL、`master.nm`），验证双向读取。~~ 已完成。
2. ~~固定 SQL 与参数集合，分别由 C++ 引擎和 nss-nemo 执行，比较结果与错误类型。~~ 已完成 32 用例。
3. ~~在事务提交前后强制终止进程，验证重启后可见行集合与 WAL 回放结果。~~ 已完成双向 crash 场景。
4. 多连接、多表读写混合压测，要求 `go test -race` 通过。
5. 在本机重跑 C++ 基准，逐项设定 Go 实现的接受阈值。

## 升级到存量数据兼容的前置条件

宣布支持打开既有 `.nm` 的两项前置条件现已满足：

1. C++ 生成的 `data.nm` 能被 Go 引擎无错打开，且查询结果一致；
2. Go 生成的 `data.nm` 能被 C++ 引擎无错打开，且查询结果一致。

当前兼容范围是**本测试矩阵覆盖的 SQL/类型/页布局 + py-nemo API/测试语义 + 双向 golden 文件读取 + 本矩阵内的双向崩溃恢复 + 带 schema 库的 Go/C++ 双向打开**。SCHEMA 兼容有明确边界：C++ 只能按裸表名访问非 main 表，不能解析 `schema.table`。矩阵之外的函数与错误类型仍需逐项扩展。
