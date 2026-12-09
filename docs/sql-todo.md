# SQL / nemo 能力待办

记录当前已确认暂不实现、或尚未闭环的 SQL 能力。`db/main/*.sql` 已验证可初始化。

## 短期不实现

| 项 | 决定 |
| --- | --- |
| 表级 CHECK 执行 | 短期不开发；单列条件下沉为列级 CHECK，多列条件由应用/导入预检 |
| `IF ... ELSE` 过程语句 | 短期不支持；只有 `CASE` 表达式和 DDL `IF [NOT] EXISTS` |
| `INSERT ... DEFAULT VALUES` | 长期不考虑支持 |
| 存储过程 | 未实现；复杂度高，暂不排期 |

## 已实现但有限制

| 项 | 当前 |
| --- | --- |
| 复合 UNIQUE | CHECK 语义，无复合 B+ 树索引 |
| JSON TABLE | JSON 引擎：`$` 文档、原型校验、嵌套/数组路径、相关 `JSON_TABLE`、路径索引、CAS；剩余见 `json-engine.md` §10.3 |
| JSON 对象数组 | 不再建隐藏子表；用 `JSON_TABLE` 展开（已支持相关源与 LEFT JOIN） |
| UPPER / LOWER | 列修饰已实现，CHAR/VARCHAR/TEXT 写入规范化 |
| ENUM / SEQUENCE | 数据库级；尚未 schema 化 |
| SQLite 外部表 | 简单 SELECT 下推；复杂 JOIN/聚合回退物化 |
| `DEFAULT nextval(...)` | 映射为自增列并绑定实际 sequence；通用默认表达式未实现 |

## 尚未实现

- `VALUES` 中的标量子查询（`db/demo/001_users.sql` 仍会失败）
- 复合索引/复合主键 B+ 树（当前复合唯一为 CHECK 语义）
- `JSON_TABLE` 的 NESTED PATH / FOR ORDINALITY / 错误列
- schema 级 ENUM / SEQUENCE
- Python 扩展；主线无 C ABI
- 存储过程/过程式控制流
- 大规模向量索引/ANN
