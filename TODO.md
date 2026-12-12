# nss-nemo TODO

状态：0.4 开发线；不承诺旧库/旧格式迁移，删除重建优先。
已完成：LOG 引擎第一版、master.ms（MST1 + M*.wal）、tablespace/schema DDL、
SQLite 挂载上限、动态归档、Go 宿主函数注入、多 space 架构 Phase 1/2。
不在范围：跨引擎表移动、表分区、KV 引擎（暂缓）、旧库迁移。

## P0 多 space 架构

设计见 [docs/space-architecture.md](docs/space-architecture.md)。

### Phase 1 路由骨架（已完成）
- [x] SpaceRef / TableRef / SpaceManager
- [x] ResolveTable / ResolveQualifiedTable
- [x] 取消 LocalID：路由由 Table.pf 承载，TableRef 只做逻辑视图
- [x] read/write/DDL 路由到所属 space 文件（Table.pf），不逐次 ResolveTable

### Phase 2 NEMO 单 space 拆分（已完成）
- [x] DB.pf 移入 nemoSpace.pf
- [ ] WAL / checkpoint / page cache 继续下沉（0.5 backlog，不阻塞 0.4）

### Phase 3 NEMO 多 space（已完成，VACUUM 与恢复均按 space）
- [x] WAL 页图带 SpaceID（仍只写默认 1）
- [x] CREATE NEMO SPACE 创建空 PagedFile
- [x] SpaceManager.OpenNemoSpace 打开空自定义 space
- [x] DROP NEMO SPACE 关闭句柄后删文件
- [x] space 稳定 ID（master space 记录带 id，所有 space 分配、删除不复用）
- [x] nemoSpace 本地物理 catalog：表根、索引根、free bitmap（NST1 v9，object_id 键）
- [x] CREATE NEMO TABLE ... IN NEMO SPACE
- [x] TableRef -> NemoSpace 路由；去掉 d.nemo.pf 单文件假设
- [x] 页缓存按 PagedFile 隔离，不需要改键（要改的是 WAL 脏页表）
- [x] WAL redo/undo 按 SpaceID 分发（resolver 按 space 取 PagedFile）
- [x] checkpoint 脏页表（analysis DPT）带 SpaceID（payload v2）
- [x] 全局 checkpoint 指针固定 master.nm
- [x] DDL state 机 creating→active 与启动修复
- [x] checkpoint/recovery/VACUUM 遍历所有 NEMO space
- [x] 跨 space NEMO 事务（统一 commit，禁止分 space 提交）
- [x] 跨 space JOIN
- [x] 自定义 space 已有 catalog 时正确加载
- [x] space 删除前的全空检查

### Phase 4 JSON / FIFO 多 space
- [x] 每 space 一个 jsonEngine / fifoEngine 实例
- [x] JSON/FIFO 自定义 space 物理文件物化
- [x] 每 space 独立 catalog/WAL/checkpoint（WAL 在 wal/<engine>-<id>）
- [x] 一个 space 文件承载多个 schema（NEMO/JSON 已验；FIFO 仍限 main schema；NEMO 不同 schema 下同名表仍被旧格式守卫拒绝）
- [x] CREATE JSON/FIFO TABLE ... IN ... SPACE
- [x] 查询/insert/drop 按 TableRef 路由
- [x] DROP SPACE 前关闭引擎实例
- [x] 多 space 并存测试
- [x] JSON/FIFO DDL creating→active 状态机与启动修复

### Phase 5 一致性与工具
- [x] master table 与本地 catalog 的 object_id 校验（local_id 已取消）
- [x] orphan 检测（只告警，不自动删）
- [x] 同名表/space 冲突规则统一（master 唯一键 + 建表校验）
- [x] schema 默认 space 与实际表位置校验（缺省 space 必须存在）
- [x] NEMO schema 默认 space 强制校验
- [x] archive 按 master space 列表收集
- [x] extract 后重建 SpaceManager（按 master 打开）
- [x] Web 空间页：关联表、文件大小、LOG archive 链
- [x] CLI .spaces：表数/字节数
- [x] info：每个 space 的大小/表数

## P1 LOG 引擎
- [x] main.lg AOF + segment 标记
- [x] 隐藏 __timestamp / __seq
- [x] CREATE / INSERT / SELECT / TRUNCATE / DROP
- [x] ROTATE 同文件 + 跨 space 复制 + 重试幂等
- [x] archive 链 + master 记录
- [x] LOG SCAN segment 裁剪
- [x] 简单 SELECT 时间/分页 pushdown
- [x] 复杂 SELECT 维持物化（只做简单时间/分页 pushdown，已定）
- [ ] segment bitmap / 前缀索引（0.5 backlog）
- [x] 50 万 / 100 万行压测（见 performance.md 0.4 验收）
- [x] 大批量 ROTATE 分块（行/字节预算，同文件与跨 space 都分批，可重入）
- [x] 部分复制检测：`check` 命令 + 开库检查/全局变量（repair 工具仍不做）
- [x] DROP LOG TABLE 跨文件清理完整回归
- [x] TRUNCATE LOG 不保留归档（语义写进 sql.md）
- [x] master log archive 与本地 archive 表一致性校验（LogArchiveIssues + info）
- [x] Web/CLI 的 LOG archive 展示（.archives + /spaces 面板；操作未做）

## P1 master.ms
- [x] MST1 v1 二进制
- [x] M*.wal 快照追加 + checkpoint
- [x] globals/spaces/schemas/log_archives/tables
- [x] types/sequences/functions 元数据
- [x] Native builtin 函数登记 master（type/nemo_row/json_row/fifo_row/log_row/system）
- [x] 完整注册表 payload v2：tables/types/sequences/functions + id 计数器持久化
- [x] 表 DDL 自动递增 version
- [x] master.ms 维持完整快照 WAL（已定）
- [x] DROP INDEX / COMMENT 的 version 递增
- [x] DROP TYPE
- [x] 函数执行路线：短期只做 Go builtin（登记 master + 分类）；SQL 函数执行不做
- [x] sequence 当前值留在引擎 state（master 只存结构，已定）
- [x] master 与 space 文件的 DDL 原子性/崩溃测试（DDL hard-kill 3 个时间点）
- [x] docs/master.md 随实现更新

## P1 SQLite 挂载
- [x] AutoMountSQLite 默认 2、最大 12、0 关闭
- [x] 独立内存 schema + external space
- [x] .spaces / info 展示
- [x] Web SQLite 挂载展示（/spaces 的外部只读行）
- [x] 外部写入交给 SQLite3 driver，引擎侧只 REMOUNT 刷新（SQL 写入被拒绝）
- [x] schema 变更后的重新挂载流程（REMOUNT 或重新打开数据库）
- [x] 挂载文件不打包 archive 的部署文档

## P1 SQL 规则
- [x] CREATE/DROP/ALTER/FORMAT [ENGINE] SPACE|TABLESPACE
- [x] CREATE SCHEMA ... INTO ... SPACE
- [x] ALTER SCHEMA ... ATTACH/DETACH ... SPACE
- [x] CREATE [ENGINE] TABLE 默认 main space
- [x] IN [ENGINE] SPACE 的 CREATE TABLE（NEMO/JSON/FIFO）
- [x] table.engine == space.engine 校验
- [x] schema 默认 space 缺失时的报错提示
- [x] DROP/ALTER/FORMAT 的全空定义统一
- [x] FORMAT SPACE 物理文件重建
- [x] ALTER SCHEMA 默认 space 变更对已有表的影响（只影响新表，测试覆盖）

## P2 归档 / 迁移 / 运维
- [x] archive v8 动态收集 .ms/.nm/.jb/.mq/.lg/.kv
- [x] 自定义 LOG space 文件归档测试
- [x] archive 只收 master 登记的 space，排除随机同名文件
- [x] archive 恢复后 master/local catalog 校验（打开时校验/修复）
- [x] 跨 space LOG archive 恢复扩展测试
- [x] 外部 SQLite 文件部署说明
- [x] 旧库只报 unsupported version，不做引导（已定）
- [ ] 空间改名/迁移（0.5 待定）
- [x] 磁盘空间/文件大小统计按 space

## 0.4 收口验收（A 类）

- [x] 文档/TODO 清理，验收清单与命令固定
- [x] NEMO 50 万行 ×32 字段 ×4 索引压测（17m01s / checkpoint 38.9s / reopen 31.8s / 214.1MiB）
- [x] LOG 50 万/100 万行写入、分页、ROTATE 压测（500k 282ms / 1M 486ms；ROTATE 156ms/300ms）
- [x] 崩溃注入：多 space commit、DDL 原子性、ROTATE 中途（多 space 用既有 hard-kill；archive 用截断 zip 验证）
- [x] 并发 reader/writer + checkpoint（3 writer/2 reader/checkpoint 23.5s）
- [x] fuzz SQL DDL / metadata 解码（SQL 687k / master 597k / JSON catalog 722k execs）
- [x] performance.md 回填、0.4 边界复核、发布标签（v0.4.1）

## P2 性能与测试
- [x] 页缓存按引擎字节预算（NEMO_CACHE_SIZE/JSON_CACHE_SIZE/FIFO_CACHE_SIZE，LOG 不用页缓存）
- [x] 索引缓存/RowID 位置跨提交维护；引擎文件探测缓存（点查 112µs→4.7µs）
- [x] 复合主键索引（隐藏唯一索引 + 等值规划下推，支持 update/delete/重开）
- [x] 复合索引最左前缀等值（缓存 HasPrefix + B+ 树 prefix 扫描）
- [x] 复合索引“前缀等值 + 尾列范围”下推（`a=? AND b>?` / BETWEEN）
- [x] 复合索引后续列过滤（含跳过中间列，如 `a=? AND c>?`；前缀扫描后解码过滤）
- [x] UPDATE/DELETE 使用索引候选 + RowID 匹配（点 UPDATE 2383ms→22ms，DELETE 24.5→15.9ms）
- [x] UPDATE 唯一性用 B+ 树快速校验（仅查改动行，支持唯一键互换）；空 delta 不再重写全表
- [x] INSERT 唯一性用 B+ 树查键（隐式事务；27.4ms→21.6ms/单行，批量/显式事务回退全表键集）
- [x] 显式事务 UPDATE/DELETE 也走索引候选（共享树候选 + dirty 行重算）；事务内插入后删除净零
- [x] `CREATE INDEX` 多列组合索引 + 多列 UNIQUE + dump/restore 往返
- [x] B+ 树小批量增量维护（≤32 行/提交；20k 行插入 +约 3%，树根保持有效；大批量退回失效+checkpoint 重建）
- [x] JSON 共享 slab 页（动态桶、桶内原地 patch、页回收、VACUUM）：100k 文档 154MiB→28.1MiB
- [x] JSON 紧凑编码 v3（32B 标量槽 → 紧凑值；100k 文档 28.1MiB→16.9MiB）
- [x] JSON 字符串余量改为 8B 对齐（不再按 10% 预留长字符串）
- [x] NEMO 50 万行、32 字段、4 索引压测（17m01s / 214.1MiB，见 performance.md）
- [x] NEMO 多 space 事务回归
- [x] LOG 50 万/100 万行写入、分页、ROTATE 压测（已跑，见 performance.md）
- [x] 崩溃注入：多 space commit、archive 中途、ROTATE 中途
- [x] go test -race（每轮验证）
- [x] 并发 reader/writer + checkpoint
- [x] fuzz SQL DDL / archive manifest（SQL、master、JSON catalog 解码）
- [x] docs/performance.md 更新（多 space 基准）

## P3 文档
- [x] docs/space-architecture.md 随阶段更新
- [x] docs/master.md 与 MST1/表版本/类型/序列/函数一致
- [x] docs/tools.md：.spaces、archive v8、自定义 space
- [x] docs/web.md：空间页、外部 SQLite
- [x] docs/encoding.md：MST1、WAL SpaceID
- [x] docs/performance.md：多 space 口径

## 已知边界（0.4 冻结）

- master.ms 是完整快照 WAL，不是逐操作 WAL。
- LOG 复杂 SELECT 仍物化；简单 SELECT 才走时间/分页 pushdown。
- 函数 DDL 只有元数据，SQL 函数不执行；全局 Go builtin 已登记 master。
- archive 按扩展名扫描，可能误收同目录同名测试文件；跨文件 ROTATE 的崩溃窗口本轮做注入验证。
- 跨引擎移动明确不支持；FIFO 表仍限 main schema；NEMO 不同 schema 的同名裸表仍受旧格式守卫限制。
- WAL/checkpoint/page cache 尚未进一步下沉；LOG segment bitmap/前缀索引未做。
- 复合索引至少需要最左等值前缀；无前缀范围仍走扫描。
- 显式事务 INSERT 唯一性仍是全表键集路径；批量 INSERT 的树查找未批量化（0.5 优化项）。

## 0.5 脚本数据层底座（nss-nemo 侧，已开始）

- [x] 新建库生成 `nemo.cnf`；读取/软链跟随/连接参数覆盖/archive 解引用
- [x] `nemo.Runtime`：每目录共享 engine、引用计数、串行执行器、逻辑连接
- [x] Managed `database/sql` driver 改走 Runtime
- [x] `exclusive` 维护驱动：绕过 Runtime 直接打开 engine，受目录锁互斥
- [ ] Runtime 指标接入 nss status/web（nss 侧）
- [ ] 连接参数/池上限从 nss.cnf 抽象层覆盖（nss 侧）

## 0.5 KV 表引擎（进行中）

- [x] `main.kv` 多表 AOF 引擎：PUT/DEL/DELPREFIX/TRUNCATE、TTL、重启回放、archive
- [x] 行编码：NEMO 标量 + TEXT/BYTEA/DICT；JSON/ARRAY/RANGE 拒绝
- [x] Key 索引 + OS page cache + 8MiB 行 LRU；默认每 8 次写 fsync
- [x] `CREATE KV TABLE` 解析与 master 表注册
- [x] SQL DML / `__key/__val/__ttl` 投影 / DICT 路径更新
- [x] CLI/Web/`info`/`dump --ddl`/`check`/`vacuum` 的 KV 表视图与运维入口
- [ ] `dump --data` / `load` 的 KV 专用路径
- [x] KV_FSYNC_GATE 默认 8、可在线改；KV_GARBAGE_PERCENT 默认 50、nemo.cnf 配置
- [x] 按垃圾比例自动 Compaction
- [ ] IN MEMORY

## 0.5 backlog（不阻塞 0.4）

- WAL/checkpoint/page cache 下沉、LOG segment bitmap/前缀索引。
- 空间改名/迁移。
- 显式事务 INSERT 唯一性 pending 键集、批量 INSERT 树查找批量化、DELETE/大批量提交成本。
- 索引-only 扫描、复合索引无前缀范围、缓存内存上限。
