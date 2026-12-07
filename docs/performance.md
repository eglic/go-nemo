# nss-nemo 性能基线

读者是评估读写延迟、内存放大与下一步优化方向的开发者。本文只记录当前自有格式的基准，不再与 C++ Nemo 比较。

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
| 2026-12-07 | 2.0 | 重写为自有格式基准；加入写路径与分配数据，移除 C++ 对比 |
