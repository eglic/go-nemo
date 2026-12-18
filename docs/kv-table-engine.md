# KV 表引擎（main.kv，第一版）

状态：引擎核心已落地；SQL 层（`CREATE KV TABLE` / DML / `__key/__val/__ttl`）尚未接。

## 边界

- KV 表引擎与 NEMO 页面引擎完全独立；
- 文件 `<db>/main.kv`，一个文件可放多张 KV 表；
- 0.4.1 的 `kv.nm` 是历史原型，不兼容、不读取；
- 每语句 autocommit；没有跨语句事务；
- 每次写立即 append；`KV_FSYNC_GATE` 默认 8，每 8 次写做一次 `fsync`（B 语义：返回成功不保证已落盘，崩溃可能丢最近一批）；
- `SET @@kv_fsync_gate = N` 可在线调整，N >= 1；
- `KV_GARBAGE_PERCENT` 默认 50，通过 `nemo.cnf` 的 `kv_garbage_percent` 配置，只读，不允许在线修改；
- Compaction 已按垃圾比例触发；IN MEMORY 暂缓。

## 文件格式

### Header（32B）

| 偏移 | 大小 | 字段 |
| :-- | :-- | :-- |
| 0 | 4 | magic `KVT1` |
| 4 | 2 | version = 1 |
| 8 | 8 | created_at（UnixNano） |
| 24 | 4 | header CRC32C（0..23） |

### Frame（40B 头 + key + value）

| 偏移 | 大小 | 字段 |
| :-- | :-- | :-- |
| 0 | 1 | op：1=PUT，2=DEL，3=DELPREFIX，4=TRUNCATE |
| 1 | 1 | flags（0） |
| 8 | 8 | tableID |
| 16 | 4 | keyLen |
| 20 | 4 | valLen |
| 24 | 8 | expireAt（UnixNano，0=不过期） |
| 32 | 4 | frame CRC32C（0..31 + key + value） |
| 40 | keyLen | key / prefix |
| 40+keyLen | valLen | row payload |

- key 1..1024；row/value 最大 16MiB；
- `DELPREFIX` 的 key 字段是前缀；
- `TRUNCATE` 的 key/value 为空。

## 行编码

按表列顺序：

```text
for each column:
    uint32 length   (0xFFFFFFFF = NULL)
    bytes  payload  (serializeValue)
```

读取时用表定义的类型 `deserializeValue`；DICT/BYTEA/TEXT 都走同一路径。

## 内存索引

- 启动回放建立 `tableID → key → {offset, length, expireAt}`；
- 行 payload 不常驻，`Get/Scan` 用 `ReadAt` 按需读取，依赖 OS page cache；
- 过期行读时过滤；`TRUNCATE`/`DELPREFIX` 回放清索引；
- 文件尾部不完整帧可截断；中间损坏拒绝打开。

## Go API

```go
type KVTableDef struct {
    ID      uint64
    Schema  string
    Name    string
    Columns []Column
}

type KVRow struct {
    Key      string
    Values   Row
    ExpireAt int64 // UnixNano
}

store, _ := db.KVTableStore()
store.Register(def)
store.Put(def, key, values, expireAt)
store.Get(def, key)
store.Delete(def, key)
store.DeletePrefix(def, prefix)
store.Truncate(def)
store.Scan(def, prefix, limit)
store.TTL(def, key)
```

## 类型

- NEMO 标量类型（不含 ENUM；枚举类型仅用于 NEMO 表）；
- 额外允许 `TEXT`、`BYTEA`（BLOB 别名）、`DICT`；
- 禁止 `JSON/JSONB`、`ARRAY`、`RANGE`；
- 不允许列名 `__key`/`__val`/`__ttl`（隐藏列）；
- 目前列 `Nullable=false` 时拒绝 NULL。

## 文件收敛

- 统计 `fileBytes/liveBytes/garbageBytes`；
- 自动 Compaction：垃圾占比 >= `KV_GARBAGE_PERCENT`（默认 50%）且文件 >= 1MiB；
- 不设 `max_kv_bytes`；`TRUNCATE`/`DROP` 立即回收；
- 显式 `Compact()` 可随时整理；
- 文件上界约 `2 × liveBytes + 1MiB`。

## 读取路径

```text
Get:
  lock
  → table index 查 offset
  → 8MiB raw-row cache 命中？ 
      是：直接 decode
      否：ReadAt 读 payload → 写入 cache → decode
  → 返回 Row
```

- cache 是 page cache，不是 IN MEMORY；只缓存最近使用的行；
- 大表超过 8MiB 时按 LRU 淘汰；
- 缓存命中率可从 `Stats().CacheHits/CacheMisses/CacheBytes` 观察。

## 未做

- `CREATE KV TABLE` 解析与 master 表注册；
- SQL 投影/更新 `__key/__val/__ttl`；
- DICT 路径更新；
- IN MEMORY、可配置 fsync 批次。
