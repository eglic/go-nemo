# 性能基线与 SIMD 评估

本文记录本机可复现的 C++ ↔ Go 基线。它用于发现数量级差异，不作为跨机器性能承诺。

## 环境

- OS：Windows / amd64
- Go：`go1.27.4 windows/amd64`
- C++ 编译器：`g++ (tdm64-1) 10.3.0`
- C++ Nemo：以 `MinGW Makefiles` 构建的 Release 静态库
- 工作负载 A：100 行逐语句 `INSERT`，随后 `CHECKPOINT`、`SELECT COUNT(*), SUM(value)`、`SELECT id, name FROM bench ORDER BY id`
- 工作负载 B：10,000 行只读数据集，两个引擎从同一个 Go 生成的 `.nm` 文件执行相同的聚合与扫描查询
- 每个引擎重复 3 次，取中位数

## 复现命令

```bash
# 先构建 C++ helper（见 tools/cpp/nemo_golden.cpp）
g++ -std=c++20 -I <nemo-include> tools/cpp/nemo_golden.cpp <libnemo.a> -o tools/cpp/nemo_golden.exe -pthread

python tools/run_bench.py
python tools/run_readonly_bench.py
```

可用环境变量调整规模：`NEMO_BENCH_ROWS`、`NEMO_BENCH_REPEATS`、`NEMO_READONLY_ROWS`、`NEMO_READONLY_REPEATS`、`NEMO_CPP_HELPER`。

## 本机基线

| 阶段 | C++ (ms) | Go (ms) | 说明 |
|---|---:|---:|---|
| 100 行 INSERT | 12766.700 | 885.437 | C++ 当前路径每行提交/刷新开销很高；Go 约快 14x |
| CHECKPOINT | 304.676 | 14.185 | Go 约快 21x |
| 聚合查询 | 0.134 | < 0.001 | 100 行下已到计时精度下限 |
| 全表扫描 | 0.070 | < 0.001 | 100 行下已到计时精度下限 |

结论：当前差异主要由持久化/提交策略决定，不能解释为“Go 查询引擎比 C++ 快 14x”。查询阶段在 100 行规模下过小，暂不据此做 SIMD 决策。

## 只读数据集基线（10,000 行）

数据集由 `tools/go/nemo_golden.go bench_create` 在单个事务中生成一次，C++ 与 Go helper 随后通过 `bench_read` 打开**同一个** `data.nm`，执行：

```sql
SELECT COUNT(*), SUM(value) FROM bench
SELECT id, name FROM bench ORDER BY id
```

复现：

```bash
python tools/run_readonly_bench.py
```

两次独立运行的中位数范围如下：

| 阶段 | C++ (ms) | Go (ms) | Go / C++ |
|---|---:|---:|---:|
| 聚合查询 | 7.984 – 8.340 | 3.506 – 4.511 | 0.44x – 0.54x |
| 全表扫描 | 2.438 – 2.627 | 4.999 – 5.515 | 1.90x – 2.26x |

两次运行均校验 `rows=10000`、`sum=75007500.000000`，两侧结果一致。数据集生成本身约 `850 ms`、checkpoint 约 `670 ms`，不计入上面的查询时间。

结论：分离持久化成本后，Go 的聚合实现更快，但全表扫描约慢 2x。这说明 100 行基线里的巨大差异确实来自提交路径，而不是通用查询执行；后续优化应优先定位扫描路径，而不是急着引入 SIMD。

## Go 1.27 实验性 `simd` 评估

`GOEXPERIMENT=simd` 下 `simd` 包可用，但 `Float64s` 只提供 `Add/Min/Max/Mul/MulAdd/Sqrt` 等逐 lane 运算，没有 `ReduceSum`。

用 1,048,576 个 `float64` 做简单求和的临时 microbenchmark：

```text
scalar_ms=0.000 simd_manual_reduce_ms=27.813
```

说明：

1. 编译器已能很好地优化简单标量循环；
2. 通过 `Store` 到临时切片再做标量归约反而更慢；
3. 当前聚合实现没有足够大的纯数值向量热点，引入实验性 SIMD 会增加构建门槛但无实测收益。

因此本阶段**不启用** `simd` 包。若后续出现明确的数值聚合热点，应先做 profiling，再评估 `archsimd` 或专用内核，而不是全量替换执行层。

## 后续性能工作

1. ~~建立更大只读数据集的聚合/扫描基线，分离 INSERT 持久化成本。~~ 已完成（10,000 行）。
2. 为引擎增加真正的多值 `INSERT` / 批量写入路径；当前只在基准 helper 中用单事务生成数据集。
3. 使用 `pprof`/perf 定位 Go 扫描路径约 2.2x 差距的热点，再决定是否引入 SIMD。
