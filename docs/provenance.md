# 来源说明（Provenance）

`nss-nemo` 是**独立实现**的 Go 嵌入式数据库引擎，不是任何上游项目的翻译、移植或衍生作品。

## 实现依据

- **公开的文件格式**：`.nm` 页布局（8192 字节页、`DatabaseHeader`、`NEMOSTA1` / `NEMOCAT1` 元数据链、记录编码）来自对公开格式规范与既有数据库文件的观察。
- **行为观察**：SQL 语义、错误类型与磁盘格式通过黑盒运行上游 C++ 引擎产出的 golden 数据库与差分矩阵进行对照，Go 侧代码独立编写。
- **公开 API 形态**：Python facade 的函数名与参数形态参照公开文档，用于迁移存量应用；该兼容层不随本仓库发布。

## 明确不包含

- 不包含 Nemo C++ 项目的源代码、头文件或链接库。`tools/cpp/nemo_golden.cpp` 与 `tools/cpp/nemo_golden.exe` 仅为本地开发交叉验证用，构建需自备上游头/库，不随发布产物分发。
- 不包含 nemo-py 项目的 Python 源码或测试。`python/nemo/` 与 `tests/python/` 已从仓库索引移除，仅本地保留用于兼容验证，并已加入 `.gitignore`。
- 不包含来自上述项目的代码片段、版权声明或许可证文本。

## 许可

仓库采用 MIT 许可证（见 [LICENSE](../LICENSE)）。Go 源文件标注 `SPDX-License-Identifier: MIT`。上游项目的许可证不适用于本仓库的任何文件。

## 验证范围

格式与行为兼容仅在本仓库测试矩阵覆盖的范围内成立：SQL/类型/页布局、golden 文件双向读取、崩溃恢复场景与 Python API 语义。矩阵之外的行为不承诺兼容。
