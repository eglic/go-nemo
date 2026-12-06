# nss-nemo

`nss-nemo` 是以 Go 重写的嵌入式关系型数据库引擎，并同时提供两条接入路径：

1. Go 应用通过 `database/sql` 原生驱动接入；
2. Python 应用通过 `ctypes` facade + Go `c-shared` 库复用 py-nemo API 形态与测试集。

工程目标是按 C++ Nemo 的命名、架构、算法和磁盘布局对齐，并以“数据库文件二进制兼容 + py-nemo 测试集跑通”为验收标准。当前已跑通 py-nemo 的 90 个 Python 测试，完成 WAL/ARIES 恢复链，并通过 C++ ↔ Go golden `.nm` 双向读取验证。

## 当前状态

| 项目 | 状态 |
|---|---|
| Go `database/sql` 驱动 | 可用，`go test ./...`、`go vet ./...`、`go test -race ./...` 全绿 |
| Python `_nemo` 兼容层 | 可用，Go `c-shared` + `ctypes` 替代 PyBind11 |
| py-nemo 测试集 | 90 passed / 0 failed / 0 skipped |
| `.nm` 磁盘格式 | 8 KB 分页、128 字节数据库头、36 字节页头、CRC32C、slotted table page、NST1/NCAT1 元数据链已按 C++ 结构实现 |
| WAL / checkpoint | 完整 WAL 记录、页 before/after image、`master.nm`、ARIES analysis/redo/undo、CLR 与损坏 WAL 拒绝 |
| C++ 双向文件兼容 | 已验证：C++ 生成的 `.nm` 可由 Go 读取，Go 生成的 `.nm` 可由 C++ 读取 |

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
```

## 目录结构

```text
engine/     分页格式、类型系统、SQL 解析与执行、事务、WAL/checkpoint
driver/     database/sql 驱动
bindings/   Go c-shared C ABI
python/     ctypes facade 与 py-nemo API 层
tests/      从 py-nemo 移植的 Python 测试集与 golden 数据库目录
tools/      pytest 兼容 runner、C++/Go golden helper
docs/       架构与兼容性边界
```

## 剩余工作

1. 性能基线与 SIMD 聚合评估。
2. 多进程共享锁从 best-effort 提升为强约束。
3. 扩展差分 SQL/错误类型矩阵，覆盖更多类型与边界条件。

## 归属

本项目派生思路来自 Apache-2.0 许可的 Nemo 项目，详见 [NOTICE](NOTICE) 与 [LICENSE](LICENSE)。
