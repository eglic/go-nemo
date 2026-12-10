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

`FSC1` 目录保存每个队列的名称、列定义、B+ 树根、NextSeq、Count。

## SQL

```sql
CREATE FIFO TABLE jobs (id BIGINT, name VARCHAR(20));   -- main schema
INSERT INTO jobs (id, name) VALUES (1, 'a'), (2, 'b');

SELECT * FROM jobs;              -- 只读查阅（管理/监控），不消费
SELECT __seq, id FROM jobs;      -- 隐藏列显式可见
FIFO PEEK jobs LIMIT 10;         -- 只读查看
FIFO POP  jobs LIMIT 1;          -- 破坏性出队，返回被取出的行
FIFO STAT jobs;                  -- name/count/next_seq
DROP FIFO TABLE jobs;
```

约束：

- **FIFO POP 是唯一出队路径**，`SELECT` 只读、不消费；
- `UPDATE`/`DELETE` 在 FIFO 表上被拒绝（防误操作）；
- FIFO 表不允许显式事务（`BEGIN` 内操作报错），也**不与 NEMO 交叉事务**；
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
- 无跨引擎 JOIN 的一致性保证（FIFO 读取不与 NEMO 快照同步）；
- 无队列容量/背压、无 delay/TTL。

## 归档与导出

- `archive` 成员已加入 `fifo.nm`（格式版本 4）；只搬 FIFO 时复制 `fifo.nm` + `wal/F*.wal`，目标目录仍需一个可打开的 `data.nm`；
- `dump --ddl` 输出 `CREATE FIFO TABLE ...`；
- `dump --data --table <队列>` 输出按 seq 顺序的 `INSERT INTO ... (列...) VALUES ...`，可 `-f` 回灌；
- 只读 Web（`--readonly`）可以列队列并只读浏览表页。

## 只读模式

`OpenOptions{ReadOnly:true}` 下以只读页文件打开 `fifo.nm`，不建 WAL、不写页；
若 `F*.wal` 仍有未完成提交，会拒绝并提示先用可写模式打开一次完成恢复。
`FIFO POP`/INSERT 在只读句柄上返回错误。
