# nss-nemo

## 定位

nss-nemo 是用 Go 实现的嵌入式关系型数据库，以库的形式链接进 Go 应用，不启动独立服务进程。数据库采用与 Nemo C++ 引擎兼容的 `.nm` 页格式，本验证矩阵内的存量文件可双向读取。项目处于 v0.1 前的工程化阶段，尚未达到生产可用标准。

读者是准备在 Go 应用中嵌入 SQL 存储的开发者。SQL 类型与语法见[SQL 参考](docs/sql.md)，内部设计从[架构](docs/architecture.md)读起；当前实现边界与已知风险在[评审](DS.md)中（2026-12-07 快照）。

## 解决的问题

- 嵌入式场景不想引入独立数据库服务与额外运维。
- 已有 Nemo C++ 生成的 `.nm` 数据，需要可继续维护的 Go 实现。
- 希望沿用 `database/sql` 与标准 Go 生态，减少业务侧适配。

## 核心能力

| 能力 | 说明 |
| --- | --- |
| SQL | DDL、DML、JOIN、聚合、窗口、集合运算、UPSERT、RETURNING、多 schema |
| 事务 | 快照隔离、savepoint；提交先写 WAL 再发布 |
| 存储 | 兼容 Nemo `.nm`；崩溃恢复 |
| 类型 | 30 种；JSON、ARRAY、DICT、UUID、网络、范围 |
| 接入 | `database/sql`；C ABI |

## 快速开始

前置条件为 Go1.27 及以上，在仓库根目录执行：

```bash
go test ./engine ./driver
go vet ./engine ./driver
go test -race ./engine ./driver
```

`-race` 需要可用的 C 工具链。

在 Go 代码中嵌入：

1. 导入驱动 `git.ziima.cn/eglic/nss-nemo/driver`。
2. 用 `sql.Open("nss-nemo", "./data/mydb")` 打开数据库目录。
3. 通过 `database/sql` 执行 SQL。
4. 关闭 `*sql.DB` 释放资源；最后一个句柄关闭时触发 checkpoint。

## 适用边界

- 当前版本适合中小数据量，内存占用随数据量增长；大库与高写入场景暂不适用。
- CHECK、FOREIGN KEY、CTE、ALTER COLUMN TYPE 等尚未实现；不建议直接承载生产数据。
- 命令行工具与 WebUI 尚未提供；Python 兼容层不随仓库发布。

## 文档

从[架构](docs/architecture.md)开始读；写 SQL 前查[SQL 参考](docs/sql.md)，完成迁移或集成前读[兼容性](docs/compatibility.md)。

| 文档 | 内容 | 读者 |
| --- | --- | --- |
| [架构](docs/architecture.md) | 分层、存储、事务与 WAL 设计 | 开发者 |
| [SQL 参考](docs/sql.md) | 类型、语句、表达式、窗口与限制 | 使用与迁移 |
| [函数参考](docs/functions.md) | 聚合、窗口、标量函数与边界 | 使用与迁移 |
| [兼容性](docs/compatibility.md) | Nemo `.nm` 兼容边界与验证范围 | 迁移与集成 |
| [性能](docs/performance.md) | 本机基线与测量方法 | 评估者 |
| [实现来源](docs/provenance.md) | 独立实现与代码来源声明 | 评审与合规 |
| [评审](DS.md) | 2026-12-07 质量快照与已知风险 | 维护者 |

## 许可

许可为 MIT，原文在[许可证](LICENSE)。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 0.3 | 重写 README，对齐写作规范；更新定位、能力边界与文档索引 |
