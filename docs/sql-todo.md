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

## JSON 倒排 / containment 索引（待定义语义）

现状：路径索引只回答“某个已知路径等于某个标量值”（含 `$.arr[*]` 多值），
无法表达“文档包含某段结构/某组值”。`json_contains` 目前是序列化文本的
子串匹配，不能作为索引条件。

### 目标查询

```sql
-- 子结构包含：对象递归子集
WHERE jsonb_contains($, '{"level":3,"region":"CN"}');
-- 数组包含全部元素（顺序无关）
WHERE jsonb_contains($, '{"tags":["vip","new"]}');
-- 任意位置出现某个值（不知道具体路径）
WHERE jsonb_contains_value($, 'error-500');
```

### 两种实现（可叠加）

| 形态 | 说明 | 成本 |
| :-- | :-- | :-- |
| A. 路径索引交集 | 把 needle 拆成固定路径等值（`$.a=1 AND $.tags[*]='vip'`），复用现有路径/multikey 索引取 docID 交集，最后复核完整包含 | 低：只加函数语义 + 规划规则，无新存储 |
| B. 值倒排索引 | 集合级“标量值 → docID 列表”树（可带路径标签前缀），对声明路径/数组字段建 posting；查询按值取列表并交/并 | 中：新索引类型、写入维护多条 posting、索引体积随叶子数增长 |

建议顺序：先 A（覆盖“多个已知字段/数组元素同时满足”的常见场景），再
按需要上 B（任意位置值搜索）。

### 必须先冻结的语义

1. 对象包含：递归子集还是仅顶层键？`{"a":{"b":1}}` 是否包含 `{"a":{}}`？
2. 数组包含：`@>` 的“包含所有元素、顺序无关”还是 `$elemMatch` 的“存在一个元素满足条件”？嵌套数组是否递归？
3. 标量相等：数字按数值还是文本（当前 `equalValues` 跨类型不相等）；null 与缺失如何区分。
4. 查询语法：新增 `jsonb_contains(doc, needle)` 函数，还是引入 `@>` 运算符（需要词法/语法改动）。
5. 索引声明与选择：沿用 `CREATE INDEX ... ($.path)`，还是新增 `CONTAINS ($.tags)`/自动推导；哪些路径可检索。
6. 大小写/规范化、数组内重复值、文档大小上限与 posting 去重。

### 工作量评估

- A：约 1–2 天（函数语义 + 规划器交集 + 复核 + 测试）；
- B：约 3–5 天（索引类型/持久化/维护/查询/回填/崩溃与并发测试）；
- 两者都需要先写语义文档与 `json_contains` 现有行为迁移说明。
