# FIFO 引擎

状态：MVP 已实现（存储 + SQL + ACK/租约/失败视图 + 只读打开 + 归档 + dump）。FIFO 是独立表引擎，
不和 NEMO 共用文件，也不参与 NEMO 事务。

## 文件与页大小

| 项 | 值 |
| :-- | :-- |
| 数据文件 | `main.mq`（与 `main.nm`/`main.jb` 并列） |
| 默认页大小 | **1024B** |
| 页大小配置 | 连接串 `?FifoPageSize=2048` / `OpenOptions.FifoPageSize`，仅首次创建生效 |
| 只读变量 | `@@fifo_page_size` |
| WAL | `wal/F*.wal`（页图 + begin/commit，恢复后清段） |
| 只读打开 | ✅ 只读页文件；F WAL 非空时拒绝并提示先可写恢复 |
| 元数据 | 文件 header `MetadataRootPage` 指向 `FSC1` 目录链 |

`FSC1` 目录（v3）保存每个队列的名称、列定义、ready/inflight/failed 三棵树根、
NextSeq/Count/Capacity/DelaySeconds/LeaseSeconds/Retry/FailAction、NextMsgID、NextClaimToken。
v1/v2 旧目录按默认值读取（旧行格式没有 `__msg_id`，不保证能读）。

## 容量与延迟

建表时可指定，写入 `FSC1` 元数据：

| 选项 | 默认 | 范围/行为 |
| :-- | :-- | :-- |
| `CAPACITY n` | 10000 条 | 1..1,000,000,000；ready+inflight 满时 `INSERT` 报 `FIFO queue ... is full`（多行 INSERT 整条拒绝） |
| `DELAY n` | 3 秒 | 0..3600；消息入队后 n 秒才可被 `FIFO PEEK/POP/CLAIM` 看到 |
| `LEASE n` | 30 秒 | 1..3600；`FIFO CLAIM` 的默认租约，可在 CLAIM 时 `TIMEOUT` 覆盖 |
| `RETRY n` | 3 | 0..1,000,000；失败重入队次数上限，用尽后进失败视图 |
| `FAIL_ACTION act` | REQUEUE | `REQUEUE` / `DROP` / `FAILED`；超时或默认为失败时使用 |

- `DELAY` 是严格 FIFO：队头未到期时，`FIFO PEEK/POP` 返回空，不会跳过队头取后面的消息；
- `SELECT * FROM q` 是管理视图，**能看到未到期消息**（不消费、不受 delay 限制）；
- 不做 TTL（过期删除属于 KV 的职责）；`FIFO STAT` 返回 `delayed` 计数便于观察阻塞。

## SQL

```sql
CREATE FIFO TABLE jobs (id BIGINT, name VARCHAR(20))
  CAPACITY 10000 DELAY 3 LEASE 30 RETRY 3 FAIL_ACTION REQUEUE;
INSERT INTO jobs (id, name) VALUES (1, 'a'), (2, 'b');

SELECT * FROM jobs;              -- 只读查阅（管理/监控），不消费
SELECT __seq, id FROM jobs;      -- 隐藏列显式可见
FIFO PEEK  jobs LIMIT 10;        -- 只读查看（到期消息）
FIFO POP   jobs LIMIT 1;         -- at-most-once：取出即删除
FIFO CLAIM jobs LIMIT 1;         -- at-least-once：进入 inflight，返回 token/lease
FIFO ACK   jobs __msg_id = 1 TOKEN 1;
FIFO FAIL  jobs __msg_id = 2 TOKEN 2 [DROP|FAILED|REQUEUE];
FIFO FAILED jobs [LIMIT n];       -- 长期失败视图
FIFO FAILED DROP jobs __msg_id = 3;
FIFO RETRY jobs __msg_id = 3;     -- 失败消息放回队尾，retry 重置 0
FIFO STAT  jobs;                  -- count/next_seq/capacity/delay/delayed/inflight/failed/lease/retry/fail_action
DROP FIFO TABLE jobs;
```

约束：

- `FIFO POP` 是 at-most-once 快捷路径（取出即删除）；可靠消费用 `FIFO CLAIM` + `ACK/FAIL`；
- `FIFO ACK/FAIL` 必须带 `__msg_id` 和本次 `TOKEN`；token 过期/不匹配会被拒绝；
- `SELECT` 只读、只显示 ready 消息；inflight/failed 分别通过 CLAIM 结果与 `FIFO FAILED` 查看；
- `UPDATE`/`DELETE` 在 FIFO 表上被拒绝（防误操作）；
- FIFO 表不允许显式事务（`BEGIN` 内操作报错），也**不与 NEMO 交叉事务**；
- `INSERT ... RETURNING __msg_id, __seq` 已支持；
- **不允许和其它表/引擎 JOIN**（包括多表 FROM、JOIN、CTE/子查询混用、`INSERT ... SELECT` 跨引擎）；FIFO 是独立文件、独立快照；
- 列只支持简单标量类型（BOOLEAN/整数/浮点/NUMERIC/TEXT/CHAR/VARCHAR/BYTEA/日期时间），
  不接受主键/UNIQUE/AUTOINCREMENT 等表约束；
- 队列名属于 main schema。

## ACK、租约与失败视图

隐藏列：

```text
__msg_id       消息稳定 ID（重试不变）
__seq          ready 队列位置（重试换新值）
__retry        已失败次数
__claim_token  CLAIM 返回的租约凭证
__lease_until  CLAIM 租约到期（UnixNano）
```

状态机：

```text
ready --CLAIM--> inflight --ACK--> 删除
                    ├--FAIL(DROP)--> 删除
                    ├--FAIL/超时(retry<RETRY)--> ready 队尾（retry++）
                    └--FAIL/超时(retry>=RETRY 或 FAILED)--> failed
failed --RETRY--> ready 队尾（retry=0）
failed --FAILED DROP--> 删除
```

- 租约超时在 `FIFO CLAIM` 时惰性清扫；`FIFO STAT` 只读不触发清扫；
- 多消费者：`CLAIM` 把消息移出 ready，inflight 不阻塞后续 ready（窗口消费）；`CLAIM LIMIT 1` 是单条严格顺序；
- 失败视图不占 CAPACITY；失败消息保留原 payload，直到 `FIFO FAILED DROP` 或 `FIFO RETRY`。

## 存储与并发

- ready 树键 `seq`，值 `[DocRef, retry, msgID]`；
- inflight 树键 `msgID`，值 `[DocRef, token, leaseUntil, retry]`；
- failed 树键 `msgID`，值 `[DocRef, retry, failedAt]`；
- 行 payload 复用 chunk 页（PageType 7 原始 / 8 flate 压缩）与 state 值编码；
- `FIFO POP` 单提交取 ready 并删除；`CLAIM` 单提交搬 ready→inflight；
  崩溃恢复：`F*.wal` 页图 undo/redo（未提交回滚、已提交重放），恢复后清段；
- 删除/出队释放的页进入空闲位图并可复用；FIFO 还没有 Compact/VACUUM 命令；
- 并发消费者由引擎写锁串行化，不会重复取同一行。

## 已知限制（后续）

- 无 TTL（归 KV）；DELAY 与 LEASE 是两套计时器；
- 无 FIFO 的在线/离线 VACUUM/压缩；
- 无自动后台清扫，租约过期要等下一次 CLAIM；
- 容量满直接报错，不做阻塞式背压。

## 归档与导出

- `archive` 成员已加入 `main.mq`（当前格式 v8）；只搬 FIFO 时复制 `main.mq` + `wal/F*.wal`，目标目录仍需一个可打开的 `main.nm`；
- `dump --ddl` 输出 `CREATE FIFO TABLE ... CAPACITY n DELAY n LEASE n RETRY n FAIL_ACTION ...`；
- `dump --data --table <队列>` 输出按 seq 顺序的 `INSERT INTO ... (列...) VALUES ...`，可 `-f` 回灌；
- 只读 Web（`--readonly`）可以列队列并只读浏览表页。

## 只读模式

`OpenOptions{ReadOnly:true}` 下以只读页文件打开 `main.mq`，不建 WAL、不写页；
若 `F*.wal` 仍有未完成提交，会拒绝并提示先用可写模式打开一次完成恢复。
`FIFO POP`/INSERT 在只读句柄上返回错误。

## 引擎隔离

FIFO 与 NEMO/JSON 没有共享事务或快照，因此：

- `SELECT * FROM fifo_q, nemo_t`、`JOIN`、CTE/子查询混用 → 报错；
- `INSERT INTO nemo_t SELECT ... FROM fifo_q` 或反向 → 报错；
- 显式 `BEGIN` 中读/写 FIFO → 报错（autocommit 单表读写可以）。

这是语义约束，不是临时限制：FIFO 的队列位置与消费顺序无法与 NEMO 的 MVCC 快照对齐。

## 离线 VACUUM（已实现）

用 `NEMO_FIFO_FRAG=1 go test ./engine -run TestFIFOFragmentation -v` 做的碎片基准
（20,000 条小消息，1KB 页）：

| 阶段 | 文件大小 | 总页 | 已用页 | 空闲页 | 尾部连续空闲 |
| :-- | :-- | :-- | :-- | :-- | :-- |
| 入队 20k | 22.85 MB | 22313 | 22312 | 0 | 0 |
| 出队 10k | 22.85 MB | 22313 | 11159 | 11153 | 0 |
| 再入队 10k | 22.85 MB | 22313 | 22312 | 0 | 0 |
| 全部出队 | 22.85 MB | 22313 | **4** | 22308 | **7015** |
| 仅尾部截断 | **15.67 MB** | 15298 | 4 | 15293 | 0 |

结论：

- **稳态**下 FIFO 很省：出队释放的页被后续入队复用，文件不增长；
- **净排空**后大量空闲页分散在文件中间，尾部截断只能回收 22.85MB → 15.67MB（约 31%），
  剩下约 15k 个空闲页仍在文件里；
- 所以 FIFO 的 VACUUM 不能只做尾部截断，值得做**离线完整重建**。

实现（只离线）：

1. 独占锁打开库，确认 `main.mq` 存在；
2. 创建 `main.mq.vacuum`（同页大小）：
   - 按队列、按 seq 顺序重写 ready 行；
   - 保留 inflight/failed 行及其 msgID/token/lease/retry；
   - 重建三棵树与 FSC1 v3 目录；保留 NextMsgID/NextClaimToken；
3. fsync 新文件；清空 `F*.wal`（此时应无未提交组）；
4. 关闭旧文件，`rename` 替换，重新打开并重载目录；
5. 失败保留旧 `main.mq`，临时文件下次清理。

触发：`nss-nemo vacuum <db> --engine fifo [--full=false]`；默认离线 `vacuum <db>` 也会处理 FIFO。
在线 SQL `VACUUM FIFO` 明确拒绝。完整重建会保留 ready/inflight/failed 状态、token/lease/
retry 和 NextMsgID/NextClaimToken；实测排空场景可回到接近存活行所需页数。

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

1. 独占锁打开库，确认 main.mq 存在；
2. 创建 `main.mq.vacuum`（同页大小），按队列、按 seq 顺序重写所有存活行；
3. 重建 B+ 树与 FSC1 目录，fsync；
4. 关闭旧文件，`rename` 替换；重开引擎/重载目录；
5. 失败时保留旧 main.mq，临时文件下次清理。

是否需要先做基准（出队/入队 100 万次后的文件大小 vs 存活行大小）再决定是否实现，可按实际队列形态定。
