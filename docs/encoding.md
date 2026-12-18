# 存储编码规范（字节级）

状态：页/WAL/NEMO/JSON/FIFO 部分为**已实现**；KV 与 JSON 路径索引仍是设计。所有多字节整数小端；校验和默认 CRC32C（Castagnoli），WAL 记录用 CRC32-IEEE（与既有实现一致，见各节）。

## 0. 命名约定

- 每个引擎的编解码文件用 `engine_<引擎>_<职责>.go`，避免和通用的 `json_encoding` 之类名字混淆：
  - NEMO：`engine_nemo_value.go`（值编解码）、`engine_nemo_record.go`（记录/表页）、`engine_nemo_state.go`（state/catalog 负载）
  - JSON（规划）：`engine_json_encoding.go`（文档节点编解码）、`engine_json_doc.go`（chunk/DocRef）、`engine_json_catalog.go`（集合目录）
  - KV（规划）：`engine_kv_*.go`
- 共享基础设施保持通用名：`format.go`（页容器）、`wal.go`、`btree.go`、`free_pages.go`。

## 1. 文件布局

```text
<db>/
  main.nm           默认 NEMO space 页文件（页 0 是 DatabaseHeader）
  main.jb           JSON 引擎页文件
  main.mq           FIFO 引擎页文件
  main.lg           LOG 引擎文件
  <space>.<ext>     自定义 tablespace 文件；文件名由 master 的 space 记录给出
  master.ms         MST1 逻辑注册表（见 11 与 master.md）
  master.nm         NEMO 全局 checkpoint 记录（32B，见 3.5）
  lock              pid 锁文件
  wal/
    N00000001.wal   NEMO WAL 段（前缀 N）
    J00000001.wal   JSON WAL 段（前缀 J）
    F00000001.wal   FIFO WAL 段（前缀 F）
    K00000001.wal   KV WAL 段（前缀 K，未实现）
    json-<id>/      自定义 JSON space 的独立 WAL 目录
    fifo-<id>/      自定义 FIFO space 的独立 WAL 目录
  *.db              外部只读 SQLite（自动挂载为同名 schema）
```

段文件名 = `<前缀><8 位十进制序号>.wal`；恢复扫描只读取本引擎前缀。

## 2. 页容器

页大小固定 8192 字节。页 0 是 128B `DatabaseHeader`，其余页以 36B `PageHeader` 开头。

### 2.1 PageHeader（36B）

| 偏移 | 大小 | 字段 |
| --: | --: | :-- |
| 0 | u64 | PageID |
| 8 | u8 | PageType |
| 9 | u8 | Flags |
| 10 | u16 | HeaderVersion |
| 12 | u64 | LSN |
| 20 | u64 | Generation |
| 28 | u32 | PayloadSize |
| 32 | u32 | Checksum |

Checksum = CRC32C(整页)，计算前 Checksum 字段置 0。

### 2.2 PageType

| 值 | 含义 |
| --: | :-- |
| 0 | Invalid |
| 1 | Metadata（状态/链表页） |
| 2 | Table（NEMO slotted 表页） |
| 3 | Index（B+ 树页） |
| 4 | FreeSpace（NFR1 空闲页 bitmap） |
| 5 | Overflow（保留，未使用） |
| 6 | Internal（保留，未使用） |
| 7 | DocChunk（JSON 文档块，规划） |

### 2.3 DatabaseHeader（页 0，128B）

| 偏移 | 大小 | 字段 | 值/说明 |
| --: | --: | :-- | :-- |
| 0 | 8 | Magic | `NEMODB\0\0` |
| 8 | u32 | FormatVersion | 2 |
| 12 | u32 | PageSize | 8192 |
| 16 | 16 | DatabaseID | 随机 |
| 32 | u64 | CreationTimestamp | Unix 秒 |
| 40 | u64 | CatalogRootPage | |
| 48 | u64 | FreePageRoot | NFR1 链首 |
| 56 | u64 | NextPageID | |
| 64 | u64 | Flags | bit0 = 禁用错误日志 |
| 72 | u32 | Checksum | |
| 76 | u64 | CheckpointLSN | |
| 84 | u64 | MetadataRootPage | state 链首 |
| 92 | u64 | CommitTS | MVCC 提交水位 |
| 100 | u64 | PublishTS | |
| 108 | u64 | VersionLogRoot | |
| 116 | u64 | ContentVersion | 每次提交 +1 |

## 3. WAL

### 3.1 段头（24B）

| 偏移 | 大小 | 字段 |
| --: | --: | :-- |
| 0 | u32 | Magic `0x4b4c5741` |
| 4 | u32 | Version 1 |
| 8 | u64 | SegmentID |
| 16 | u64 | 起始 LSN |

段最大 256MB，超过后轮转新段；checkpoint 在没有活动事务时会轮转到新的空段并删除旧段，
因此 checkpoint 后 WAL 只剩一个空段（有活动事务时因 undo 需要仍保留旧段）。

### 3.2 记录头（41B）

| 偏移 | 大小 | 字段 |
| --: | --: | :-- |
| 0 | u64 | LSN |
| 8 | u64 | TxnID |
| 16 | u64 | PrevLSN |
| 24 | u64 | UndoNextLSN |
| 32 | u8 | Type |
| 33 | u32 | PayloadLen |
| 37 | u32 | Checksum（CRC32-IEEE，覆盖 0..36 与 payload） |
| 41 | n | Payload |

类型码：1 txn begin、2 commit、3 abort、4 end、13 page image、20 checkpoint begin、21 checkpoint end、30 CLR。

### 3.3 页图记录（Type=13）

```text
u64 SpaceID | u64 PageID | u32 BeforeLen | Before[BeforeLen] | After[PageSize]
```

SpaceID 是 master 分配的 space id（每个 space 都有，含内置；NEMO main 为 1，具体见
space-architecture §3），用来把页图路由到对应的 `PagedFile`；After 的长度是该 space 的页大小，
不再假设 8192。
Before 为空表示新页。恢复时重放 After；abort/未提交的组按 Before 还原（本实现用页图 + 提交记录保证原子性）。

### 3.4 checkpoint end 负载（Type=21）

```text
u64 magic 0x31504b434f4d454e | u32 version 2 | u64 MaxTxnID
u32 txnCount | u32 dirtyCount
txnCount   × { u64 ID | u64 FirstLSN | u64 LastLSN }
dirtyCount × { u64 SpaceID | u64 PageID | u64 RecLSN }
```

v1（`{PageID, RecLSN}`，16B/项，version=1）不再接受；v2 的脏页表以 `(SpaceID, PageID)`
为键，analysis 与 redo/undo 都按 `SpaceID` 分发到对应 `PagedFile`（见 space-architecture §5.2）。

### 3.5 master.nm（32B checkpoint 记录）

```text
8B "NEMOMCP1" | u32 version 1 | u64 CheckpointLSN | u64 Timestamp(unixnano) | u32 checksum
```

记录最近一次 NEMO checkpoint 的 begin LSN。多 space 下它是**全局 checkpoint 指针**：
恢复从它指向的 checkpoint 状态开始，WAL 可截断的上限取各 space header 的 `CheckpointLSN`
与本文记录的最小值（见 space-architecture §5.2）。`master.ms` 是另一套格式（§11），两者不要混用。

## 4. 空闲页 bitmap（NFR1）

链式页，PageType=4。每页负载：

| 偏移 | 大小 | 字段 |
| --: | --: | :-- |
| 0 | 4 | Magic `NFR1` |
| 4 | u32 | chunk 字节数 |
| 8 | u64 | next 页（`^0` 结束） |
| 16 | u64 | total 页数 |
| 24 | u64 | bit offset |
| 32 | n | bitmap 字节（bit=1 表示空闲） |

单页可跟踪 `(8192-36-32)*8 = 64,992` 个页。

## 5. B+ 树页（NBTR）

PageType=3，HeaderVersion=1。负载：

| 偏移 | 大小 | 字段 |
| --: | --: | :-- |
| 0 | 4 | Magic `NBTR` |
| 4 | u8 | kind：1 leaf / 2 internal |
| 5 | u8 | flags：bit0 = root |
| 6 | u16 | key count |
| 8 | u64 | leaf next（internal 不用） |
| 16 | u64 | leaf prev（internal 不用） |
| 24 | n | entries |

entry：

```text
leaf:     u16 keyLen | key bytes | u16 rowIDCount | rowIDCount × u64
internal: u16 keyLen | key bytes | u64 child
```

约束：key ≤ 4096B，leaf 每键 ≤1024 个 u64。internal 键是该子树最小键；查找取 key ≤ 目标的最右项。

## 6. NEMO 表引擎编码

### 6.1 表页（PageType=2，slotted page）

页头 36B 之后是 32B 表页头（偏移为**页内绝对偏移**）：

| 偏移 | 大小 | 字段 |
| --: | --: | :-- |
| 36 | u64 | next page |
| 44 | u64 | prev page |
| 52 | u32 | slotCount |
| 56 | u32 | lower（槽区末尾） |
| 60 | u32 | upper（记录区起点） |
| 64 | u32 | live slot 数 |

槽区从 68 开始，每槽 12B：

| 相对槽偏移 | 大小 | 字段 |
| --: | --: | :-- |
| 0 | u32 | 记录位置（实际字节位置 = 值 − 4，历史坐标平移） |
| 4 | u32 | 记录长度 |
| 8 | u16 | flags：bit0 live、bit1 deleted |
| 10 | u16 | 保留 |

初始化：`lower=72`、`upper=8196`（`pageSize + 4`）；记录从 `upper` 向下生长。空闲 = `upper-lower`；插入需要 `len(record)+12 ≤ 空闲`（复用 dead 槽时不加 12）。`compact()` 把存活记录压到页尾并回收尾部 dead 槽。

### 6.2 记录（40B 头 + 负载）

| 偏移 | 大小 | 字段 |
| --: | --: | :-- |
| 0 | u32 | 整条记录长度（含头） |
| 4 | u16 | flags |
| 6 | u16 | 保留 |
| 8 | u64 | 逻辑 RowID |
| 16 | 24 | 保留 |

flags：bit1 hasNulls、bit2 hasVarlen、bit3 varOffsetsIncludeNulls（bit0 空闲）。

负载顺序（与建表列序一致）：

```text
[hasNulls] null bitmap: ceil(ncols/8) 字节，bit i = 第 i 列为 NULL
定长区：按列序连续存放 FixedSize>0 的列
[hasVarlen] 变长偏移数组：每个变长列 u32（相对变长数据起点的累计偏移；includeNulls 时含 NULL 列）
变长数据：各变长列顺序拼接
```

FixedSize：BOOLEAN 1、SMALLINT 2、INTEGER/REAL/DATE 4、BIGINT/DOUBLE/TIME/TIMESTAMP/TIMESTAMPTZ 8、INTERVAL 16、UUID 16；其余 0（变长）。单条记录必须放得进一个空表页：上限 `freeSpace(空页) - slotSize = 8112` 字节，超过在分配页之前报 `row too large`。

### 6.3 值编码（state 默认值、默认表达式等使用；记录内按列布局，不打标签）

NULL 由外层包装/位图表示；`serializeValue` 不写 NULL。

| 类型 | 字节布局 |
| :-- | :-- |
| BOOLEAN | u8 0/1 |
| SMALLINT | i16 |
| INTEGER | i32 |
| BIGINT | i64 |
| REAL | f32 |
| DOUBLE | f64 |
| NUMERIC | i64 系数 + u8 scale |
| CHAR/VARCHAR/TEXT | UTF-8 原始字节（长度由列/外层提供） |
| BYTEA | 原始字节 |
| DATE | i32（epoch 天数） |
| TIME | i64（当日微秒） |
| TIMESTAMP / TIMESTAMPTZ | i64（epoch 微秒） |
| INTERVAL | i64 months + i64 days + i64 micros |
| UUID | 16 字节 |
| JSONB | 文档节点编码（v2 二进制文档；`JSON` 是其别名，不再有文本 JSON 类型） |
| ARRAY | u32 count + u16 `0xffff` + u16 elemType + count×(u16 kind + u32 len + payload) |
| DICT | u32 count + count×(u32 keyLen + key + u16 kind + u32 len + payload)，key 排序 |
| ENUM | u32 id + u32 labelLen + label |
| BIT/VARBIT/INET/CIDR/MACADDR/RANGE | 文本字节 |
| POINT | u8 dim + dim×f64（x,y,z） |

### 6.4 state 负载（NST1）

Magic `NEMOSTA1`（8B），随后：

| 段 | 布局 |
| :-- | :-- |
| version | u32 = **10** |
| 序列/伪序列 | u32 count；每项：str name、i64 current、i64 start、i64 increment、i64 min、i64 max、u8 cycle、u8 called。schema 注册用保留名 `__nemo_schema__` 编码；只在默认 space 出现 |
| 视图 | u32 count；每项：str name、str sql |
| 表 | u32 count；每表：**u64 object_id**（v9 起；logical 名与 schema 只在 master）、u64 autoColIdx、str autoSeqName、u32 列数 |
| 列 | str name、u32 type、u8 nullable、str 表名（历史重复字段）、u8 autoIncrement、str seqName、u8 primaryKey、u8 unique、u8 hasDefault（+ 带标签值：u16 kind + u8 isNull；非空再 u32 len + 值字节）、u32 length、u32 **elemType**（v8 新增）、str comment、str enumName、str caseMode |
| 表尾 | u64 rootPage、u32 0（历史行数）、str table comment、u32 uniqueGroups（每组 u32 列数 + 列名）、u32 primaryKey（列名）、str JSON 原型（JSON 文本或空串） |
| 索引 | u32 count；每项：str name、**u64 table object_id**、str column（单列拼写）、u32 列数 + 列名列表（复合索引按 key 顺序）、u8 unique、u64 root |
| 约束 | u32 表数；每表：**u64 table object_id**、u32 列数；每列：str column、str check、str refTable、str refColumn |
| 枚举 | u32 count；每项：str name、u32 值数、值 str 列表 |
| 密码盐 | str passwordSalt |

`str` = u32 长度 + 原始字节。

每个 NEMO space 文件各有一条 NST1 链，只写该 space 的表/索引/约束；序列、视图、schema、枚举、密码盐只在默认 space（`main.nm`）出现。加载时按 `object_id` 从 master 取 schema/name，文件与 master 的归属不一致即拒绝打开。

### 6.5 catalog 镜像（NCT1）

Magic `NEMOCAT1`（8B），u32 version=1，随后 u32×5（next schema/table/column/index/constraint id），schema 列表（u32 id + str name），表列表（u64 id、u32 schemaID、str 裸名、u32 version=0、u64 root、u32 列数；每列 u32 colID、str name、u32 type、u32 序号、u8 nullable、u8 optLength=0、u8 optPrecision=0、u8 optScale=0、u8 hasDefault=0），索引列表（u64 id、u32 1、u64 tableID、str name、u32 1、u32 colID、u64 root=0、u32 height=0、u8 unique、u8 primary=0、u32 indexType=0）。

注意：NCT1 镜像**不携带**列长度/元素类型/默认值（这些在 NST1 里），只用于目录读取兼容。

## 7. JSON 引擎编码（v1/v2/v3 已实现）

> 页大小按文件记录在 header 的 `PageSize` 字段：`main.nm` 默认 8192B、`main.jb` 默认 1536B；
> 新建库可用连接字符串 `?NemoPageSize=8192&JsonPageSize=1536` 指定（仅创建时生效）。
> JSON 页大小必须是 **64B 的倍数**（512..65536），否则拒绝打开；旧的 8192B/2048B
> `main.jb` 仍可直接打开。分块/记录容量按各自页大小计算。

### 7.1 文档节点 tag

| tag | 类型 | 负载 |
| --: | :-- | :-- |
| 0 | null | 无 |
| 1 | false | 无 |
| 2 | true | 无 |
| 3 | int64 | 8B 小端 |
| 4 | double | 8B IEEE754 |
| 5 | numeric | 适用时 i64 系数 + u8 scale |
| 6 | string | u32 len + bytes |
| 7 | bytes | u32 len + bytes |
| 8 | uuid | 16B |
| 9 | date | i32 |
| 10 | time | i64 micros |
| 11 | timestamp | i64 micros |
| 12 | timestampTZ | i64 micros |
| 20 | array | u32 count + offTable[count](u32) + values |
| 21 | object | u32 count + ordTable[count](u16) + offTable[count](u32) + 排序后的 key/value |

### 7.2 编码版本与对象/数组

文档首字节是**编码版本**：`1` = 旧紧凑编码（只读兼容），`2` = 32B 标量槽编码（只读兼容），
`3` = 当前写入版本（紧凑标量 + 字符串余量）。读取端支持 v1/v2/v3；v2 文档可读，但原地
patch 只对 v3 生效，旧文档更新时整文档重写为 v3。

v3 节点：

| 类型 | 布局 | 额外长度 |
| :-- | :-- | ---: |
| null / false / true | 1B tag | 0 |
| int64 / double / time / timestamp / timestampTZ | 1B tag + 8B | 8B |
| numeric | 1B tag + i64 系数 + u8 scale | 9B |
| date | 1B tag + i32 | 4B |
| uuid | 1B tag + 16B | 16B |
| string / bytes | 1B tag + u32 len + u32 cap + cap bytes（cap = roundUp8(len)） | cap 字节，0–7B 尾部余量供原地更新 |
| array | 1B tag + u32 count + offTable[count](u32) + values | — |
| object | 1B tag + u32 count + ordTable[count](u16) + offTable[count](u32) + 排序后的 `u16 keyLen + key` + values | — |

- 对象键按字节序排序存储，`ordTable` 还原原始顺序；重复键写入时拒绝，字段数 ≤ 65535。
- 所有偏移都是**文档内绝对偏移**，因此标量/字符串不需要按固定槽对齐；字符串的
  `cap` 取 `roundUp8(len)`（8B 对齐，最多 7B 余量），这段尾部余量就是原地更新的空间。
  长字符串不再按 10% 预留，避免大文档浪费；短状态值仍可覆盖 `active`→`inactive` 这类同槽更新。
- v2 旧格式（32B 标量槽、字符串 len/cap 单元）仅保留读取路径；v1 同样只读。
- 单文档上限 16MB；chunk 数上限 2048。

原地 patch 规则（v3，`engine_json_patch.go`）：

- 顶层字段；字符串新长度 ≤ 原 `cap` → 覆盖并保持 span 长度不变；
- 标量只允许**同编码长度**替换（int↔double↔time 都是 9B；null↔bool 都是 1B）；
  变长（如 int → true）会改变文档总长/末尾偏移，直接回退整文档重写；
- 新字段、`$` 整文档替换、跨 chunk 边界 → 回退整文档重写；
- slab 文档的单元格在块容量内时只重写 block bytes，DocRef 版本 +1。

### 7.3 chunk 页（PageType=7，规划）

```text
PageHeader(36B)
u64 docID | u32 chunkOffset | u32 usedLen | u64 nextPage
payload: 8132B 可用（8192-36-8-4-4-8）
```

链尾 next = `^0`。每页 CRC 由 PageHeader.Checksum 校验；文档级 CRC 与总长写在首 chunk 头（或 DocRef）。

### 7.3.1 压缩块（PageType=8）

整文档 payload 用 `compress/flate`（BestSpeed）压缩；压缩后长度 ≤ 原文 90% 才启用。压缩流按页切块，每页头与原始 chunk 相同（24B），`usedLen` 是压缩字节数：

- 读取：按链拼接所有压缩页 → 一次性解压 → 校验 `totalLen`/CRC；
- 原地补丁：遇到压缩链直接回退整文档重写（页内偏移不再对应 payload 偏移）；
- 释放/链遍历只看页头，不解压（`readJSONChunkMeta`）；
- 同一文档的块类型一致：整条链要么全 7、要么全 8。

### 7.3.1.1 共享 slab 页（PageType=9）

小文档不再独占一页：一页按固定 block 切成多块，多篇文档共享同一页。

```text
PageHeader(36B)
"JSLB" | bucket u32 | used u32 | prev u64 | next u64 | pad 4B   (32B)
blocks: u64 docID(0=free) | u32 len | payload，每块大小 = bucket
slot 数 = (pageSize - 36 - 32) / bucket
```

- 桶序列由 JSON 页大小**动态生成**：`pageSize/2` 起不断折半，直到 <64B，再补上 64B；
  例如 1536B 页 → `64/96/192/384/768`。选能放下 encodedLen 的**最小桶**（块容量 = bucket-12）；
- 每页只服务一种桶；同集合同桶的“未满页”用 prev/next 串成链表，链表头存在集合目录
  `JSC1 v4`（bucket → head）。页满时摘链，块被释放时重新挂到表头；页空时整页归还 NFR1；
- 页内空闲状态由 block 头 `docID=0` 表示（等价于页内空闲位图），`used` 计数用于判满；
  释放时清零 block 头，扫描第一个 `docID=0` 的 slot 复用。
- 文档块的尾部（`bucket - 12 - encodedLen`）就是这篇文档专属的增长余量：桶内 patch 不搬页；
- 超过最大桶容量的文档继续走 chunk 链；会触发压缩的文档也走 chunk 链（压缩块不能原地补丁）。

### 7.3.2 空间回收

删除文档时，chunk 链页与路径索引树的空页立即进入空闲位图（NFR1），位图随每次
flushHeader 持久化；重开数据库后空闲页表恢复，新文档优先复用这些页。单纯删除
**不会**改变文件大小（逻辑释放）。

`Compact`（CLI `vacuum` 会对 JSON 集合调用；Close 在删除数 ≥64 时自动触发）会
重建文档树/索引树，并把**文件尾部的连续空闲页 truncate 掉**，因此批量删除后
磁盘空间可以真正归还；文件中间的空洞仍只回收为可复用页，不做整体重写。
截断顺序是“先落盘新 header/位图，再 truncate”：崩在两者之间只会留下一个
偏大的旧文件，不会损坏数据。

### 7.4 DocRef（B+ 树 id → 文档）

B+ 树 leaf 的 u64 列表承载 3 个 u64（chunk 文档与 slab 文档共用同一格式）：

```text
[ chunkRootPage, versionAndSlot, (totalLen << 32) | crc32 | slabFlag<<56 ]
```

- `slabFlag`（bit 56）= 0：`chunkRootPage` 是 chunk 链首，`versionAndSlot` 就是 version；
- `slabFlag` = 1：`chunkRootPage` 是 slab 页，slot = `versionAndSlot >> 48`，
  version = `versionAndSlot & (2^48-1)`；
- `totalLen` 占 bit 32..55（单文档上限 16MB），crc32 占 bit 0..31；
- `version` 单调递增，用于 `UPDATE ... WHERE id=? AND version=?` 的乐观并发。

### 7.5 路径索引键（建议）

键为可排序字节串：`1B 类型标签 | 规范化值字节 | u64 docID 大端`；整数按 `uint64(x) ^ 1<<63` 变换、浮点按 IEEE 可排序变换，保证 B+ 树字节序与数值序一致。数组路径（`$.a[*]`）为同一文档写多条；缺失路径不写条目。

### 7.6 实现状态

| 项 | 状态 |
| :-- | :-- |
| 7.1 节点 tag、7.2 对象/数组布局 | ✅ v1 已实现（紧凑编码） |
| 7.3 chunk 页（PageType=7） | ✅ 已实现，容量按页大小计算 |
| 7.3.1.1 共享 slab 页（PageType=9） | ✅ 已实现：动态桶、桶内原地 patch、空页回收、VACUUM 重建 |
| 7.4 DocRef（3×u64） | ✅ 已实现 |
| 集合目录 `JSC1` | ✅ v4：名字/原型/NextDocID/DocRoot/索引（含 UNIQUE）/slab bucket heads，兼容 v1-v3 |
| 编码 v2（32B 标量槽、STRING 余量） | ✅ 只读兼容 |
| 编码 v3（紧凑标量、STRING 余量、同长标量原地 patch） | ✅ 当前写入版本（v1/v2 可读） |
| 文档压缩（整文档 flate，PageType=8） | ✅ 已实现（压缩后不做原地补丁） |
| 7.5 路径索引键 | ⏳ 设计，未实现 |

### 7.7 与 NEMO 的边界

页容器、页缓存、WAL 页图、空闲页 bitmap、B+ 树页格式共享；文档记录、共享 slab 页/chunk 链、DocRef、catalog、路径索引维护、无 MVCC 的事务模型全部独立。详见 [JSON 引擎设计](json-engine.md) §3.5。

## 8. 版本与兼容

- state 负载当前 **v12**（v12 起枚举 case 带稳定 ID，行里的枚举值只存 ID）；NEMO 读取端要求版本精确匹配，旧库按重建处理。
- JSON 引擎格式尚未冻结（v1/v2 已实现，仍可能随版本改动）。
- 项目 0.x：不承诺磁盘格式兼容；升级以 `dump --ddl` + 重灌为路径。

## 9. FIFO 引擎（main.mq）

- 页大小默认 **1024B**（连接串 `FifoPageSize`，文件 header 记录）；与 NEMO/JSON 文件互相独立；
- 页头/页校验/WAL 页图格式复用通用 paged file；WAL 前缀 `F`；
- ready 树按 `seq`（u64 BE）键，值为 `[DocRef, retry, msgID]`；inflight/failed 树按 `msgID` 键；行 payload 头部含入队时间戳与 msgID；
- 行 payload 复用 chunk 页：PageType 7 原始 / 8 flate 压缩，按 1KB 页切块；
- 目录链 magic `FSC1` v3：队列名、列定义、ready/inflight/failed 树根、NextSeq/Count/Capacity/Delay/Lease/Retry/FailAction、NextMsgID/NextClaimToken，挂在 header.MetadataRootPage；
- 崩溃恢复：`F*.wal` 未提交页图 undo、已提交页图 redo，恢复后清段；
- 出队 `FIFO POP` 在一个提交内完成“取最小 seq → 读行 → 删键 → 释放 chunk → 目录更新”。


## 11. master.ms（MST1 v3）

- 32B header：`MST1`、version 3、created、payloadLen、payload/header CRC；
- payload：globals / spaces（含 id）/ schemas / log_archives / 两个 id 计数器 /
  tables / types / sequences / functions（含 category/builtin）；v2 及更早不兼容，按重建处理；
- `wal/M00000001.wal` 追加完整 MST1 快照（`MWAL1` + len/CRC），
  checkpoint 到 `master.ms` 后删除；
- 详见 `docs/master.md`。

> 多 space/多引擎路由的架构见 [space-architecture.md](space-architecture.md)。
