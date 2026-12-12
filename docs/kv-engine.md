# KV 引擎设计（0.4.1 原型）

> **注意：本文件描述 0.4.1 的 `kv.nm` 字符串 AOF，已被判定为错误方向，不是 0.5 目标。**
> 0.5 的 KV 是表化缓存：`<db>/main.kv`、`CREATE KV TABLE`、隐藏 `__key/__val/__ttl`，
> 允许 `DICT/TEXT`、不允许 JSON。见主仓 `NSS-LIB.md` §4.1.1。本文件只保留为历史/迁移参考，
> 不要按它继续扩展 hash/list。

状态：0.4.1 原型已实现（AOF / 回放 / TTL / Compact / SQL 函数与 SCAN/STAT/COMPACT）。

## 文件布局

```text
kv.nm
├── header (32B)
└── frame... (追加，每条 set/del 一帧)
```

### Header（32B，小端）

| 偏移 | 大小 | 字段 |
| :-- | :-- | :-- |
| 0 | 4 | magic `KVD1` |
| 4 | 2 | format version = 1 |
| 6 | 2 | flags（保留，0） |
| 8 | 8 | created_at（UnixNano） |
| 16 | 8 | reserved（0） |
| 24 | 4 | header CRC32C（覆盖 0..23） |
| 28 | 4 | reserved（0） |

### Frame（24B 头 + key + value）

| 偏移 | 大小 | 字段 |
| :-- | :-- | :-- |
| 0 | 1 | op：1=SET，2=DEL |
| 1 | 1 | flags（保留，0） |
| 2 | 2 | reserved（0） |
| 4 | 4 | keyLen |
| 8 | 4 | valLen（DEL 为 0） |
| 12 | 8 | expireAt（UnixNano，0=不过期） |
| 20 | 4 | frame CRC32C（覆盖 0..19 + key + value） |
| 24 | keyLen | key |
| 24+keyLen | valLen | value |

约束：

- key：1..1024 字节，UTF-8 字符串；
- value：0..16 MiB，二进制安全；SQL 文本按 UTF-8 显示；
- frame 总长 = 24 + keyLen + valLen；
- 未知 op / 长度越界 / CRC 不符视为损坏帧。

## 恢复与持久化

- 写入：追加 frame(s) → `fsync` 后才返回成功（组提交可多条帧一次 fsync）；
- 打开：校验 header；从第一个 frame 顺序回放；
  - 遇到**尾部**不完整/CRC 错/长度越界：truncate 到最后一个完整帧（崩溃尾巴）；
  - 中间损坏：报错拒绝打开，不静默跳过；
- 回放时跳过已过期条目（`expireAt != 0 && expireAt <= now`）；
- 没有单独 WAL：AOF 就是持久化日志；每个提交一次 fsync；
- Compaction：新建 `kv.nm.compact`，写 header + 当前所有存活条目的 SET 帧（保留 expireAt），fsync，关闭旧文件，`rename` 替换；失败保留旧文件。

## 内存索引

- `map[string]kvEntry{value []byte, expireAt int64}`；
- 点查 O(1)；
- prefix scan：取出 key 列表、排序、过滤、LIMIT；MVP 不做 B-tree 索引，后续可替换但不改文件格式；
- 过期：懒删除（get/scan 时跳过；统计/compaction 忽略）；没有后台 TTL goroutine。

## Go API

```go
type KVEntry struct {
    Key      string
    Value    []byte
    ExpireAt int64 // UnixNano, 0 = never
}

Set(key string, value []byte, ttlSeconds int64) error
Get(key string) (KVEntry, bool)
Delete(key string) bool
Exists(key string) bool
TTL(key string) int64 // 剩余秒；-1 无过期；-2 不存在/已过期（沿用常见约定）
Scan(prefix string, limit int) ([]KVEntry, error)
Stats() (KVStats, error)
Compact() error
```

## SQL 表面（拟）

读写都以函数暴露，避免 KV 混入表/事务语义：

```sql
SELECT kv_set('user:1', '{"name":"a"}');        -- 1
SELECT kv_set('token:x', 'abc', 60);            -- 带 TTL 秒
SELECT kv_get('user:1');                        -- TEXT/NULL
SELECT kv_del('user:1');                        -- 0/1
SELECT kv_exists('user:1');                     -- BOOLEAN
SELECT kv_ttl('token:x');                       -- 剩余秒 / -1 / NULL
SELECT kv_incr('counter', 1);                   -- 新值（整数）
```

扫描/管理用语句（不返回表，避免虚表设计）：

```sql
KV SCAN 'user:' LIMIT 100;   -- key | value | expire_at（省略 LIMIT 返回全部）
KV STAT;                     -- keys/bytes/expired?
KV COMPACT;                  -- 离线/显式整理（AOF 重写）
```

约束：

- KV 不参与 NEMO/JSON/FIFO 事务；显式事务内调用 KV 函数报错；
- 不提供 KV 与其它引擎的 JOIN/子查询混用；
- `kv_set` 在 SELECT 中直接提交（autocommit），失败不回滚查询；
- 无 TTL 后台清理；`kv_ttl` 在读取时计算；缺失返回 NULL、无过期返回 -1；
- 无跨库复制；archive 只带 `kv.nm`。

## 与旧计划的关系

原先规划的 `K*.wal` 不再需要：AOF 自带持久化/恢复，`kv.nm` 即日志+数据。
页大小配置不适用于 KV（无页），因此没有 `@@kv_page_size`；后续若要分块，
必须升 format version，不改变 v1 的 AOF 语义。

## 测试计划

- header/frame round-trip、CRC、边界长度；
- SET/GET/DEL、TTL 过期、incr；
- 崩溃尾巴：截断帧、CRC 错尾部被丢弃；
- 中间损坏拒绝打开；
- compaction 后文件只剩存活条目，重开可读；
- SQL 函数、显式事务拒绝；
- archive/extract、info、Web/CLI 展示。
