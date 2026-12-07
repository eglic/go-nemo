# nemo Python 包

这是 nss-nemo 的 Python 绑定，包名固定为 `nemo`。它由本项目维护，不是 py-nemo 的兼容层；旧 facade 和旧测试已移除。

## 构建

在仓库根目录执行：

```bash
python tools/build_python.py
```

生成 `python/nemo/_nemo_native.dll`（Windows）或 `_nemo_native.so`（Linux）。原生库通过 Go c-shared ABI 调用，不随源码提交。

## 使用

```python
import nemo

with nemo.connect("./data/mydb") as conn:
    conn.execute("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)")
    conn.execute("INSERT INTO t VALUES (?, ?)", (1, "hello"))
    for row in conn.execute("SELECT id, v FROM t"):
        print(row)
```

事务显式开始：

```python
with conn.begin() as tx:
    tx.execute("INSERT INTO t VALUES (?, ?)", (2, "world"))
```

异常统一为 `nemo.NemoError` 及其子类。C ABI 当前只返回消息字符串，错误码要到后续 ABI 版本再稳定。

## 测试

```bash
python tools/run_python_tests.py
```

测试位于 `tests/python`，只覆盖 Python 公开 API；Go 测试仍用 `go test ./...`，两套不混跑。测试需要本地可用 `go` 和 C 工具链。

## 边界

- 当前只支持同步连接，不提供 pool、async 或假 API。
- 参数和结果走 JSON 边界；大整数与复杂类型映射还要在 ABI 层收紧。
- 没有 read-only 打开参数；需要只读时先用 CLI/引擎层能力补齐。
- 未发布 wheel；原生库按平台本地构建。
