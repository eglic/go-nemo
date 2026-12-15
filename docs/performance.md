# nss-nemo 性能基线

读者是评估读写延迟、内存放大与下一步优化方向的开发者。本文只记录当前自有格式的基准，不再与 外部参考引擎 比较。

## 口径

| 指标 | 口径 |
| --- | --- |
| `Scan10k` | 10,000 行表执行 `SELECT id, name FROM bench ORDER BY id` |
| `Aggregate10k` | 同一数据集执行 `SELECT COUNT(*), SUM(value) FROM bench` |
| `AutocommitInsert` | 表已有 N 行时，单条 autocommit `INSERT` 的耗时与分配 |
| `AutocommitUpdate` | 表已有 N 行时，单条按 id 的 autocommit `UPDATE` |
| 计时 | `go test -bench`，关闭、checkpoint 不计入写操作 |
| 分配 | benchmark 的 `B/op` 与 `allocs/op`，反映写路径的临时分配 |

## 环境

Windows amd64，Go1.27.4，CPU 为 Intel Core Ultra 5 125H，本地 SSD。数字只用于同机前后对比，不作为跨机器或生产容量承诺。

## 复现

```bash
go test ./engine -run '^$' -bench 'Benchmark(Scan|Aggregate)10k' -benchtime=1s
go test ./engine -run '^$' -bench 'BenchmarkAutocommit(Insert|Update)' -benchtime=1x
```

写基准在 `engine/write_bench_test.go`，读基准在 `engine/scan_bench_test.go`。写基准的数据集在计时前用显式事务写入，`Close` 在停止计时后执行。

## 读结果

| 基准 | 当前 |
| --- | ---: |
| Scan10k | 8.57 ms/op |
| Aggregate10k | 11.31 ms/op |

读路径使用有界行窗口和 page cache；`rowAt` 借用缓存页的只读镜像，避免每读一行复制 8KB。当前数字比改为粗粒度行存储后的第一版明显下降，但仍受行解码和结果物化影响。

## 写结果

单行 autocommit INSERT：

| 表行数 | 耗时 | 分配 |
| --- | ---: | ---: |
| 100 | 11.4 ms | 0.45 MB |
| 1,000 | 11.5 ms | 0.73 MB |
| 10,000 | 30.5 ms | 3.34 MB |

单行 autocommit UPDATE：

| 表行数 | 耗时 | 分配 |
| --- | ---: | ---: |
| 100 | 11.5 ms | 0.53 MB |
| 1,000 | 14.8 ms | 1.62 MB |
| 10,000 | 22.9 ms | 11.59 MB |

带二级索引表的单行 autocommit INSERT：

| 表行数 | 耗时 | 分配 |
| --- | ---: | ---: |
| 1,000 | 12.9 ms | 0.89 MB |
| 10,000 | 16.7 ms | 4.20 MB |

10,000 行表的 metadata-only checkpoint：

| 操作 | 耗时 | 分配 |
| --- | ---: | ---: |
| `Checkpoint` | 13.9 ms | 0.33 MB |

`VACUUM` 仍执行全表重写与压缩；上表不是 VACUUM 指标。

改造前，10,000 行表的单行 INSERT 为约 1.19 s、1.06 GB 分配。当前插入路径不再整表重写页链，也不在无索引/无约束的 autocommit 场景复制整表行。

## 解释

INSERT 的剩余成本主要来自固定提交开销、WAL/fsync 和 header/state 更新；逻辑 RowID 已放进记录头，state 不再按行序列化，因此大表提交的元数据成本明显下降。

UPDATE 仍要扫描全表定位目标行；在没有索引时这是 O(N) 的读放大。写只修改目标记录槽，不再重写整表。分配主要来自逐行 `rowAt` 解码，而不是整表 COW。

checkpoint/`Close` 不再重写表页，只写 state、索引、free bitmap 与 header；VACUUM 仍做全表压缩。

## 局限

- 只覆盖 10,000 行级别，没有百万行或并发压测。
- 只覆盖单进程、本地文件系统；没有网络盘或低 fsync 环境。
- checkpoint 不压缩表页；频繁删除后的空间回收要显式执行 VACUUM。
- 带索引表的 DML 不再重写整表页，但索引根会失效；查询退回哈希缓存，checkpoint 时重建 B+ 树。
- 显式事务 DML 与旧快照读取都使用惰性快照；剩余成本主要是改表页重建和 checkpoint。
- Open 仍需扫描表页重建 `RecordID`/`RowID`，大库启动是 O(rows)。

## 下一步

优先做表页句柄的增量加载/校验，降低大库 Open 成本；其次是索引表的增量维护和显式事务的惰性视图。之后再用 100k/1M 行和并发读写重建容量曲线，而不是继续用 10k 单点数字判断产品能力。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 2.0 | 重写为自有格式基准；加入写路径与分配数据，移除 外部对比 |

## JSON 文档负载对比（SQLite / DuckDB，本机 2026-12-10）

数据：100,000 个文档 `{"id":i,"n":i%1000,"s":"value-<i%100>"}`（约 44B JSON）。
同一台机器（Intel Ultra 5 125H / Windows / SSD），不同存储引擎的近似对比：

| 指标 | nss-nemo JSON | SQLite 3.50.4 | DuckDB 1.4.3 |
| :-- | :-- | :-- | :-- |
| 写入方式 | API 批量 2000/提交（页图 WAL + fsync） | Python，WAL + `synchronous=FULL`，每批 2000 提交 | `COPY` CSV 单事务批量导入 |
| 写入 100k | **14.8 s**（0.15 ms/doc，main.jb 1.5KB 页） | **0.164 s** | **0.142 s** |
| 文件大小 | **154 MiB** | **4.2 MiB** | **1.5 MiB** |
| 随机读 1000 次 | 29 µs/次 | 9.3 µs/次 | 929 µs/次（无索引）；ART 索引后 763 µs |
| 全量扫描 + JSON 解码 | 0.81 s（8.1 µs/doc） | 0.213 s（Python `json.loads`） | 0.049 s（列式读取，未逐行解码） |
| 建索引 | 8.5 s（`$.n` 路径索引回填） | 0.075 s（表达式索引 `json_extract`） | 0.029 s（ART `id` 索引） |
| 索引等值查询 | < 1 ms（命中 100） | 65 µs | 13.9 ms（无表达式索引，扫描） |

口径说明：

- nss-nemo 的写入包含每批一次组提交 fsync、页图 WAL（每文档 8KB chunk 页 +
  ~16KB WAL）；SQLite 用 WAL+FULL，DuckDB 用单事务 bulk load，**事务粒度不同**；
- SQLite/DuckDB 的 JSON 以文本/列式存储，nss-nemo 用 32B 槽二进制编码；
- DuckDB 点查未走 ART 索引（该版本/查询形态下未生效），扫描与聚合是它的强项；
- MySQL 未实测（本机无运行中的 server）；InnoDB 行存 + B+ 索引，批量插入通常在
  0.05–0.2 ms/行量级，点查含 TCP 往返约 0.2–1 ms，扫描/JSON 提取远慢于 DuckDB，
  8.0.13+ 支持 JSON 表达式索引。

**50 万行多 space（2026-12-11 实测）**：`NEMO_LARGE_TESTS=1 NEMO_LARGE_ROWS=500000
go test -count=1 ./engine -run TestLargeScaleNemoMultiSpace -v -timeout 60m`。两个 NEMO 表
（默认 space + 自定义 space）各 500,000 行、单事务写入，加关闭/重开与计数校验共 **672.8s**；
5 个 space 文件合计 **60,743,680 B（约 58MB）**。口径是 2 列、无二级索引；32 字段/4 索引与
LOG 50 万/100 万行尚未跑。

**页缓存**：每个引擎用 `NEMO_CACHE_SIZE` / `JSON_CACHE_SIZE` / `FIFO_CACHE_SIZE` 配字节预算
（默认 16MiB/16MiB/4MiB，按页大小换算并 clamp 到 64–4096 页）；LOG 不走页缓存。

**B+ 树小批量增量维护（20,000 行、单列主键，2026-12-11）**：

| 方案 | 成本 |
| :-- | ---: |
| 单行 autocommit INSERT（旧：失效树根） | 26.7 ms/op |
| 单行 autocommit INSERT（新：≤32 行增量维护树） | **27.4 ms/op（+约 3%），树根保持有效** |
| 每提交全量重建索引树（不可行） | +166.5 ms/op（约 7x） |

实现采用混合策略：一次提交的受影响行数 ≤32 时，对现有 B+ 树做 remove/add（小批量增量）；
超过阈值（如批量 2000 行）则退回旧的“失效树根 + checkpoint 重建”，避免逐行线性成本。
读路径在两种模式下都优先用有效树，否则用维护中的哈希缓存。

**点 UPDATE / DELETE（20,000 行、单列主键，2026-12-11）**：

| 指标 | 优化前 | 优化后 |
| :-- | ---: | ---: |
| 单点 `UPDATE ... WHERE id=?` | 2383.5 ms | **22.1 ms** |
| 单点 `DELETE ... WHERE id=?` | 24.5 ms | **15.9 ms** |

- UPDATE/DELETE 先用索引候选（共享表、有效树/缓存）得到位置，再转成 RowID 集合匹配快照视图，
  不再对全表逐行求值 WHERE；
- UPDATE 的唯一性校验优先用有效 B+ 树：只检查本语句改动的行，允许两行互换唯一键，
  只有无索引的约束组才回退全表扫描；
- 值未变化的 UPDATE（空 delta）直接提交事务，不再重写整张表（此前会触发一次全表页重写）。
- 显式事务同样使用索引候选：共享树给出已提交行，本事务改过的 RowID（dirty）始终重新求值；
  20k 行显式事务点 UPDATE 约 21.1 ms/op。事务内“插入后删除”净零，不再产生孤立 delete delta。

**INSERT 唯一性校验（20,000 行、单列主键，2026-12-11）**：

- 隐式事务且约束组都有有效唯一索引时，直接用 B+ 树查冲突键，不再为每条语句构建全表唯一键集合；
- 单个 autocommit INSERT：27.4 ms → **21.6 ms**（20k 行表）；批量 2000 行一次提交约 332 ms。
- 显式事务、ON CONFLICT、或约束组没有可用索引时仍走原来的全表唯一键集合路径。

## WAL 检查点回收（2026-12-11）

- 此前 checkpoint 只在段满 256MiB 时轮转，当前段保留全部历史；重建 demo 库后 WAL 达
  106,543,965 B，而主数据只有 1.4MB。
- 现在 checkpoint 在无活动事务时轮转到新空段并删除旧段；demo 库执行一次 checkpoint 后
  WAL 从 805,829 B 降到 24 B，重建全库也不再累积百 MB 日志。
- 有活动事务时仍保留旧段（undo 需要）；JSON/FIFO 的 checkpoint 回收路径未改。

## 0.4 收口验收结果（2026-12-11）

同机单进程，Windows amd64 / Go 1.27.x / 本地 SSD。

**NEMO 宽表**：500,000 行 ×32 字段，PK + 4 二级索引（含 1 个复合索引），批 1000 行：

| 指标 | 结果 |
| :-- | ---: |
| 写入 | 17m01.1s（约 2.04 ms/row） |
| checkpoint | 38.9 s |
| 重开 | 31.8 s |
| main.nm | 224,501,760 B（214.1 MiB） |
| PK 点查 | 61.6 µs/op |
| 二级索引 w1/w2/w3 | 57.5 / 71.6 / 83.9 µs/op |
| 低频索引 w4 | 323 µs/op（每次 500 命中） |

**LOG**：

| 行数 | append | main.lg | 分页 100× LIMIT/OFFSET | ROTATE |
| ---: | ---: | ---: | ---: | ---: |
| 500k | 282 ms（0.56 µs/row） | 21.4 MB | 82 ms | 156 ms（按日期移出 196,122 行） |
| 1M | 486 ms（0.49 µs/row） | 42.9 MB | 79 ms | 300 ms（移出 454,924 行） |

重开后 source+archive 行数守恒。

**崩溃/并发/fuzz（验收命令）**：

```bash
go test ./engine -run 'TestDDLHardKillRecovery|TestLogRotateHardKillRecovery|TestNemoSpaceHardKillRecovery' -v
go test ./engine -run TestConcurrentReadersWritersCheckpoint -v
go test ./engine -run '^$' -fuzz FuzzParseSQL -fuzztime=20s
go test ./engine -run '^$' -fuzz FuzzDecodeMaster -fuzztime=20s
go test ./engine -run '^$' -fuzz FuzzDecodeJSONCatalog -fuzztime=20s
```

- DDL hard-kill（3 个时间点）：重开健康检查干净、master 登记表全部可读。
- LOG ROTATE hard-kill + 续跑：source+archive 共 200k 行守恒。
- 多 space commit hard-kill：`TestNemoSpaceHardKillRecovery` 通过。
- archive 写入中断：截断 zip 后 extract 报错，源库 `check`/查询正常。
- 并发 3 writer + 2 reader + checkpoint：23.5s，最终计数与重开一致。
- fuzz：SQL 687,689 次、master 解码 597,376 次、JSON catalog 722,880 次，无 panic/挂死。

**验收中发现并修复**：

1. 崩溃后 free bitmap 可能领先 `NextPageID`，重开报 `invalid free bitmap page count`；现已按 `NextPageID` 截断位图尾部。
2. JSON catalog 的集合/索引/bucket 计数无上界，fuzz 可导致超大分配/卡死；已按 payload 长度限制并加回归测试。
3. 批量 INSERT 的唯一键集合此前每批重建，500k 宽表写入被拖慢；现在维护共享 `uniqueKeys` 并在隐式 INSERT 中复用。
4. LOG 压测最初把 SQL `count(*)` 误当 source 计数（LOG SELECT 包含 archive 链）；测试已按链守恒断言。

**仍属 0.5 的已知限制**：批量 INSERT 每批仍复制表句柄/行数组（500k 宽表约 2ms/row）；
显式事务 INSERT 唯一性仍走视图键集；复合索引要求最左等值前缀；缓存内存 O(rows)。

**多 space**：`BenchmarkNemoMultiSpaceInsert` / `BenchmarkNemoMultiSpaceScan` 覆盖
默认 space 与自定义 space 交替写入与分别扫描，用 `go test ./engine -bench MultiSpace` 运行。
磁盘口径看 `info` 的 `tablespace_bytes` 与每个 `space.<engine>.<name>: tables/bytes`。

**结论**：改用 1.5KB 页后，100k 小文档的空间从 788MB 降到 154MB、写入从 52.8s 降到
14.8s，读/扫描也同步改善；相对 SQLite/DuckDB 仍有约 35–100x 的空间、写放大，主要
来自“每文档至少一个 chunk 页 + 页图 WAL”。读路径在嵌入式量级内（29µs 点读），
路径索引查询 <1ms 可用。下一步优化优先级：减少页图 WAL、索引批量构建，其次才是
扫描向量化。

**2026-12-11 JSON 共享页（v3 存储）实测**：100,000 个 `{"id":i,"n":i%1000,"s":"value-<i%100>"}`
文档（编码后平均 122.9B），批量 2000/提交：

| 指标 | 共享页前 | 共享页（v2 编码） | 紧凑编码 + 共享页（v3） |
| :-- | ---: | ---: | ---: |
| main.jb 大小 | 154 MiB | 29,445,120 B（28.1 MiB） | **17,740,800 B（约 16.9 MiB，0.17 KB/doc）** |
| 编码后平均 | — | 122.9 B/doc | **69.0 B/doc**（8B 对齐字符串余量后） |
| 写入 100k | 14.8 s | 12.1 s | **9.9 s**（0.099 ms/doc） |
| 点读（1000 次均值） | 29 µs | 9.8 µs | **9.2 µs** |
| 批量 patch 2000 篇（原地） | — | 96.4 µs/doc | 98.9 µs/doc |

同一份数据从 154MiB 降到 16.9MiB（约 9.1x）。剩余放大主要来自 catalog/文档 B+ 树页与
桶尾未用空间（69B 文档落 96B 桶）；字符串 cap 已从 10% 余量改为 8B 对齐。

## 只读数据集：原生 NEMO 表 vs 外部 SQLite 挂载（2026-12-10）

场景：region/mobile 这类只读参考数据，同一份 100,000 行数据集
（`id INTEGER PRIMARY KEY, code VARCHAR(12), name VARCHAR(32)`，`code` 建索引），
分别用 NEMO 表和同目录 `ext.db`（Open 时挂载为 `ext.region_a`）读取。
测试入口（默认跳过）：

```bash
NEMO_EXT_BENCH=1 go test ./engine -run TestExternalVsNemoReads -v -timeout 30m
```

同机结果（Go `database/sql` 之上的 engine.Query，warm）：

| 查询 | NEMO 表 | 外部 SQLite | 倍率 |
| :-- | :-- | :-- | :-- |
| 主键点查 `WHERE id=?`（100 次均值） | 118.5 ms | 20.7 µs | ~5700x |
| 索引点查 `WHERE code=?`（100 次均值） | 107.4 ms | 5.1 µs | ~21000x |
| 范围 `code BETWEEN ? AND ?`（1 万行，20 次均值） | 151.5 ms | 5.25 ms | ~29x |
| `count(*)`（5 次均值） | 88.9 ms | 19.6 ms | ~4.5x |
| `SELECT *` 全表（3 次均值） | 129.6 ms | 86.6 ms | ~1.5x |

NEMO 导入 10 万行（批量 2000，含索引维护）约 19s。

**2026-12-11 索引改造后复测（同一 10 万行负载）**：单列 `PRIMARY KEY` 与 JSON 原型 key 自动建隐藏
唯一索引，索引候选下推到 FROM（只解码命中行），并在表上缓存 RowID→位置。未做 checkpoint，
首查询含一次全表哈希回填，100 次均值：

| 查询 | 改造前 | 改造后 |
| :-- | ---: | ---: |
| 主键点查 `WHERE id=?` | 118.5 ms | **2.17 ms**（首查询含回填；steady 后 10k 表探针 0s 级） |
| 索引点查 `WHERE code=?` | 107.4 ms | **0.43 ms** |
| 范围 `code BETWEEN` | 151.5 ms | 24.8 ms |

复合主键/复合索引仍按 checkpoint 重建 B+ 树（运行时走维护中的缓存）。

**同日再优化：索引缓存跨提交维护 + 引擎文件探测缓存**（20,000 行 NEMO，主键等值点查，
cache 已预热、不含首次 O(N) 建表）：

| 指标 | 优化前 | 优化后 |
| :-- | ---: | ---: |
| 单次点查（SQL 解析+执行） | 112.4 µs | **4.7 µs** |

- 112µs 里约 90µs 是每次 SELECT 对 JSON/FIFO/LOG 三个引擎各做一次 `os.Stat` 判断表归属；
  现在按文件路径缓存存在性，space 创建/删除/format 时失效。
- 索引缓存与 RowID→位置表不再在每次提交时清空：insert/update/delete 在提交安装阶段增量维护，
  写后点查不需要重建 O(N) 哈希，也不会因删除导致位置错位。
- 首次查询仍会建一次缓存/位置表（O(N)，与打开库的页扫描同量级）；checkpoint 仍重建 B+ 树。
- 交替 insert+点查 100 轮：insert 约 26ms/op（写路径固定成本），点查 185µs 主要来自提交后的
  GC/分配，不是索引重建；纯读点查为 4.7µs。

口径与限制：

- 外部 SQLite 是只读挂载（`mode=ro&immutable=1`），简单单表 SELECT 会下推给 SQLite；
  `count(*)`/聚合会回退为把整表物化进内存，首次查询有额外加载成本；
- NEMO 点查/范围走当前 SQL 执行层，实测没有表现出索引应有的 O(log n) 加速
  （仍接近 10 万行全表物化的量级），这是 NEMO 查询层后续要单独优化的点；
- 两边都是本机、无网络往返；SQLite 的数字包含 Go 驱动扫描成本，但索引使用是真实的；
- NEMO 可写、参与事务/MVCC；SQLite 外部表只读，两者定位不同。

**结论**：region/mobile 这类只读、按主键/索引点查或范围读的数据，**挂 SQLite 明显更合适**；
NEMO 应聚焦可写、事务性、需要路径/复合语义的表。这个结果也支持“按 schema 拆文件、
只读数据集独立挂载”的方向。
