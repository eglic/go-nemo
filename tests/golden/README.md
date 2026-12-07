# Golden 数据库目录

`cpp_to_go/` 与 `go_to_cpp/` 下的 `data.nm` / `master.nm` 是由上游 C++ Nemo 引擎生成的最小测试数据库，仅用于验证本项目的磁盘格式兼容性与双向打开能力。

这些是测试数据文件，不是本项目的源代码，也不随发布产物分发（`.gitattributes` 中 `/tests/golden/ export-ignore`）。
