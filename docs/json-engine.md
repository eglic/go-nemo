# JSON 存储引擎设计草案

状态：**P1 核心已实现，P2 起待做**。实现文件按 `engine_json_*` 命名：`engine_json_encoding.go`（文档编解码 v1）、`engine_json_doc.go`（chunk/DocRef）、`engine_json_engine.go`（main.jb/J WAL/目录/CRUD）、`engine_json_sql.go`（SQL 表面）、`engine_json_access.go`（DB 懒加载）；字节级规范见[存储编码规范](encoding.md) §7。术语：NEMO 表引擎指现有的 8KB 页关系表引擎；JSON 引擎指本文讨论的独立文档引擎。

## 0. 结论与关键决策

| 决策 | 选择 | 理由 |
| --- | --- | --- |
| 文档编码 | 二进制规范化 JSON（键排序、数字归一），不以原始文本为真相；**用 `ord` 表保留键序** | 路径索引提取、二进制比较、免二次解析；键序靠每字段 2 字节序号还原，不存原文（重复键写入时拒绝） |
| 文档大小 | 单文档上限 16MB，文档拆 chunk 存（~8KB/块） | 与 MongoDB 对齐；NEMO 的"单行一页"模型不适合大文档 |
| 主存储 | `id → 文档头` 的 B+ 树 + chunk 链；新文件 `main.jb` | 复用现有 PagedFile/WAL/B+ 树，只需参数化文件与 WAL 前缀 |
| WAL | 独立 `wal/J*.wal`，redo-only 页图日志，无 undo | 按既定策略：JSON 引擎不做多文档事务，WAL 只保证可用性 |
| 读一致性 | 读已提交（不做文档快照） | 需求确认：不需要快照隔离 |
| 部分更新 | 标量固定 32B 槽、`STRING` 预留 10% 余量，范围内原地更新；超出或结构变化整文档重写。**编码 v2 引入**，v1（P1）为紧凑编码，读取端兼容两版 | 避免"改一个字段重写整个文档"；MongoDB 单字段更新 / MySQL 8 部分更新的同类目标 |
| 原子性 | 单文档原子（一次提交组） | MongoDB 单文档原子模型；跨引擎/跨文档不承诺 |
| 索引 | 路径表达式索引（标量等值/范围，数组多值）；二期加倒排（containment） | MySQL 函数索引 + MongoDB multikey + PostgreSQL `jsonb_path_ops` 三条路线取长 |
| 模式 | `CREATE JSON TABLE ... PROTOTYPE` 作为集合定义；原型字段作为"生成列"投影 | MySQL functional index / MariaDB virtual column / PG generated column 的同一思路 |
| 与 NEMO 关系 | 同一 DB 目录、不同文件与 WAL；SQL 层可只读 JOIN | 与既定事务策略一致：NEMO 传统事务、JSON 不参与、两者不交叉 |
| 压缩 | 整文档 flate（`compress/flate`，BestSpeed）后按页切块（PageType=8）；压缩率 ≥10% 才启用，压缩文档不做原地补丁 | 不引第三方依赖、按文档生效 |
| 隐藏子表 | P3 一次性切换到 `JSON_TABLE` 表函数，删除旧隐藏子表 | 需求确认：不做并存 |

## 1. 需求与非目标

需求：

- 文档 CRUD：按主键 id 插入/读取/整文档更新/删除；id 支持自增或调用方指定。
- 路径查询：`$.a.b`、`$.items[0].sku`、数组通配；存在性与类型判断。
- 路径索引：对声明路径建索引，支持等值、范围；数组字段多值索引。
- 原型校验：`REQUIRED`、类型、默认值、`ALLOW EXTRA`。
- 关系化访问：原型标量字段可当列查询；对象数组可按序号展开（`JSON_TABLE` 语义）。
- 持久性：崩溃后已提交文档完整；不要求多文档原子、不要求快照隔离。
- 规模：单库千万级文档、单文档 ≤16MB。

非目标（本设计明确不做）：

- 跨引擎事务 / 跨文档事务。
- 任意 JSON 深路径的通用倒排索引（二期再评估）。
- 在线 DDL（JSON 原型的 MODIFY 已支持，NEMO 仍受限）。
- 与外部参考实现（nemo-py/旧 Go 格式）的格式兼容。

## 2. 四家参考实现的可借鉴点

| 引擎 | 存储形态 | 索引方式 | 大值处理 | 事务/恢复 | 借鉴 |
| --- | --- | --- | --- | --- | --- |
| MySQL 8 | 二进制 `json_binary`（类型字节 + 偏移表） | 函数索引（隐藏生成列）+ 多值索引（`CAST(... AS ... ARRAY)`） | 行内，`max_allowed_packet` 限制；8.0.3 支持部分更新 | InnoDB 行级事务、redo/undo | 文档二进制布局、函数索引、多值索引 |
| MariaDB | `JSON` 是 `LONGTEXT` 别名 + 写入校验 | 虚拟列（`VIRTUAL`/`PERSISTENT`）+ 普通索引 | 文本行内 | InnoDB | 原型校验层、持久化投影列 |
| PostgreSQL | `jsonb` 规范化二进制（键排序、去重、偏移） | GIN（`jsonb_ops`/`jsonb_path_ops`）、表达式 B-tree 索引 | TOAST：>2KB 值外置成 chunk 链 | MVCC 快照 | 规范化编码、表达式索引、TOAST chunk |
| MongoDB | BSON | 点路径索引、数组 multikey 索引 | 单文档 16MB；WiredTiger 块压缩 | journal（redo）+ checkpoint，单文档原子 | 16MB 上限、multikey、checkpoint 式恢复 |

明确不学的：MySQL 的 `json_binary` 部分更新复杂度（一期整文档重写）；MariaDB 的"JSON 即文本"（路径索引要靠重新解析，代价高）；MongoDB 的 BSON 类型全集（nemo 值模型已有时，取子集即可）。

## 3. 总览

```text
<db>/
  main.nm            NEMO 表引擎（现有）
  main.jb            JSON 引擎（新）
  master.ms          catalog（engine 字段 + 集合列表）
  wal/
    N00000001.wal    NEMO redo
    J00000001.wal    JSON redo（本引擎）
    K00000001.wal    KV（预留）
```

JSON 引擎内部：

```text
Collection catalog page(s)   ← 集合名、原型、索引定义、统计
  ↓
B+ 树 root（id → DocRef{chunkRoot, totalLen, version, crc}）
  ↓
DocChunk 链（每页 ~8KB 文档片段，头含 docID、offset、len、next、crc）
  ↓
路径索引树（每索引一棵 B+ 树：key=规范化路径值+docID，value=文档 id）
```

复用清单（都是现成代码，只需去掉"NEMO 专用"假设）：

| 现有件 | 位置 | 复用方式 |
| --- | --- | --- |
| 8KB 页、页头、CRC32C | `engine/format.go` | 直接复用；新增页类型 `PageDocChunk` |
| 页文件 + 页缓存 + WAL 钩子 | `PagedFile`（`openPagedFile`/`setWALHook`） | 以 `main.jb` 开第二个实例 |
| 页图 WAL + checkpoint + 段轮转 | `engine/wal.go` | `walManager` 增加前缀参数，使用 `J` |
| 空闲页 bitmap 链（NFR1） | `engine/free_pages.go` | 复用 |
| B+ 树 | `engine/btree.go`（build/lookup/range/release） | 主键树与路径索引树复用 |
| 元数据虚拟 schema | `engine/virtual.go` | `metadata.tables/columns/indexes` 增补 `json` 集合 |
| 原型/路径解析 | `engine/jsontable.go` | 迁入 JSON 引擎，成为文档编解码与校验的一部分 |

## 3.5 与 NEMO 引擎的格式边界（确认项）

结论：**文档的记录格式与编解码是全新的，和 NEMO 的"行元组 + slotted 表页"完全不同；只共享页容器、页缓存、WAL、空闲页与 B+ 树的字节格式。** 两者不能混用同一套记录解码器，也不共享事务/MVCC 状态。

| 层 | NEMO 表引擎 | JSON 引擎 | 是否共享 |
| --- | --- | --- | --- |
| 页容器 | 8192B，36B `PageHeader`，CRC32C `seal()` | 相同 | ✅ 共享 `format.go` |
| 页文件与缓存 | `PagedFile` + 页缓存 + WAL 钩子 | `main.jb` 再开一个 `PagedFile` 实例 | ✅ 共享代码 |
| WAL | 页图 before/after + txn 记录，`N*.wal` | 页图 before/after + 提交组，`J*.wal` | ✅ 共享 `wal.go`（前缀参数化） |
| 空闲页 | NFR1 bitmap 链 | 相同 | ✅ 共享 `free_pages.go` |
| B+ 树页格式 | 键=字符串，叶子值=u64 列表 | 同页格式；主键树值=DocRef，路径索引树值=docID | ✅ 共享 `btree.go` |
| 表/集合的物理组织 | **slotted 表页**：36B 页头 + 32B 表页头 + 12B/槽 + 记录；记录 ≤ 一页 | **共享 slab 页**（小文档装桶、多篇一页）+ **chunk 链**（大文档/压缩文档）；B+ 树 id → DocRef | ❌ 全新 |
| 记录格式 | 40B 记录头（长度/flag/rowID）+ null bitmap + 定长区 + 变长偏移数组 + 变长数据；按列序 | 节点树：1B tag + 对象(ord 表/offset 表/键值) + 数组(offset 表) + 32B 标量槽 + STRING(10% 余量)；按路径访问 | ❌ 全新 |
| 行/文档标识 | `RecordID{page,slot}` + RowID + 版本链 | `docID` + `version`（CAS）+ slab slot 或 chunk 链 | ❌ 全新 |
| 元数据 | schema/行状态在 `main.nm` 的 state payload（NST1） | 集合定义/索引定义在 `main.jb` 自己的 catalog 页；`master.ms` 只登记 engine+名字 | ❌ 全新（state 格式不复用） |
| 事务/MVCC | 快照隔离、version store、savepoint | 无事务/无 MVCC，单文档原子，读已提交 | ❌ 不共享 |
| 索引维护 | 提交时整表重建或 fast path 增量（表页内） | 路径表达式索引，随文档写组增量删旧/插新，multikey 多条目 | ❌ 全新逻辑（仅复用树格式） |
| 值编解码 | `serializeValue`：列值按类型标签写字节，无结构 | 标量叶子沿用同样的类型标签语义（int64/double/string/…），但嵌入节点树 | ⚠️ 只复用"标量字节约定"，不复用元组序列化器 |
| 大值 | 不支持（行长 ~8KB，超出报错） | chunk 链，单文档 ≤16MB；标量原地 patch | ❌ 全新 |

实现含义：

- 不能把 NEMO 的 `serializeRecordWithID`/`deserializeRecord` 用到 JSON 上；JSON 需要独立的 `json_encoding.go`（节点读写、规范化、ord 表、槽/patch）。
- 可以放心复用 `PagedFile`、`walManager`、`btree*.go`、`free_pages.go`，但 `walManager` 要加前缀参数、`btree` 需要新的键编码（路径值 + docID）。
- 两者在同一 DB 目录共存但**互不读取对方文件**：崩溃恢复、checkpoint、VACUUM 都按引擎各管各的；`metadata.tables.engine` 是唯一的逻辑关联。

## 4. 文档编码

### 4.1 类型标签

沿用 nemo 值模型的子集，标签 1 字节：

```text
0 null / 1 false / 2 true / 3 int64 / 4 double / 5 numeric(scaled) /
6 string / 7 bytes / 8 uuid / 9 date / 10 time / 11 timestamp / 12 timestampTZ /
20 array / 21 object
```

未列出的 NEMO 类型（例如 `POINT`、`ENUM`）一期不进 JSON：要么拒绝，要么以字符串存放（评审决定）。

### 4.2 布局

```text
object:  tag(21) count(u32) ordTable[count](u16) offTable[count](u32 相对 payload 起点)
         keyLen(u16) key data ...
array:   tag(20) count(u32) offTable[count](u32) value ...
string:  tag(6) len(u32) bytes
int64:   tag(3) 8 字节小端
double:  tag(4) 8 字节 IEEE754
```

- `offTable` 让路径访问 O(1) 定位字段，不用整文档扫描；键按排序后的下标存储。
- `ordTable` 记录每个存储字段的原始序号；输出/回读时按 `ord` 还原插入顺序，因此**不存原文也能保住键序**（代价：每字段 2 字节）。超过 65535 个字段的文档直接拒绝。
- 键排序（字节序）用于二分查找；**重复键在写入时拒绝**（`duplicate JSON key`），避免"保留哪一个"和序号歧义。
- 数字归一：整数用 int64；超界或带小数点用 double；精度要求高的走 `numeric`（scaled int64，沿用 NEMO 的 NUMERIC 语义）。
- 文档自带 CRC32C（放在 DocRef 与 chunk 头，双重校验）。

### 4.3 大字符串与外部 chunk

文档整体走 chunk 链；**不额外做值级 TOAST**（一期）。若后续出现"大文档里大量小字段、单字段很大"的场景，再引入值级外置（PostgreSQL TOAST 思路），chunk 头留 `flags` 位即可。

### 4.4 原地更新（in-place patch，编码 v2 起）

目标：改一个字段不重写整个文档（对齐 MongoDB 单字段更新 / MySQL 8 部分更新）。

- **标量槽固定 32B**：`null`、整数、浮点、布尔、money/uuid/date/time/timestamp 等标量一律占 32 字节槽（1B tag + 载荷 + 0 填充）。小字符串（编码后 ≤31B）也放进标量槽。
- **`STRING` 预留 10% 余量**：字段载荷分配 `ceil(len × 1.1)`（至少 +8B），记录"容量"；新值 ≤ 容量即可原地写。
- 更新流程：编码新值 → 若落在同一 chunk、且新编码 ≤ 旧容量 → 只改该 chunk 的字节区间，写该页 before/after 到 `J*.wal`，更新 DocRef 的版本/CRC → 提交记录。否则走整文档重写（新链 → 提交 → 释放旧链）。
- **不做**：数组/对象结构变化（增删字段、数组长度变化）、跨 chunk 的搬移，一律整文档重写（一期）；后续可做结构重排。
- 代价：32B 槽会让小文档变大（例如 10 个整数 ≈ +200B）。P1 会给"槽式 vs 紧凑"两版编码做基准，若收益不足则把槽宽降为 16B（money/uuid 外置）或只对顶层字段用槽。
- 索引维护与文档更新同一个提交组：先删旧路径条目、写新条目，再写文档页，崩溃时整组重放。

## 5. 存储层

### 5.1 主键 B+ 树

- key = 文档 id 的定长编码（int64 大端），value = `DocRef{chunkRoot u64, totalLen u32, version u64, crc32 u32}`。
- 扫描：`btreeFirstLeaf` 拿最小 id，`next` 链顺序遍历叶子；`ORDER BY id` 天然有序。
- 删除：从树中删 key，chunk 链整链归还空闲页；文档版本号保留在第二个映射树（见 5.3）。

### 5.2 slab 共享页（小文档）

每页只放一种桶，桶由 JSON 页大小动态生成（`pageSize/2` 折半到 ≥64B，再补 64B）。
文档 block = 12B 头 + payload，块尾即这篇文档的专属增长余量。

- 分配：按 encodedLen 选最小能放下的桶；从集合目录 `JSC1 v4` 的 bucket head 开始找
  未满页（first-free-slot），没有就新分配一页并挂到表头；页满摘链，块释放重新挂链，
  页空归还空闲位图；
- 读取：DocRef 里的 slab 位 + slot 直接定位 block，校验 docID/长度/CRC；
- 原地 patch：顶层标量/字符串仍在 32B cell / 字符串余量内时只重写 block bytes，
  DocRef 版本 +1；新编码超过块容量则回退整文档重写（可能换更大桶）；
- 大文档与压缩文档继续走 chunk 链（压缩块不能原地补丁）。

### 5.3 chunk 链

每页：`PageHeader(36B) + docID u64 + offset u32 + len u32 + next u64 + payload[]`，payload 上限 = 8192−36−24 = 8132B。

- 写入顺序：分配 chunk 页 → 写满 → 写 B+ 树叶子 → 追加 commit 记录 → fsync。
- 更新：先写新链，提交后释放旧链（旧链在 commit 记录之后释放，保证崩溃后要么读到旧链要么读到新链）。
- 压缩：整文档 flate 流按页切块（PageType=8）；读取时一次性解压并校验 CRC；原地补丁遇到压缩块回退整文档重写。

### 5.4 版本与乐观并发

单文档原子不等同于"丢失更新保护"。给每个文档维护 `version`（单调递增，放在 DocRef 里）：

- `UPDATE ... WHERE id=? AND version=?`（MongoDB 的 CAS 语义），失败返回冲突。
- 读默认读最新提交版本；可选 `snapshot` 参数（延迟到二期）。

### 5.4 上限

单文档 ≤16MB（chunk 数上限 2048），超限报 `document too large (...)`；单库文件大小受页号 uint64 与平台限制。

## 6. WAL 与恢复

- 独立 `J*.wal`，记录仍是页图（before/after），与 NEMO 的 WAL 相同格式，**只用 redo**。
- 提交组：一次文档写入（chunk 页 + 树页 + 元数据页）共享一个 `commit` 记录；恢复时整组重放或整组丢弃，等价于单文档原子。
- checkpoint：沿用 `checkpointLocked` 的语义（写 header/master、回收旧段），由 JSON 引擎自己的触发点调用（打开/关闭/后台阈值）。
- 没有 undo：未提交写入崩溃后页图重放会回到旧状态（before 图），因此不需要回滚逻辑。
- 与 NEMO 的 WAL 完全隔离：文件名前缀不同、恢复扫描互不读取（已实现）。

## 7. 索引

### 7.1 路径索引（一期）

```sql
CREATE INDEX idx_user_email ON json_coll (json_path(doc, '$.user.email'));
-- 或复用声明式写法：
CREATE JSON INDEX idx_user_email ON json_coll ('$.user.email');
```

- 每个索引一棵 B+ 树：key = `编码(路径值) + 0x00 + 文档id`，value = 文档 id（与 NEMO 二级索引同构）。
- 支持类型：string、int64、double、bool、date/time/timestamp、uuid。
- 数组路径（`$.items[*].sku`）：同文档多条目（multikey），读侧对同一文档去重。
- 缺失/null：缺失不写条目；null 写特殊条目前缀 `0x01`（可索引 `IS NULL`）。
- 更新：删旧条目 + 写新条目，与文档写入同一提交组；崩溃不会半更新。
- 查询规划：`WHERE json_path(doc,'$.a.b') = ?` 能命中单值索引时走 B+ 树范围扫描，否则全扫 + 过滤。

### 7.2 倒排索引（二期）

- 目标：`doc @> '{"a":{"b":1}}'`、`json_path_exists`、任意路径过滤。
- 结构参考 PostgreSQL `jsonb_path_ops`：对"路径+值"哈希成 key，value 是文档 id 的倒排列表（或再嵌一层 B+ 树）。
- 一期不做：先看路径索引命中率与全扫代价，避免过早复杂化。

### 7.3 与 NEMO 索引的区别

| 维度 | NEMO 索引 | JSON 索引 |
| --- | --- | --- |
| 键来源 | 列值 | 路径表达式提取值 |
| 多值 | 不支持 | 数组路径 multikey |
| 维护时机 | 提交时重建/增量 | 同一文档写组内增量 |
| 缺失值 | 列必有值（或 NULL） | 路径不存在，无条目 |

## 8. 查询与 SQL 表面

### 8.1 DDL

```sql
CREATE JSON TABLE user_setting
PROTOTYPE { user_id: BIGINT REQUIRED PRIMARY KEY, view: { size: INT } }
ALLOW EXTRA;
```

沿用现有语法；`metadata.tables.engine = 'json'`。集合定义（原型、ALLOW EXTRA、key 字段）存 `main.jb` 的 catalog 页，`master.ms` 只登记名字与 engine。

### 8.2 读取

- 原型标量字段作为**生成列**暴露：`SELECT user_id, view.size FROM user_setting WHERE user_id = 1`。
  - 语义 = MySQL 函数索引 / MariaDB virtual column / PG generated column：读取时从文档提取，不额外存储。
- 原始文档：`SELECT user_setting.$ FROM ...`（沿用）。
- 关系化：`JSON_TABLE(user_setting.$.items, '$.items[*] COLUMNS (sku TEXT PATH '$.sku', qty INT PATH '$.qty'))` 作为表函数（二期）；一期先用隐藏子表（见 8.4）。

### 8.3 写入

- `INSERT ... VALUES` 或 `INSERT ... SELECT JSON '...'`；整文档校验原型后写。
- `UPDATE ... SET $ = JSON '...'`、`UPDATE ... SET $.a.b = ?`（路径更新，二期）。
- 一期无多文档事务：`BEGIN` 不覆盖 JSON 集合（写成 READ COMMITTED 只读事务）。

### 8.4 对象数组与隐藏子表

现状：对象数组在 NEMO 引擎里生成 `<table>__<field>` 隐藏表，INSERT/UPDATE 同步。JSON 引擎目标：

- 文档仍是唯一真相；隐藏子表改为**投影**（由 JSON_TABLE/生成列按需展开），或由引擎在写入时增量维护的"关系投影"（MongoDB 的数组索引 vs PostgreSQL 的 jsonb_to_recordset 两种思路）。
- 一期保留"隐藏子表投影 + 同步写"以兼容现有测试，二期切到 JSON_TABLE 表函数，移除隐藏子表。

## 9. 跨引擎边界

| 能力 | 承诺 |
| --- | --- |
| 同库 SQL 只读 JOIN（NEMO 表 ⋈ JSON 集合） | 支持 |
| 跨引擎写事务 | 不支持（与既定策略一致） |
| JSON 文档引用 NEMO 行 | 只存 id，由应用维护；不做外键 |
| 一致性 | 文档级；关系投影最终一致，提供 `reconcile` 命令 |

## 10. 迁移与实施阶段

| 阶段 | 内容 | 验收 |
| --- | --- | --- |
| P1 | 二进制编解码 v1（`ord` 键序、off 表、嵌套数组）+ chunk 存储 + id 树 + CRUD + 原型校验 + `main.jb`/`J*.wal` + checkpoint | 1 万文档随机读写、kill -9 恢复、`go test -race` |
| P2 | 路径索引（单值 + multikey）+ 规划器接入 + metadata 投影 | 索引命中率与全扫对比基准；索引维护与崩溃测试 |
| P3 | 编码 v2（32B 标量槽 + STRING 余量）+ 原地更新（chunk 内 patch）+ 生成列投影 + `JSON_TABLE` 表函数 + **一次性删除隐藏子表** | v1/v2 读取兼容；部分更新后文档/索引一致；旧 JSON TABLE 测试全绿迁移 |
| P4 | 倒排/containment 索引、版本 CAS、压缩（可选，纯 Go） | 基准与回归 |
| P5 | 删除 NEMO 里的旧 JSON TABLE 实现、迁移文档 | 全仓无遗留类型与死代码 |

## 10.1 实现进度（2026-12-09）

| 项 | 状态 | 说明 |
| :-- | :-- | :-- |
| 文档编解码 v1（`ord` 键序、off 表、嵌套数组、重复键拒绝、16MB） | ✅ | `engine_json_encoding.go`，含损坏/截断/深度校验 |
| chunk 页（PageType=7）+ DocRef 3×u64 + 链校验/释放 | ✅ | `engine_json_doc.go`；240KB 往返、重开持久化 |
| 增量 B+ 树 put/remove（分裂、删除、multikey） | ✅ | `btree_mutate.go`（共享设施） |
| `main.jb` + `J*.wal` 提交组、恢复、空闲页 bitmap | ✅ | 每次提交 flushHeader，等同 checkpoint；J 段自动清理 |
| 集合目录 `JSC1`（名字/原型/NextDocID/DocRoot/索引/slab heads） | ✅ v4 | 存于 main.jb 元数据链 |
| CRUD + 扫描（id 升序）+ 版本 +1 | ✅ | Go API + SQL 表面 |
| `CREATE/ALTER/DROP JSON TABLE`、`SELECT`（字段/`$`/嵌套路径）、`INSERT/UPDATE/DELETE` | ✅ | 集合虚拟表 + `jsonPathValue`；旧的 NEMO 隐藏子表已删除 |
| 原型 Required/默认值/ALLOW EXTRA 校验 | ✅ | INSERT 时校验 |
| 路径索引（单值/multikey）+ 管理 | ✅ | `engine_json_index.go`：可排序键编码、通配符展开、建索引回填、增删改维护、CREATE/DROP INDEX |
| 规划器等值下推 | ✅ | `engine_json_planner.go`：单表 AND 等值 → 索引候选 id 集（交集），WHERE 仍复核 |
| 规划器范围下推 | ✅ | `>`/`>=`/`<`/`<=` + 数值字面量；键序可比较，非数值标签（null/bool/字符串）作为安全超集并集，WHERE 复核 |
| 编码 v2（32B 槽/原地 patch） | ✅ | 默认写 v2；v1 可读；SQL UPDATE 先走 patch 快路径，不满足则整文档重写 |
| 批量写 + WAL 组提交 | ✅ | `InsertDocuments`/`UpdateDocuments`/`DeleteDocuments`；每次提交一次 fsync |
| 对象数组子表 → `JSON_TABLE` 表函数 | ✅ | `FROM JSON_TABLE(json, path COLUMNS (col type PATH ...))`，支持 JOIN/空数组/JSONB 列；旧子表已删 |
| 版本 CAS | ✅ | DocRef.version + `WHERE __version = n`；写操作串行化，检查/写入不可插队 |
| 倒排/containment 索引 | ⏳ P4 | 压缩已提前实现 |
| 显式事务 | ❌ 不支持（按设计） | 单文档原子；混入事务报错 |

每阶段独立可回滚（不同文件、不同 WAL 前缀；旧实现可保留到 P5）。

## 10.2 当前基准（2026-12-09，Windows / Intel Ultra 5 125H）

`go test ./engine -run '^$' -bench BenchmarkJSON -benchtime=300ms`：

| 基准 | 结果 | 说明 |
| :-- | :-- | :-- |
| `BenchmarkJSONCodec`（编+解） | ~1.6–2.0 µs/op，43 allocs | 小文档（~120B） |
| `BenchmarkJSONDocPut` | ~3–4.5 ms/doc | 每文档一次提交（**已组提交**：整组 WAL 一次 fsync） |
| `BenchmarkJSONDocBatchInsert100` | ~50 ms/100 文档（**~0.5 ms/doc**） | 批量 API，单次提交 |
| `BenchmarkJSONDocBatchUpdate100` | ~24 ms/100 文档（**~0.24 ms/doc**） | 批量 API，含原地补丁/回退 |
| `BenchmarkJSONDocPatchInPlace` | ~3.1 ms/次 | 原地补丁本身很小，提交成本占主导 |
| `BenchmarkJSONDocGet` | ~63 µs/doc，292 allocs | B+ 树查找 + chunk 读 + 解码 |
| `BenchmarkJSONScanTable5000` | ~173 ms/5000 行，~18 KB/行 | 解码 + 渲染并物化虚拟表 |

优化已完成：WAL 组提交（每条记录不再各自 fsync）、批量写 API（`InsertDocuments` /
`UpdateDocuments` / `DeleteDocuments`，SQL 的 INSERT/UPDATE/DELETE 已按语句走批量）。
单文档写入从 ~13.8 ms 降到 ~3–4.5 ms；批量插入 100 条约 50 ms。

剩余瓶颈：每条文档仍要写 chunk 页图 + B+ 树页图（每条约 2–4 个 8 KB 页图进 WAL）、
逐条 B+ 树插入的页读写、以及每次提交的目录/bitmap 重写。10 万文档按批量写估算
（~0.5 ms/doc + 每文档 ~1 个 8 KB chunk）约 1 分钟量级、文件 ~800 MB，应在批量
API 下用独立基准跑，而不是放进 CI。

## 10.3 实现完整度审计（2026-12-09）

### 已完成（可按设计使用）

| 层 | 内容 |
| :-- | :-- |
| 编解码 | v2 二进制（32B 标量槽、字符串余量）、v1 只读兼容、重复键拒绝、深度 64、字段 65535、单文档 16MB |
| 存储 | chunk 页（PageType=7 原始 / 8 flate 压缩流）、按文件页大小（main.jb 默认 2KB）、DocRef（chunkRoot/version/len/crc）、链校验、跨块回退、空闲页 bitmap 持久化 |
| 目录 | JSC1 v4（集合/原型/NextDocID/DocRoot/索引/slab bucket heads），兼容 v1-v3 |
| WAL/恢复 | `J*.wal`、组提交（每提交一次 fsync）、只重放已提交组、页 LSN 幂等、打开/关闭清段 |
| CRUD | 插入/覆盖/删除、批量 API、版本 CAS（`__version`）、原地补丁与回退；补丁会同步维护索引 |
| 索引 | 路径索引（`$.a`、`$.a.b`、`$.a[0]`、`$.items[*]`）、multikey、UNIQUE、建索引回填、增删改维护、DROP、等值与数值/字符串范围下推、跨类型安全超集 |
| SQL | `CREATE/ALTER(ADD)/DROP JSON TABLE`、`SELECT`（字段/`$`/`$.path`）、`INSERT`（列/`$`）、`UPDATE`（字段/`$`）、`DELETE`、`JSON_TABLE`、JOIN、`metadata.tables.engine=json` |
| 类型 | JSONB 一等二进制值；`JSON` 为别名；CAST 文本↔JSONB；拒绝 JSONB 隐式写入文本/标量列 |
| 只读打开 | ✅ `OpenOptions{ReadOnly:true}` 下以只读页文件打开 `main.jb`，不建 WAL/不写页；J WAL 非空时拒绝并提示先可写恢复 |

### 尚未完成 / 已知限制

| 项 | 现状 | 影响 / 计划 |
| :-- | :-- | :-- |
| `JSON_TABLE` 扩展 | 已支持相关（lateral）源、INNER/CROSS/LEFT JOIN；缺 NESTED PATH、FOR ORDINALITY、错误列 | 深层嵌套数组展开受限 |
| 索引覆盖 | 字符串等值/范围已下推、支持 UNIQUE 路径索引；仍无倒排/containment、无复合路径索引 | 包含类查询全扫 |
| 嵌套原型演进 | 嵌套字段的 MODIFY 需 DROP + ADD | 多一步操作 |
| 压缩 | ✅ 整文档 flate（PageType=8），压缩率 ≥10% 才启用；压缩文档不做原地补丁 | 空间 |
| 10 万文档基准 | 未跑（估算 ~1 分钟、~800MB） | 缺大规模数据验证 |
| 读锁粒度 | 提交期间读被 RWMutex 挡住（先保证正确性） | 写多时读延迟 |
| JSON CSV 导出 | 列为“原型字段 + `$`”，适合查看，不保证回灌 | 需要回灌请用 SQL dump |
| Web 体验 | ✅ 表页展示路径索引；`$`/JSONB 单元格自动 pretty/折叠 | — |
| CLI | `.tables` 不标 engine；dump 不保留 `__id`/`__version`（业务 id 字段保留） | 可接受 |

### 记录但暂不做（性能）

1. **B+ 树右端叶子缓存**：文档 id 递增，插入几乎总在右端，缓存最右叶子可省逐条下降与父页读写；
2. **去掉逐次目录重写**：`NextDocID` 打开时由 id 树最后一页推导，目录只在原型/索引/根页变化时写。

以上两项待批量写稳定后再评估；当前批量写 100 条约 50ms 已能满足开发期使用。

### 10 万文档规模验证（2026-12-10）

命令（会写约 150MB，默认跳过）：

```bash
NEMO_JSON_SCALE=1 NEMO_JSON_SCALE_DIR=D:/Temp/nemo-scale \
  go test ./engine -run TestJSONScale100k -v -timeout 30m
```

本机结果（Intel Ultra 5 125H / Windows，main.jb 默认 1536B 页，批量 2000 文档/提交）：

| 指标 | 结果 |
| :-- | :-- |
| 写入 100,000 文档 | **14.8 s**（~0.15 ms/doc），`main.jb` 154 MiB |
| 路径索引回填（`$.n`） | 8.5 s |
| 随机读 1000 次 | 29 µs/次 |
| 全量扫描 100,000 文档并解码 | 0.81 s（~8.1 µs/doc） |
| 索引等值查询（命中 100 个 docID） | < 1 ms |
| Web 表页（offset 50,000，100 行） | 50 ms（`JSONTablePage`） |

页大小对比（同数据集、同机器）：

| 页大小 | 写入 | main.jb | 随机读 | 扫描 | 索引回填 | Web 表页 |
| :-- | :-- | :-- | :-- | :-- | :-- | :-- |
| 8 KB | 52.8 s | 788 MiB | 126 µs | 3.62 s | 28.7 s | 48.6 ms |
| 2 KB | 21.0 s | 202 MiB | 46 µs | 1.01 s | 9.7 s | 65.6 ms |
| **1.5 KB** | **14.8 s** | **154 MiB** | **29 µs** | **0.81 s** | **8.5 s** | **50 ms** |

**信封工作流**（2000 文档，先插空信封，再 10 轮逐步加字段，每步约 200B）：

| 页大小 | 空信封 | 增长后 | 插入 | 每轮更新 |
| :-- | :-- | :-- | :-- | :-- |
| 8 KB | 15.8 MiB | 31.4 MiB | 0.42 ms/doc | 0.51 ms/update |
| 2 KB | 4.1 MiB | 8.0 MiB | 0.17 ms/doc | 0.41 ms/update |
| **1.5 KB** | **3.1 MiB** | **6.0 MiB** | **0.11 ms/doc** | **0.38 ms/update** |

删除全部文档后文件不缩（6.0 MiB 保持），但空闲页会持久化并在重开后复用；
再次插入空信封文件不增长。因此删除是“逻辑释放”，不是物理 shrink。

## 11. 风险与开放问题

1. **规范化与键序**：已用 `ord` 表解决（不存原文）；重复键写入直接拒绝，不做"后者覆盖"。
2. **读一致性**：已确认不做文档快照，采用读已提交；集合扫描期间的新插入/删除可见（与 MongoDB read concern 类似），文档内读取按 chunk crc 校验，不会撕裂。
3. **路径语法**：已确认先冻结 `$.a.b`、`$.a[0]`、`$.items[*]` 三个形态。
4. **32B 槽的空间代价**：小文档会变胖（10 个整数约 +200B）；P1 基准决定是否降槽宽或只对顶层字段用槽。
5. **索引维护成本**：原地更新只重算受影响路径的条目；整文档重写时全量重算。大文档高频更新仍需基准验证。
6. **chunk 链碎片**：原地 patch 不改链结构，但整文档重写会产生碎片，需要后台 compaction（WiredTiger checkpoint 的同类问题）。
7. **隐藏子表一次性切换**：已确认不做并存；P3 直接重写现有 JSON TABLE 测试。
8. **路径索引的统计信息**：规划器需要基数估计，一期先"索引存在即走索引"的保守策略。

## 12. 性能基准计划

- 文档大小 200B / 2KB / 100KB / 1MB；1k/100k 文档。
- 指标：插入吞吐、点读延迟、全扫吞吐、路径索引命中查询、更新（整文档 vs 原地 patch）、崩溃恢复时间、WAL 放大倍数、文件占用。
- 对照：NEMO 表 + TEXT（现状借用）、SQLite JSON1、LevelDB 文档式存储（各跑同一批数据）。
- 目标：点读延迟 ≤ NEMO 行读的 2 倍；全扫吞吐 ≥ 50MB/s；WAL 放大 ≤ 4×（单文档写组）。
