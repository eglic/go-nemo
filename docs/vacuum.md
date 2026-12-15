# VACUUM 设计记录

状态：已实现（NEMO/JSON/FIFO 统一入口、在线/离线入口、按引擎阀门、JSON/FIFO 完整重建）。

## 两种入口，同一能力

| 入口 | 形式 | 锁 |
| :-- | :-- | :-- |
| 在线 | SQL `VACUUM`（连接内） | 引擎内部读写锁，阻塞该引擎读者 |
| 离线 | `nss-nemo vacuum <db>` | 进程级独占文件锁 |

两者调用同一个 `DB.Vacuum(ctx, opts)`，能力由 `opts` 决定，不各写一套：

- `Full=false`：回收空闲页、截断文件尾部（快，不移动存活页）；
- `Full=true`：重建并整理中间空洞（临时文件 + fsync + rename，慢，需要约 1 倍临时磁盘）。

在线也可以做 `Full`，只是持锁时间更长；这不是能力限制。

## 能力包

`engine/vacuum` 只定义契约，不 import engine（代码在 `engine/vacuum/vacuum.go`）：

```go
type Engine string
const (
    Nemo Engine = "nemo"
    JSON Engine = "json"
)

type Options struct {
    Engines []Engine // 空=全部；一次只整理一种引擎时只填一个
    Full    bool
    Online  bool
}

type Stats struct {
    Engine     Engine
    BeforeSize int64
    AfterSize  int64
    Duration   time.Duration
}

type Target interface {
    Engine() Engine
    Vacuum(ctx context.Context, opt Options) (Stats, error)
}
```

`engine` 提供 NEMO/JSON 适配器，`DB.Vacuum` 负责选择目标、加锁与汇总；SQL 与 CLI
只做语法/参数解析。

## SQL 形态

```sql
VACUUM;                -- 全部引擎，快速回收
VACUUM JSON;           -- 只整理 JSON，NEMO 不受影响
VACUUM FULL JSON;      -- JSON 重建并整理中间空洞
VACUUM FULL NEMO;
```

CLI：

```bash
nemo vacuum <db>                  # 全部引擎，快速
nemo vacuum <db> --engine json    # 只 JSON
nemo vacuum <db> --engine json --full
```

语义要点：

- 选一个引擎时，其它引擎不加锁、不触碰；
- `FULL` 的在线/离线结果应一致（文件大小、数据内容）；
- VACUUM 不参与显式事务，事务内调用应拒绝；
- 只读库拒绝。

## 已实现的能力

| 引擎 | 在线 SQL | 离线 CLI | 快速（Full=false） | 完整（Full=true） |
| :-- | :-- | :-- | :-- | :-- |
| NEMO | ✅ | ✅ | 全表重写 | 同左 |
| JSON | ✅ | ✅ | Compact + 截尾 | 临时文件重建 + rename |
| FIFO | ❌（报错） | ✅ | 尾部截断 | 临时文件重建 + rename |

`DB.Vacuum` 默认引擎：在线 = NEMO + JSON；离线 = NEMO + JSON + FIFO。
选一个引擎时其它引擎不加锁、不触碰；只读库拒绝，显式事务内拒绝。

## JSON 完整重建

1. 取 JSON 引擎写锁，确认无读者；
2. 用原页大小创建 `main.jb.vacuum`，复制 DatabaseID/创建时间/Flags/ContentVersion，
   重新写所有存活文档 chunk、文档树、路径索引（`btreeBuild`）、JSC1 目录、空闲位图；
3. fsync 新文件，确认 J WAL 为空；
4. 关闭旧文件，`rename(tmp, main.jb)`；
5. 重新打开、重载目录与空闲位图。

崩溃安全：旧文件在 rename 前不动；rename 原子；保留 `.vacuum` 临时文件不致命。
WAL 必须在 rename 前清空，否则旧页图会重放到新文件。实现还会保留
DatabaseID/创建时间/ContentVersion/CommitTS/PublishTS/CheckpointLSN，只重写目录与树根。

## 当前实现边界

- JSON 快速模式仍是树重建 + 尾页截断；`FULL` 才搬移存活文档；
- FIFO 快速模式只截尾；`FULL` 重建 ready/inflight/failed 三棵树并保留 token/lease/retry；
- NEMO `VACUUM` 是全表重写 + 尾页回收；
- KV 暂未定义 VACUUM（KV 设计待定）。

## 与 schema 拆文件的关系

- schema 文件化后，VACUUM 可只重建该文件；
- 共享 WAL 保留跨 schema 事务原子性，但 recovery/checkpoint 仍是全库级；
- 每 schema 独立 WAL 能隔离故障，但跨 schema 事务需要 2PC 或禁止；
- 元数据归属（NST1/NCAT1 在 main 还是每 schema 自带）是拆文件的前置决策。
