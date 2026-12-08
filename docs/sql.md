# nss-nemo SQL 参考

读者是编写 SQL 的应用开发者、迁移人员与测试。本文描述当前解析器与执行器支持的语句、类型、表达式与已知语义边界；未列出的语法视为不支持。存储与事务设计见[架构](architecture.md)，跨引擎边界见[兼容性](compatibility.md)。

## 类型

类型名大小写不敏感，列定义中的长度、精度等修饰符可被解析，但当前不参与约束或校验。

| TypeID | SQL 名称 | 别名 | 说明 |
| ---: | --- | --- | --- |
| 0 | `NULL` | 无 | 仅作为表达式空值 |
| 1 | `BOOLEAN` | `BOOL` | 1 字节 |
| 2 | `SMALLINT` | `INT2`、`TINYINT` | 2 字节 |
| 3 | `INTEGER` | `INT`、`INT4` | 4 字节 |
| 4 | `BIGINT` | `INT8`、`LONG`、`SERIAL`、`BIGSERIAL` | 8 字节；`LONG`/`SERIAL` 只是类型别名，自增需 `AUTOINCREMENT` |
| 5 | `REAL` | `FLOAT4` | 4 字节浮点 |
| 6 | `DOUBLE` | `DOUBLE PRECISION`、`FLOAT8`、`FLOAT` | 8 字节浮点 |
| 7 | `NUMERIC` | `DECIMAL` | scaled `int64` 定点数 |
| 8 | `CHAR` | `BPCHAR` | 长度不校验 |
| 9 | `VARCHAR` | `STRING`、`CHARACTER VARYING` | `VARCHAR(N)` 长度校验；可加 `LOWER`/`UPPER` 修饰 |
| 10 | `TEXT` | 无 | 变长文本 |
| 11 | `BYTEA` | `BLOB`、`BINARY`、`BYTES` | 原始字节；文本输入按 hex 解析 |
| 12 | `DATE` | 无 | epoch 天数 |
| 13 | `TIME` | 无 | 当日微秒数 |
| 14 | `TIMESTAMP` | 无 | epoch 微秒 |
| 15 | `TIMESTAMPTZ` | 无 | 存储同 `TIMESTAMP`，不做时区转换 |
| 16 | `INTERVAL` | 无 | 月、日、微秒三段；仅表达式/函数结果，不能建表列 |
| 17 | `UUID` | 无 | 16 字节 |
| 18 | `JSON` | 无 | 历史内部类型；不能建普通表列，后续由 JSON 表取代 |
| 19 | `JSONB` | 无 | 仅供 JSON 表内部使用；不能建普通表列 |
| 20 | `DICT` | 无 | 字符串键到任意 `Value` 的映射，不是仅 `str:str` |
| 21 | `ARRAY` | 无 | 值数组；无数组字面量语法 |
| 22 | `ENUM` | 无 | 全局 `CREATE TYPE ... AS ENUM`；普通表可用 |
| 23 | `BIT` | 无 | 位串文本 |
| 24 | `VARBIT` | 无 | 变长位串文本 |
| 25 | `INET` | 无 | 网络地址文本 |
| 26 | `CIDR` | 无 | 网段文本 |
| 27 | `MACADDR` | 无 | MAC 地址文本 |
| 28 | `RANGE` | 无 | 范围文本 |
| 30 | `POINT` | 无 | 1、2 或 3 维点；坐标按 float64 存储 |

复合类型（`ARRAY`、`DICT`、`JSON`、`JSONB`、`ENUM`、`INTERVAL`、`RANGE`）主要作为函数结果或内部类型使用；SQL 字面量与通用 `CAST` 支持不完整。`JSON`/`JSONB` 不能出现在普通表列定义中，`INTERVAL` 不能作为表列类型；JSON 表与原型是后续独立能力。日期时间列按整数或函数产生的值存储，ISO 文本主要在时间函数中解析，列级文本转换不保证。

### JSON TABLE（基础）

```sql
CREATE JSON TABLE user_setting
PROTOTYPE {
  user_id: BIGINT REQUIRED PRIMARY KEY,
  view: { size: INT }
}
ALLOW EXTRA;

INSERT INTO user_setting(user_id) VALUES (1);
SELECT user_setting.$ FROM user_setting;
SELECT user_setting.$.user_id FROM user_setting;
```

当前基础能力：原始 `$` JSONB 文档、原型标量字段、顶层默认值、顶层/嵌套 `$.field` 路径、数组下标路径 `$.items[1].sku`、`ALTER JSON TABLE ... MODIFY PROTOTYPE ADD`、原型元数据持久化。对象数组会生成隐藏子表 `<table>__<field>`，保存 `__parent`、`__ordinal` 和子字段；INSERT/UPDATE 会重新同步该父行的子表行，完整路径 JOIN 仍待实现。

### 系统变量

常用 `@@` 变量：

| 变量 | 权限 | 说明 |
| --- | --- | --- |
| `@@content_version` | 只读 | 当前内容版本 |
| `@@database_name` | 只读 | 数据库目录名 |
| `@@database_path` | 只读 | 数据库目录路径 |
| `@@database_date` | 只读 | 数据库创建日期 |
| `@@database_size` | 只读 | 目录占用字节数 |
| `@@engine_version` | 只读 | 引擎版本 |
| `@@error_log` | 读写 | 错误日志开关 |
| `@@point_precision` | 读写 | POINT 显示精度 |
| `@@decimal_precision` | 读写 | NUMERIC 显示精度 |
| `@@password_salt` | 只读 | 16 位密码盐；Web/database/sql 返回 16 个星号，CLI 返回明文 |

### 新函数

```text
json_new_object()
json_object_set(json, key, value)
json_object_unset(json, key)
json_new_array()
json_array_push(json, value)
json_array_pop(json)
json_array_shift(json)
nss_cipher_generate([length])
nss_cipher_evaluate(text)
```

`json_array_pop` / `json_array_shift` 返回修改后的 JSON 数组，不返回被移除元素。
`nss_cipher_generate` 默认 12 位，范围 4..64，字符集为大小写字母和数字。
`nss_cipher_evaluate` 返回估算猜测熵 E（bit，保留两位小数），算法版本为 `nss-cipher/1`。

### metadata 虚拟 schema

只读虚拟 schema，数据在查询时由 Catalog 生成，不写页、不写 WAL：

```text
metadata.schemas
metadata.tables
metadata.columns
metadata.sequences
metadata.enums
metadata.indexes
metadata.views
```

示例：

```sql
SELECT table_schema, table_name, comment
FROM metadata.tables
ORDER BY table_schema, table_name;

SELECT column_name, data_type, is_nullable, column_default
FROM metadata.columns
WHERE table_schema = 'main' AND table_name = 'roule'
ORDER BY ordinal_position;
```

### 密码函数

```text
MD5(text)        十六进制 MD5
SHA1(text)       十六进制 SHA1
PASSWD(text)     使用数据库 @@password_salt 的 SHA-256 单向摘要
```

`PASSWD('123456')` 可用于比较：

```sql
SELECT * FROM user
WHERE name = 'eglic' AND passwd = PASSWD('123456');
```

`PASSWD` 对字面量参数在单次查询内缓存；不同数据库盐值不同。

### 条件语句

nemo 没有 SQL Server 式的批处理 `IF ... ELSE`，也没有存储过程内的过程式 `IF`。目前只有 `CASE` 表达式和 DDL 的 `IF [NOT] EXISTS` 子句。

### ENUM 类型

ENUM 是全局类型，普通表可以直接使用：

```sql
CREATE TYPE mood AS ENUM ('happy', 'sad');
CREATE TABLE t (id INT PRIMARY KEY, m mood);
```

不接受内联匿名 `ENUM(...)` 列定义；ENUM 定义随 state 持久化，`dump --ddl` 会输出 `CREATE TYPE`。

### POINT 与输出精度

`POINT` 接受三种构造：

```sql
POINT(0.1)
POINT(0.1, 0.2)
POINT(0.1, 0.2, 0.3)
```

坐标以完整 `float64` 存储；输出的坐标位数由数据库级运行时变量控制，不改变存储：

```sql
SET @@POINT_PRECISION = 6;      -- 默认 6
SET @@DECIMAL_PRECISION = 8;    -- 默认 8，NUMERIC 输出最多保留 8 位小数
SELECT @@POINT_PRECISION, @@DECIMAL_PRECISION;
```

`POINT` 输出形如 `POINT(0.100000, 0.200000)`。`@@DECIMAL_PRECISION` 只影响 `NUMERIC` 的显示，不影响内部计算或索引键。两个变量是进程内数据库设置，重新打开数据库回到默认值。

## 语句

### DDL

| 语句 | 支持形态与说明 |
| --- | --- |
| `CREATE SCHEMA` | `CREATE SCHEMA [IF NOT EXISTS] name` |
| `DROP SCHEMA` | `DROP SCHEMA [IF EXISTS] name`；非空 schema 拒绝 |
| `CREATE TABLE` | 列定义、列级/表级 `PRIMARY KEY`、`UNIQUE`、`NOT NULL`、`DEFAULT` 字面量、`AUTOINCREMENT`、`IDENTITY`、`COMMENT` |
| `DROP TABLE` | `DROP TABLE [IF EXISTS] name` |
| `ALTER TABLE` | `ADD [COLUMN]`、`DROP [COLUMN]`、`RENAME COLUMN`、`RENAME TO`、`COMMENT='...'` |
| `CREATE INDEX` | `CREATE [UNIQUE] INDEX [IF NOT EXISTS] name ON table(col)`；单列 |
| `DROP INDEX` | `DROP INDEX [IF EXISTS] name` |
| `CREATE VIEW` | `CREATE [OR REPLACE] VIEW name AS <select>`；视图 SQL 以 token 拼接，字符串字面量可能丢失 |
| `DROP VIEW` | `DROP VIEW [IF EXISTS] name` |
| `CREATE SEQUENCE` | `START WITH`、`INCREMENT BY`、`MINVALUE`、`MAXVALUE`、`CYCLE` |
| `DROP SEQUENCE` | `DROP SEQUENCE [IF EXISTS] name` |
| `TRUNCATE` | `TRUNCATE [TABLE] name`；存在活跃事务时拒绝 |
| `ANALYZE` | 接受可选表名，实际执行刷新 |
| `SHOW TABLES [FROM schema]` | 列出当前/指定模式中的表 |
| `DESCRIBE table` / `DESC table` | 列出字段、类型、NULL、键、默认值和 Extra |
| `CHECKPOINT` | 落盘 state/header/master 并截断旧 WAL 段 |
| `COMMENT ON TABLE/COLUMN` | 持久化表/列注释 |
| `VACUUM` | 接受，实际执行刷新 |

列级约束说明：

- 列级 `PRIMARY KEY`/`UNIQUE` 走单列唯一索引；表级复合 `PRIMARY KEY`/`UNIQUE` 通过全行校验实现 CHECK 语义，不建复合 B+ 树索引。
- 列级 `CHECK` 会执行；表级 `CHECK` 目前只解析、不执行。
- `UNIQUE` 的 NULL 语义按当前实现处理：含 NULL 的复合键不参与冲突。
- `VARCHAR(n)`/`CHAR(n)` 的 `n` 会持久化并在 INSERT/UPDATE 时按字符数校验。
- `CHAR`/`VARCHAR`/`TEXT` 支持 `LOWER` / `UPPER` 列修饰；写入和更新时自动规范化，索引使用规范化后的值。
- 当前 state 版本为 v6；旧库按重建处理。
- 列注释可内联 `COMMENT '...'`，表/列也支持 `COMMENT ON` 和 `ALTER TABLE ... COMMENT='...'`。
- `NOT NULL` 可解析，但当前 INSERT/UPDATE 不强制执行。
- `CHECK`、`REFERENCES` 可出现在列定义中，但解析后不建立约束；表级 `PRIMARY KEY`、`UNIQUE`、`FOREIGN KEY`、`CHECK` 不支持，可能直接解析失败。
- `DEFAULT` 支持字面量；`DEFAULT nextval('seq')` 会映射为自增列，插入省略或 NULL 时取下一个序列值。其它表达式默认值仍忽略。
- `ALTER TABLE ... ALTER COLUMN ... TYPE` 可解析，但当前不改变列类型。
- `VARCHAR(64)` 校验长度；`NUMERIC(10,2)` 的精度修饰符仍未作为约束执行，NUMERIC 使用 scaled int64。

### DML

| 语句 | 支持形态 |
| --- | --- |
| `INSERT` | `INSERT INTO t [(cols)] VALUES (...), (...)`；`INSERT INTO t [(cols)] SELECT ...` |
| `ON CONFLICT` | `ON CONFLICT [(cols)] DO NOTHING` 或 `DO UPDATE SET ...`；可用 `EXCLUDED` |
| `RETURNING` | INSERT、UPDATE、DELETE 均支持列列表或 `*` |
| `UPDATE` | `UPDATE t SET col = expr, ... [WHERE ...] [RETURNING ...]`；不支持 `UPDATE ... FROM` |
| `DELETE` | `DELETE FROM t [WHERE ...] [RETURNING ...]`；不支持 `USING` 与 `LIMIT` |
| `INSERT` 默认值 | 不支持 `INSERT ... DEFAULT VALUES` |
| 锁查询 | 不支持 `FOR UPDATE`/`FOR SHARE` |

多行 INSERT 在单条语句内原子生效。事务内写操作进入私有视图；未提交行不会出现在其他会话的读结果中。

### 查询

`SELECT [DISTINCT] <projection> [FROM ...] [WHERE ...] [GROUP BY ...] [HAVING ...] [ORDER BY ...] [LIMIT ...] [OFFSET ...] [FETCH ...]`，支持 `UNION [ALL|DISTINCT]`、`INTERSECT`、`EXCEPT`。

| 子句 | 支持范围 |
| --- | --- |
| 投影 | 列、表达式、别名、`*`；不支持 `table.*` |
| FROM | 表、schema 限定表、子查询、逗号连接、视图 |
| JOIN | `[INNER]`、`LEFT`、`RIGHT`、`FULL`、`CROSS`；`ON` 与 `USING`；不支持 `NATURAL`、`LATERAL` |
| WHERE | 任意布尔表达式 |
| GROUP BY | 表达式列表；不强制非聚合列出现在 GROUP BY 中 |
| HAVING | 聚合过滤 |
| ORDER BY | 表达式、别名、序号、`ASC`/`DESC`；`NULLS FIRST/LAST` 仅窗口排序生效 |
| LIMIT/OFFSET | 表达式；支持 `LIMIT n OFFSET m` 与 `LIMIT m, n` |
| FETCH | `FETCH FIRST/NEXT n ROWS ONLY` |
| 集合运算 | `UNION`、`INTERSECT`、`EXCEPT`，可带 `ALL` |
| 窗口 | 见下文 |

`SELECT` 可以没有 `FROM`，例如 `SELECT 1`。没有 `ORDER BY` 时不保证行顺序。

### 表达式

| 形式 | 说明 |
| --- | --- |
| 字面量 | 数字、单引号字符串、`TRUE`、`FALSE`、`NULL` |
| 参数 | `?` 位置参数，按出现顺序绑定 |
| 列引用 | `col`、`table.col`（表别名或裸表名）；不支持 `schema.table.col` |
| 算术 | `+`、`-`、`*`、`/`、`%`、字符串连接 `||` |
| 比较 | `=`、`==`、`<>`、`!=`、`<`、`>`、`<=`、`>=` |
| 逻辑 | `AND`、`OR`、`NOT` |
| 空值判断 | `IS [NOT] NULL`、`IS [NOT] TRUE/FALSE` |
| 集合判断 | `[NOT] IN (...)`、`[NOT] BETWEEN ... AND ...` |
| 模式匹配 | `[NOT] LIKE`、`[NOT] ILIKE`；无 `ESCAPE` 子句 |
| 条件 | `CASE WHEN ... THEN ... ELSE ... END` |
| 转换 | `CAST(expr AS type)`、`TRY_CAST(expr AS type)` |
| 时间提取 | `EXTRACT(field FROM expr)` |
| 子串 | `SUBSTRING(expr [FROM start] [FOR length])` |

表达式不支持子查询、`EXISTS`、`ANY`/`ALL`、窗口函数之外的聚合嵌套。`ILIKE` 当前与 `LIKE` 一样按大小写敏感执行，属于已知偏差。

### 窗口

窗口函数写在 `OVER (...)` 中，支持 `PARTITION BY`、`ORDER BY` 与 `ROWS`/`RANGE` 帧。

| 函数 | 说明 |
| --- | --- |
| `row_number()` | 分区内行号 |
| `rank()`、`dense_rank()`、`percent_rank()`、`cume_dist()` | 排名与分布 |
| `ntile(n)` | 分桶 |
| `lag(expr [, offset])`、`lead(expr [, offset])` | 前后行 |
| `first_value(expr)`、`last_value(expr)`、`nth_value(expr, n)` | 帧内取值 |
| `count/sum/avg/min/max/total` | 帧内聚合 |

`ROWS` 支持数值前后偏移；`RANGE` 只支持无偏移的帧边界。`GROUPS`、命名窗口与 `FILTER` 不支持。

### 函数

函数调用形态为 `name(args)`；聚合函数为 `count`、`sum`、`avg`、`min`、`max`、`total`。标量函数覆盖数值、字符串、数组、字典、JSON、时间、UUID、网络与范围；完整函数表见[函数参考](functions.md)。

聚合的当前边界：`COUNT(*)` 在空输入上返回 1，带列聚合在空输入上报 `unknown column`；`DISTINCT` 聚合参数被解析但当前未生效。这些行为属于已知语义缺口，不应作为标准 SQL 语义依赖。

### 事务与控制

| 语句 | 说明 |
| --- | --- |
| `BEGIN`、`COMMIT`、`ROLLBACK` | 解析器接受；通过 `engine.Exec` 调用时不会自行开启或结束事务，应使用驱动 `BeginTx` 或 `Tx` API |
| `SAVEPOINT`、`ROLLBACK TO [SAVEPOINT]`、`RELEASE [SAVEPOINT]` | 仅在已有事务内生效；无事务时为空操作 |
| `TRUNCATE`，以及引擎 API `Checkpoint`/`Close` | 存在活跃事务时拒绝；DDL 不参与事务 |
| `EXPLAIN` | 解析器接受，但 `EXPLAIN SELECT ...` 会被尾随 token 校验拒绝；当前不可用 |
| `WITH`/CTE、`SET`、`COPY`、`PRAGMA`、`SHOW`、`MERGE` | 不支持 |

单次 `Exec`/`Query` 只处理一条语句；末尾分号允许，批量脚本需要在客户端切分。标识符大小写不敏感，双引号或反引号引用的标识符会被折叠为小写；字符串字面量区分大小写。`SELECT @@content_version` 这类系统变量语法尚不支持。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 1.0 | 新增 SQL 参考：类型、语句、表达式、窗口、事务与语义边界 |
