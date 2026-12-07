# nss-nemo

`nss-nemo` 是以 Go 重写的嵌入式关系型数据库引擎，并同时提供两条接入路径：

1. Go 应用通过 `database/sql` 原生驱动接入；
2. Python 应用通过 `ctypes` facade + Go `c-shared` 库复用 py-nemo API 形态与测试集。

工程目标是按 C++ Nemo 的命名、架构、算法和磁盘布局对齐，并以“数据库文件二进制兼容 + py-nemo 测试集跑通”为验收标准。当前已跑通 py-nemo 的 90 个 Python 测试，完成 WAL/ARIES 恢复链、C++ ↔ Go golden `.nm` 双向读取、跨引擎崩溃恢复验证、SQL/错误类型差分矩阵与本地性能基线。

## 当前状态

| 项目 | 状态 |
|---|---|
| Go `database/sql` 驱动 | 可用，`go test ./...`、`go vet ./...`、`go test -race ./...` 全绿 |
| Python `_nemo` 兼容层 | 可用，Go `c-shared` + `ctypes` 替代 PyBind11 |
| py-nemo 测试集 | 90 passed / 0 failed / 0 skipped |
| `.nm` 磁盘格式 | 8 KB 分页、128 字节数据库头、36 字节页头、CRC32C、slotted table page、NST1/NCAT1 元数据链已按 C++ 结构实现 |
| WAL / checkpoint | 完整 WAL 记录、页 before/after image、`master.nm`、ARIES analysis/redo/undo、CLR 与损坏 WAL 拒绝 |
| C++ 双向文件兼容 | 已验证：C++ 生成的 `.nm` 可由 Go 读取，Go 生成的 `.nm` 可由 C++ 读取 |
| 跨引擎崩溃恢复 | 已验证：C++/Go 各自产生的 loser 事务由对端 ARIES 回放撤销 |
| SQL / 错误差分矩阵 | 12 个用例通过；4 个 C++ 已知宽松/错误行为被显式记录，不回退 Go 语义 |
| 性能基线 | 见 `docs/performance.md`；Go 1.27 实验性 `simd` 经评估暂不启用 |

## Go 快速开始

```go
package main

import (
    "database/sql"
    "log"

    _ "nss-nemo/driver"
)

func main() {
    db, err := sql.Open("nss-nemo", "./data/mydb")
    if err != nil {
        log.Fatal(err)
    }
    defer db.Close()

    if _, err := db.Exec(`CREATE TABLE users (id INT, name TEXT, score DOUBLE, active BOOL)`); err != nil {
        log.Fatal(err)
    }
    if _, err := db.Exec(`INSERT INTO users VALUES (?, ?, ?, ?)`, 1, "alice", 9.5, true); err != nil {
        log.Fatal(err)
    }

    var name string
    if err := db.QueryRow(`SELECT name FROM users WHERE id = ?`, 1).Scan(&name); err != nil {
        log.Fatal(err)
    }
    log.Println(name)
}
```

DSN 支持三种写法：目录路径、`file:<path>`、`nss-nemo://<path>`。

## Python 接入

Python 侧保留 py-nemo 的 `nemo.connect(name)` / `Database` / `connect_sync()` / 事务与 prepared statement API。原生层由 Go 导出：

```bash
go build -buildmode=c-shared -o python/nemo/_nemo_native.so ./bindings/go
python tools/run_python_tests.py
```

在 Windows 上产物为 `_nemo_native.dll`；`python/nemo/_nemo.py` 会自动选择可用库。

数据库目录布局与 py-nemo 一致：

```text
<cwd>/.nemo/<name>/
    data.nm
    wal/0000000000000001.wal
    lock
    master.nm       # checkpoint 后生成
```

## 已覆盖的 SQL 与语义

- DDL：`CREATE/DROP/ALTER TABLE`、`CREATE/DROP VIEW/INDEX/SEQUENCE`。
- DML：`INSERT/UPDATE/DELETE`，含 `RETURNING`、`ON CONFLICT DO NOTHING/DO UPDATE`、`INSERT ... SELECT`。
- 查询：JOIN、GROUP BY/HAVING、窗口函数、ORDER BY/LIMIT/OFFSET/FETCH、DISTINCT、UNION/INTERSECT/EXCEPT。
- 事务：Read-Committed、事务内写自见、提交可见、回滚不可见、SAVEPOINT/ROLLBACK TO/RELEASE。
- 类型：对齐 C++ `TypeID`，覆盖标量、JSON/JSONB、ARRAY、DICT、UUID、INET/CIDR、RANGE 等。
- 函数：py-nemo 测试集所覆盖的数值、字符串、JSON、数组、字典、时间与网络函数。

## 验证

```bash
go test ./...
go vet ./...
go test -race ./...
go build -buildmode=c-shared -o python/nemo/_nemo_native.so ./bindings/go
python tools/run_python_tests.py
python tools/run_diff_tests.py        # 需先构建 tools/cpp/nemo_golden.exe
python tools/run_bench.py             # 逐语句 INSERT/CHECKPOINT 基线
python tools/run_readonly_bench.py    # 同一只读数据集的扫描/聚合基线
go test ./engine -run '^$' -bench 'Benchmark(Scan|Aggregate)10k' -benchtime=1s
```

## 目录结构

```text
engine/     分页格式、类型系统、SQL 解析与执行、事务、WAL/checkpoint
driver/     database/sql 驱动
bindings/   Go c-shared C ABI
python/     ctypes facade 与 py-nemo API 层
tests/      从 py-nemo 移植的 Python 测试集与 golden 数据库目录
tools/      pytest 兼容 runner、C++/Go golden helper、差分与基准脚本
docs/       架构与兼容性边界
```

## 已完成与后续工作

已完成：

- 差分矩阵扩展到 32 个用例，其中 12 个 C++ 已知宽松/错误行为显式标记为 `KNOWN`。
- 用 10,000 行只读数据集建立聚合/扫描基线，持久化成本已从查询计时中分离。
- 验证并启用引擎级多值 `VALUES` 批量路径；基准数据集在单事务中分块写入。
- 修复 Go 侧 `LIKE` 通配符未锚定的问题，并补充回归测试。
- 通过 `pprof` 定位并消除 `fromRows` 的逐行深拷贝：微基准扫描快约 1.9–2.4x，聚合快约 3–4.7x。

后续：

1. 如后续 profiling 显示数值热点，再评估 `archsimd` 或专用内核。
2. 如需进一步优化批量导入，可增加显式 `BulkInsert` API 以隐藏单事务约束。
3. 多进程 advisory lock 保持与 C++ 一致的 best-effort 语义，不在此兼容工程中改为强约束。

## 归属

本项目派生思路来自 Apache-2.0 许可的 Nemo 项目，详见 [NOTICE](NOTICE) 与 [LICENSE](LICENSE)。
