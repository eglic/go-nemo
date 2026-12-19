# master.ms 格式（MST1 v4）

状态：已实现二进制 MST1 注册表与 M*.wal；spaces（含 id）、schemas、tables、types、
sequences、functions 与两个 id 计数器都在快照里。v1 与旧 JSON `master.ms` 均不兼容，
打开时报 `master.ms: unsupported version`，按约定删除重建。

## 1. 文件布局

```text
master.ms
├── header (32B)
└── payload
```

### Header（小端）

| 偏移 | 大小 | 字段 |
| :-- | :-- | :-- |
| 0 | 4 | magic `MST1` |
| 4 | 2 | version = 4 |
| 6 | 2 | flags（0） |
| 8 | 8 | created_at（UnixNano） |
| 16 | 4 | payloadLen |
| 20 | 4 | payload CRC32C |
| 24 | 4 | header CRC32C（覆盖 0..23） |
| 28 | 4 | reserved |

### Payload 顺序

```text
globals:
  count u32
  key str, value str
spaces:
  count u32
  id u64, engine str, name str, file str, page_size u32,
  builtin u8, state str, comment str
schemas:
  count u32
  name str
  defaults:
    count u32
    engine str, space str
log_archives:
  count u32
  source str, archive str, space str, file str, cutoff i64
next_object_id u64
next_space_id u64
tables:
  count u32
  object_id u64, schema str, name str, engine str, space str,
  version u64, state str, definition str
  columns:
    count u32
    name str, type u16, length u32, nullable u8
types:
  count u32
  object_id u64, name str, definition str, version u64
sequences:
  count u32
  object_id u64, name str, start_with i64, increment i64,
  min i64, max i64, cycle u8, version u64
functions:
  count u32
  object_id u64, name str, signature str, definition str, version u64,
  category str, builtin u8
```

`str` 是 `u32 len + bytes`。所有 count/长度上限由解码器校验。

space 的 `id`：所有 space 都分配（含内置与自定义、不分引擎），按创建顺序递增、删除后不复用；
默认顺序 NEMO main=1、JSON main=2、FIFO main=3、LOG main=4，自定义从 5 起。
`next_space_id` / `next_object_id` 持久化，加载时 `normalizeCounters` 保证分配器大于任何
已登记 id。space `state`：`empty`（还没表）→ `active`（有表）；外部 SQLite 只出现在
`ExternalSpaces` 里（`state=external`），不落盘。表记录不写 `local_id`，本地 catalog 以 `object_id` 为键（见 space-architecture §3）。
payload 变更按 0.x 约定整库重建，**升 master version**（v1 → v2）。

## 2. 写入与 M*.wal

写入路径：

1. `encodeMaster` 生成完整 MST1 快照；
2. 追加到 `wal/M00000001.wal`，`fsync`；
3. `master.ms.tmp` 写入新快照，`fsync`，`rename` 替换 `master.ms`；
4. 删除 M WAL。

M WAL 记录：

```text
file header: "MWAL1"
record: len u32 | payload CRC32C u32 | MST1 bytes
```

加载：

1. 读 `master.ms`；
2. 若 M WAL 存在，取最后一个完整记录；
3. 优先使用 WAL 快照；
4. 没有 `master.ms` 但有 WAL 时，从 WAL 恢复；
5. 快照与 WAL 都缺失时，新建默认 catalog。

尾部不完整记录会在加载时忽略；完整记录的 CRC 错误直接报错。
这不是逐条操作的 redo/undo log，而是“完整快照追加 + checkpoint”。
DDL 频率低，当前以简单和可恢复为优先。

`master.nm` 不是注册表：它是 32B 的 NEMO checkpoint 记录（见 encoding §3.5），由 checkpoint 写入。

## 3. 类型、序列、函数

master 还登记：

- `types`：枚举定义；
- `sequences`：StartWith/Increment/Min/Max/Cycle（当前值冻结在引擎 state，master 不存）；
- `functions`：name/signature/definition/`category`/`builtin`。全局 Go builtin 在每次写模式打开时
  增量同步进 master（新增插入、分类变化递增 version、删除的 builtin 记录清掉）；分类为
  `type` / `nemo_row` / `json_row` / `fifo_row` / `log_row` / `system`，用户 `CREATE FUNCTION`
  记 `user`，且不能覆盖或删除 builtin。SQL 函数执行暂不实现。

`CREATE TYPE ... AS ENUM`、`CREATE SEQUENCE`、`CREATE FUNCTION ... AS '...'` 会写入
master；同名的重复登记会递增 version。`DROP SEQUENCE`/`DROP FUNCTION`/`DROP TYPE` 会删除记录
（`DROP TYPE` 在被表列引用时拒绝）。自定义函数目前只登记，不参与 SQL 调用。

## 4. 表定义与版本

`MasterTable` 在 DDL 时登记：

- `object_id`：全局稳定 ID；
- `schema/name`：逻辑名；
- `engine/space`：物理归属；
- `definition`：JSON prototype 等引擎定义；
- `columns`：名称、类型、长度、nullable；
- `version`：首次为 1；DDL 变更（含 DROP INDEX、COMMENT）时递增；
- `state`：建表先在 master 登记 `creating`，物理对象落地后翻成 `active`；启动时
  `creating` 有对象则补 `active`、无对象则删除登记，`active` 缺本地对象拒绝打开。

当前接入：

- NEMO `CREATE TABLE` / `DROP TABLE`；
- JSON `CREATE JSON TABLE` / `DROP TABLE`；
- FIFO `CREATE FIFO TABLE` / `DROP FIFO TABLE`；
- LOG `CREATE LOG TABLE` / `DROP LOG TABLE`。

尚未接入：

- 表分区；
- 跨引擎表移动；
- 函数定义的执行（只登记元数据）；
- 序列当前值的迁移（仍在引擎 state 里）。

## 5. 约束与边界

- master.ms 是逻辑权威，但它不存页根/chunk 根；
- 各引擎文件仍保留本地元数据，可自描述；
- master 与引擎物理对象通过 `object_id` 校验（表名与 schema 只在 master）；
- 不做旧 JSON master 迁移；
- archive v8 包含 `master.ms`；
- master 写入失败时保留 WAL，下次打开可重放；
- 当前 master 快照不是页式内存映射引擎，仍然是全量载入内存。
