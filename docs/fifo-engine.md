# FIFO 引擎

状态：MVP 已实现（存储 + SQL + 只读打开 + 归档 + dump）。FIFO 是独立表引擎，
不和 NEMO 共用文件，也不参与 NEMO 事务。

## 文件与页大小

| 项 | 值 |
| :-- | :-- |
| 数据文件 | `fifo.nm`（与 `data.nm`/`json.nm` 并列） |
| 默认页大小 | **1024B** |
| 页大小配置 | 连接串 `?FifoPageSize=2048` / `OpenOptions.FifoPageSize`，仅首次创建生效 |
| 只读变量 | `@@fifo_page_size` |
| WAL | `wal/F*.wal`（页图 + begin/commit，恢复后清段） |
| 只读打开 | ✅ 只读页文件；F WAL 非空时拒绝并提示先可写恢复 |
| 元数据 | 文件 header `MetadataRootPage` 指向 `FSC1` 目录链 |

`FSC1` 目录（v2）保存每个队列的名称、列定义、B+ 树根、NextSeq、Count、Capacity、DelaySeconds；
v1 旧目录按默认值（10000 条 / 3 秒）读取。

## 容量与延迟

建表时可指定，写入 `FSC1` 元数据：

| 选项 | 默认 | 范围/行为 |
| :-- | :-- | :-- |
| `CAPACITY n` | 10000 条 | 1..1,000,000,000；队列满时 `INSERT` 报 `FIFO queue ... is full`（多行 INSERT 整条拒绝） |
| `DELAY n` | 3 秒 | 0..3600；消息入队后 n 秒才可被 `FIFO PEEK/POP` 看到 |

- `DELAY` 是严格 FIFO：队头未到期时，`FIFO PEEK/POP` 返回空，不会跳过队头取后面的消息；
- `SELECT * FROM q` 是管理视图，**能看到未到期消息**（不消费、不受 delay 限制）；
- 不做 TTL（过期删除属于 KV 的职责）；`FIFO STAT` 返回 `delayed` 计数便于观察阻塞。

## SQL

```sql
CREATE FIFO TABLE jobs (id BIGINT, name VARCHAR(20))
  CAPACITY 10000 DELAY 3;      -- 都可省略，缺省 10000 条 / 3 秒
INSERT INTO jobs (id, name) VALUES (1, 'a'), (2, 'b');

SELECT * FROM jobs;              -- 只读查阅（管理/监控），不消费
SELECT __seq, id FROM jobs;      -- 隐藏列显式可见
FIFO PEEK jobs LIMIT 10;         -- 只读查看
FIFO POP  jobs LIMIT 1;          -- 破坏性出队，返回被取出的行
FIFO STAT jobs;                  -- name/count/next_seq/capacity/delay_seconds/delayed
DROP FIFO TABLE jobs;
```

约束：

- **FIFO POP 是唯一出队路径**，`SELECT` 只读、不消费；
- `UPDATE`/`DELETE` 在 FIFO 表上被拒绝（防误操作）；
- FIFO 表不允许显式事务（`BEGIN` 内操作报错），也**不与 NEMO 交叉事务**；
- `INSERT ... RETURNING` 暂未支持（ACK 阶段补内部列后一起做）；
- **不允许和其它表/引擎 JOIN**（包括多表 FROM、JOIN、CTE/子查询混用、`INSERT ... SELECT` 跨引擎）；FIFO 是独立文件、独立快照；
- 列只支持简单标量类型（BOOLEAN/整数/浮点/NUMERIC/TEXT/CHAR/VARCHAR/BYTEA/日期时间），
  不接受主键/UNIQUE/AUTOINCREMENT 等表约束；
- 队列名属于 main schema。

## 存储与并发

- 每行按 `seq`（单调递增）作为 B+ 树键，值是指向行 payload 的 DocRef；
- 行 payload 复用 chunk 页（PageType 7 原始 / 8 flate 压缩）与 state 值编码；
- `FIFO POP` 在一个提交里选出最小 N 个 seq、读取行、删键、释放 chunk、更新目录；
- 崩溃恢复：`F*.wal` 页图 undo/redo（未提交回滚、已提交重放），恢复后清段；
- 删除/出队释放的页进入空闲位图并可复用；FIFO 还没有 Compact/VACUUM 命令；
- 并发消费者由引擎写锁串行化，不会重复取同一行。

## 已知限制（后续）

- 无 ack/可见性超时/失败重试（pop 即删除，应用崩溃可能丢正在处理的消息）；
- 无 FIFO 的 VACUUM/压缩；
- 无队列容量/背压、无 delay/TTL。

## 归档与导出

- `archive` 成员已加入 `fifo.nm`（格式版本 4）；只搬 FIFO 时复制 `fifo.nm` + `wal/F*.wal`，目标目录仍需一个可打开的 `data.nm`；
- `dump --ddl` 输出 `CREATE FIFO TABLE ... CAPACITY n DELAY n`；
- `dump --data --table <队列>` 输出按 seq 顺序的 `INSERT INTO ... (列...) VALUES ...`，可 `-f` 回灌；
- 只读 Web（`--readonly`）可以列队列并只读浏览表页。

## 只读模式

`OpenOptions{ReadOnly:true}` 下以只读页文件打开 `fifo.nm`，不建 WAL、不写页；
若 `F*.wal` 仍有未完成提交，会拒绝并提示先用可写模式打开一次完成恢复。
`FIFO POP`/INSERT 在只读句柄上返回错误。

## 引擎隔离

FIFO 与 NEMO/JSON 没有共享事务或快照，因此：

- `SELECT * FROM fifo_q, nemo_t`、`JOIN`、CTE/子查询混用 → 报错；
- `INSERT INTO nemo_t SELECT ... FROM fifo_q` 或反向 → 报错；
- 显式 `BEGIN` 中读/写 FIFO → 报错（autocommit 单表读写可以）。

这是语义约束，不是临时限制：FIFO 的队列位置与消费顺序无法与 NEMO 的 MVCC 快照对齐。

## 离线 VACUUM（规划）

FIFO 是当前碎片最少的引擎：

- 只有“队尾追加 / 队头出队”，没有 UPDATE、没有随机写；
- 行按 seq 顺序存；出队释放整行 chunk；B+ 树只在右端插入、左端删除；
- 行本身仍至少占一个 1KB 页，小消息有页内尾部浪费；出队后页进空闲位图，新入队优先复用；
- 队列长期净消费后，文件尾部会残留连续空闲页；反复入队/出队可能留下中间空洞。

因此 FIFO 的 VACUUM 收益主要是“尾部空闲页截断 + 树重建”，不是像 JSON 那样大量搬运存活文档。
约束：**只支持离线 VACUUM**，在线 SQL `VACUUM FIFO` 明确拒绝。

建议实现（离线 `nss-nemo vacuum <db> --engine fifo`）：

1. 独占锁打开库，确认 fifo.nm 存在；
2. 创建 `fifo.nm.vacuum`（同页大小），按队列、按 seq 顺序重写所有存活行；
3. 重建 B+ 树与 FSC1 目录，fsync；
4. 关闭旧文件，`rename` 替换；重开引擎/重载目录；
5. 失败时保留旧 fifo.nm，临时文件下次清理。

是否需要先做基准（出队/入队 100 万次后的文件大小 vs 存活行大小）再决定是否实现，可按实际队列形态定。
