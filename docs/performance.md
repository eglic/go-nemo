# nss-nemo 性能基线

读者是评估性能、容量与优化方向的开发者。

## 问题

本机环境下，nss-nemo 与 C++ Nemo 在写入、checkpoint 与 10,000 行只读查询上的差距有多大；行级多版本并发控制（MVCC）上线后，旧版“Go 查询快 8 倍”的结论是否仍成立；SIMD 是否值得引入。

## 指标口径

| 指标 | 口径 |
| --- | --- |
| `insert_ms` | 100 行逐语句 INSERT 的总耗时，包含提交与页写 |
| `checkpoint_ms` | 显式 CHECKPOINT 的耗时 |
| `aggregate_ms` | `SELECT COUNT(*), SUM(value) FROM bench` 的耗时 |
| `scan_ms` | `SELECT id, name FROM bench ORDER BY id` 的耗时 |
| 重复次数 | 每个引擎重复 3 次，取中位数 |

## 数据来源

本机运行（2026-12-07）：Windows amd64，Go1.27.4，g++ tdm64 10.3.0，C++ Nemo 以 MinGW Makefiles 构建的 Release 静态库。C++ 与 Go 通过 `tools/cpp`、`tools/go` 下的 helper 驱动同一个数据集。

## 方法与样本

工作负载 A 为 100 行逐语句 INSERT，随后 CHECKPOINT、聚合与扫描。工作负载 B 为 10,000 行只读数据集，由 Go helper 在单个事务中多值 INSERT 生成，两个引擎打开同一个 `data.nm` 执行相同的聚合与扫描。

复现命令：

```bash
python tools/run_bench.py
python tools/run_readonly_bench.py
go test ./engine -run '^$' -bench 'Benchmark(Scan|Aggregate)10k' -benchtime=1s
```

## 结果

工作负载 A，单位毫秒：

| 阶段 | C++ | Go | Go/C++ |
| --- | ---: | ---: | ---: |
| INSERT | 15384.600 | 1117.243 | 0.07 |
| CHECKPOINT | 302.380 | 15.863 | 0.05 |
| 聚合 | 0.145 | 低于计时精度 | 不适用 |
| 扫描 | 0.060 | 低于计时精度 | 不适用 |

工作负载 B，单位毫秒：

| 阶段 | C++ | Go | Go/C++ |
| --- | ---: | ---: | ---: |
| 聚合 | 8.719 | 8.685 | 1.00 |
| 扫描 | 3.961 | 4.836 | 1.22 |

数据集生成约 1047ms，checkpoint 约 805ms，不计入查询时间。Go 进程内微基准 `BenchmarkScan10k` 为 5.52ms/op，`BenchmarkAggregate10k` 为 8.33ms/op。

## 结论与局限

写入与 checkpoint 的差距仍由提交策略主导：C++ helper 逐行提交与刷新，Go 侧延迟到语句结束提交。该差距不能解释为通用执行引擎快慢。

只读查询不再保持旧版“Go 聚合快约 8 倍”的结论。当前 10,000 行聚合基本持平，扫描略慢；与旧数据的差异和行级 MVCC 的快照物化、行复制路径一致，具体热点需再用 pprof 确认。下一步优化目标是快照物化与查询期内存分配，不是 SIMD。

SIMD 仍不启用。当前聚合没有足够大的纯数值向量热点，引入 `GOEXPERIMENT=simd` 会增加构建门槛；如果后续 profile 显示明确的数值热点，再单独评估专用内核。

局限：单机单次会话，C++ 与 Go helper 的提交路径不同，100 行查询已到计时精度下限，结果不作为跨机器或生产容量承诺。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 1.0 | 重写性能文档：更新 MVCC 后的本机数据，撤回旧版 8 倍结论 |
