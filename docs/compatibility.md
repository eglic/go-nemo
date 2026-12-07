# nss-nemo 兼容性边界

读者是负责迁移、集成与跨引擎验证的开发者。

## 结论

nss-nemo 以 Nemo C++ 引擎的 `.nm` 磁盘格式为兼容对象。本测试矩阵覆盖的页布局、类型编号、记录编码、NST1/NCAT1 元数据、WAL 与 checkpoint 范围内，C++ 生成的数据库可由 Go 引擎打开，Go 新写的数据库也可由 C++ 引擎打开。

SCHEMA 是当前唯一有意保留的能力差异。Go 支持 `CREATE SCHEMA` 与 `schema.table`；C++ 不支持限定名，但可按裸表名访问非 main schema 中的表。

兼容性只承诺矩阵内行为，不承诺矩阵外的 SQL 语义与错误类型。C++ 与 Go 的证据见[架构](architecture.md)与[性能](performance.md)。

## 结构对齐

| 层面 | 对齐内容 |
| --- | --- |
| 数据库头 | 页 0 为 128 字节 `DatabaseHeader`，magic `NEMODB\0\0`，CRC32C |
| 页格式 | 8192 字节页；36 字节 `PageHeader`；32 字节表页头；12 字节 slot；slot offset 使用 C++ `sizeof(PageHeader)=40` 的 4 字节偏移 |
| 记录格式 | 40 字节记录头，含 32 字节多版本并发控制（MVCC）位、null bitmap、定长区、变长 offset 数组 |
| 类型系统 | `TypeID` 数值与 C++ 一致，序列化小端，覆盖 0–29 |
| SQL 状态 | `NEMOSTA1` 页链，持久化 schema、表、列、序列、视图与索引 |
| Catalog | `NEMOCAT1` / `NCAT` 页链 |
| SCHEMA | 内部 `schema.table`；NST1/catalog 写裸表名与真实 schema id；映射编码为保留 sequence |
| WAL | 24 字节段头、41 字节记录头、magic `0x4b4c5741`、CRC32/IEEE、before/after 全页镜像 |
| Checkpoint | `master.nm` 32 字节记录，`NEMOMCP1` magic 与 CRC32C |
| 事务持久化 | 行版本链只在内存；记录头 MVCC 位保持兼容；重启进入新的 MVCC 纪元 |

## 已验证

| 项目 | 结果 |
| --- | --- |
| `go test ./...` | 通过 |
| `go vet ./...` | 通过 |
| `go test -race ./...` | 通过 |
| `engine` 覆盖率 | 约 56% |
| C++ golden → Go | 读取 `1|alpha`、`2|beta` |
| Go golden → C++ | 读取相同两行 |
| Go schema 库 → C++ | C++ 可按裸表名读到非 main 表 |
| C++ crash → Go 恢复 | loser 行撤销，committed 行保留 |
| Go crash → C++ 恢复 | loser 行撤销，committed 行保留 |
| 差分矩阵 | 32 用例通过，12 个 C++ 已知差异标记为 `KNOWN` |
| WAL 残尾 | 最后一条不完整记录可截断，后续记录损坏仍拒绝打开 |
| page 0 | 写入 WAL，恢复时按页镜像重放 |

Python 兼容测试集不随仓库发布。README 所述 90 用例只能在本机自备测试集与 C ABI 库时运行，不构成仓库内可复现的验证项。

## 不承诺的边界

| 项目 | 说明 |
| --- | --- |
| 矩阵外的 SQL 语义 | 只验证差分矩阵覆盖的语句与错误类型 |
| 全部 70+ 内置函数 | 只覆盖测试集使用的函数集合 |
| CHECK、FOREIGN KEY、CTE、ALTER COLUMN TYPE | 未实现或未纳入兼容矩阵 |
| B+ 树与多列索引 | 索引为内存结构，不支持多列与 ORDER BY 利用 |
| C++ schema 限定名 | C++ SQL 解析器不能解析 `schema.table` |
| 跨 schema 同名裸表 | Go 显式拒绝，C++ SQL state 无法无损表达 |
| 多进程并发 | advisory lock 为 best-effort，不阻止跨进程误开同一目录 |
| 空 WAL 段 | 0 字节或半写段头仍拒绝打开；只有尾部残记录可截断 |
| CLI 与 WebUI | 尚未提供 |

## 升级与风险

存量 `.nm` 迁移前，先在副本上执行 `go test ./engine -run TestGolden` 与差分矩阵，确认 SQL、类型与页布局落在当前矩阵内。C++ 与 Go 交替写入时，Go 的 schema 映射与 MVCC 版本链不会跨引擎保留；C++ 侧只理解裸表名与磁盘页，不理解 Go 的内存扩展。

跨引擎验证依赖本地 `tools/cpp/nemo_golden.exe` 与上游 C++ 库。干净 clone 缺少该 helper 时，C++ 侧测试会跳过，不能视为已验证。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 1.0 | 重写兼容性文档：补充矩阵、验证结果、空 WAL 段与跨引擎风险 |
