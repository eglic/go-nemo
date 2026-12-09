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
| UPPER / LOWER | 列修饰已实现，CHAR/VARCHAR 写入规范化（NEMO 表不接受 TEXT 列） |
| ENUM / SEQUENCE | 数据库级；尚未 schema 化 |
| SQLite 外部表 | 简单 SELECT 下推；复杂 JOIN/聚合回退物化；多表 JOIN 请用表别名（全限定名 ON 目前会退化为笛卡尔积） |
| `DEFAULT nextval(...)` | 映射为自增列并绑定实际 sequence；通用默认表达式未实现 |

## 尚未实现

- `VALUES` 中的标量子查询（`db/demo/001_users.sql` 仍会失败）
- 复合索引/复合主键 B+ 树（当前复合唯一为 CHECK 语义）
- schema 级 ENUM / SEQUENCE
- Python 扩展；主线无 C ABI
- 存储过程/过程式控制流
- 大规模向量索引/ANN
- JSON 倒排 / containment 索引（需要先定义包含语义与查询算子）
- JSON 唯一索引之外的多列/复合路径索引

## JSON_TABLE 扩展：暂不实现

以下 JSON_TABLE 能力确认**暂不实现**，需要时再排期（对应 `docs/json-engine.md` §10.3）：

| 项 | 说明 |
| --- | --- |
| `NESTED PATH` | 一个 JSON_TABLE 内展开多层嵌套数组（父子行关系）；当前需多次 JSON_TABLE 或应用侧组装 |
| `FOR ORDINALITY` | 生成元素序号列；当前可用 `json_length`/路径绕行，但无稳定序号 |
| 错误列 / `ERROR ON ERROR` | 路径为空或类型不匹配时的错误行/空行策略；当前统一为 NULL 或 0 行 |
| 列级 `DEFAULT ... ON EMPTY` | 缺省值填充；当前只能靠 `COALESCE` 表达式 |
| 相关源的复杂形式 | 仅支持 `JSON_TABLE(<左表表达式>, ...)` 的横向引用；不支持嵌套相关子查询作为源 |

现状可用部分：常量/参数 JSON 展开、`FROM c, JSON_TABLE(c.$, ...)` 相关展开、`COLUMNS (name type PATH ...)`、INNER/CROSS/LEFT JOIN、JSONB 列。
