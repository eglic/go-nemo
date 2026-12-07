# C++ golden helper（仅开发用）

`nemo_golden.cpp` / `nemo_golden.exe` 用于本地交叉验证：对照上游 C++ 引擎与 Go 引擎在相同 SQL/数据库文件上的行为。

- 构建需要自备上游 Nemo 头文件与静态库；本仓库不包含也不分发这些依赖。
- `nemo_golden.exe` 是构建产物，不随发布打包（`.gitattributes` 中 `/tools/cpp/ export-ignore`）。
- 该工具链接的上游库可能带有其自身许可证义务；因此**永不发布**该二进制。
- 差分测试脚本 `tools/run_diff_tests.py` 依赖此工具，仅在本地开发环境使用。
