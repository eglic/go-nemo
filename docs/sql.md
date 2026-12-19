# nss-nemo SQL 参考

读者是编写 SQL 的应用开发者、迁移人员与测试。本文描述当前解析器与执行器支持的语句、类型、表达式与已知语义边界；未列出的语法视为不支持。存储与事务设计见[架构](architecture.md)，跨引擎边界见[兼容性](compatibility.md)。

## 类型

类型名大小写不敏感；类型表、别名、长度上限与引擎归属见[类型参考](types.md)。这里只保留 SQL 语法层面的说明。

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

`CREATE JSON TABLE` 现在直接创建 JSON 引擎集合（`main.jb` + `J*.wal`），不再借用 NEMO 表。当前能力：

- 原型字段作为集合虚拟表的列（嵌套对象/数组以 JSON 文本列呈现），`$` 是完整文档；
- `SELECT` 支持字段、`$`、嵌套路径 `$.view.size`、数组下标 `$.items[1].sku`、`WHERE`/`ORDER BY`；
- `$` 是二进制 JSONB 值（可传 `json_object_set(...)` 等函数结果），只在渲染结果或 `CAST(... AS TEXT)` 时序列化；JSONB 不能隐式写入 `VARCHAR`/标量列；
- `INSERT` 支持列方式或 `$` 方式，写入时校验 `REQUIRED`、默认值与 `ALLOW EXTRA`；
- `UPDATE` 支持顶层字段或整文档 `SET $ = '…'`；顶层标量/短字符串字段优先走 v2 原地补丁（不重写 chunk 链），变长/跨块/`$` 赋值才整文档重写；`DELETE ... WHERE`；
- `ALTER JSON TABLE ... MODIFY PROTOTYPE ADD` 改写原型文本；
- `DROP TABLE` 按 `metadata.tables.engine` 分发到 JSON 引擎。

限制：JSON 集合**不支持显式事务**（单文档原子，自动提交）。

对象数组不再生成隐藏子表，改用 `JSON_TABLE` 表函数：

```sql
SELECT jt.sku, jt.qty
FROM JSON_TABLE(
  '{"items":[{"sku":"A","qty":2},{"sku":"B"}]}',
  '$.items[*]' COLUMNS (sku TEXT PATH '$.sku', qty INT PATH '$.qty')
) AS jt
JOIN tag t ON t.sku = jt.sku;
```

- `COLUMNS` 列类型可为普通标量或 `JSONB`（保留节点，可继续 `json_extract`）；`PATH` 缺省 `'$'`；
- 路径不含 `[*]` 而指向数组时自动逐元素展开；空数组/路径不存在返回 0 行；
- 源表达式是 JSONB/JSON 文本/ARRAY/DICT；支持**相关（lateral）源**，即引用同一查询的其它表列：
  ```sql
  SELECT c.id, jt.sku FROM c, JSON_TABLE(c.$, '$.items[*]'
    COLUMNS (sku TEXT PATH '$.sku')) jt ORDER BY c.id;
  -- LEFT JOIN ... ON true 时，数组缺失的文档保留一行 NULL
  ```
- 相关源按左侧每行展开；`ON` 条件在展开后求值，`INNER/CROSS/LEFT` 语义与普通连接一致；
- 旧 `<table>__<field>` 子表已删除，测试已迁移到 `JSON_TABLE`。

乐观并发（版本 CAS）：集合虚拟表带隐藏列 `__id`、`__version`。在 WHERE 里加 `__version = <期望值>` 时，更新/删除会原子校验版本；不匹配返回 0 行且不覆盖：

```sql
UPDATE c SET $.n = 2 WHERE __id = 1 AND __version = 3;  -- 期望版本 3
DELETE FROM c WHERE __id = 1 AND __version = 4;
SELECT __id, __version FROM c;
```

路径索引：`CREATE INDEX i_tags ON c ($.tags[*])`、`DROP INDEX`；路径支持 `$.a`、`$.a.b`、`$.a[0]`、`$.items[*].sku`。单表 `WHERE` 的 `AND` 等值/比较条件（`$.path = / > / >= / < / <= 字面量`，或原型字段形式）会先用索引取候选文档再物化，其余条件仍由 WHERE 复核。数值比较下推时会把非数值标签（null/布尔/字符串）作为安全超集纳入候选，因此跨类型比较（布尔按数值、字符串按文本）结果仍然正确。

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
| `@@length_strict` | 读写 | 长度检查开关：`on`（缺省，超长报 `value too long`）或 `off`（静默按声明长度截断） |
| `@@engine_idle_time` | 读写 | 最后一个 Runtime 引用关闭后引擎的空闲保活秒数，缺省 5；`0` 立即关闭，上限 86400（一天） |
| `@@timezone` | 只读 | 数据库全局浮动时区，缺省 `CST`，可在 `nemo.cnf` 的 `timezone` 配置（`CST`/`UTC`） |
| `@@nemo_page_size` | 只读 | `main.nm` 的页大小（字节） |
| `@@json_page_size` | 只读 | `main.jb` 的页大小（字节）；未创建时返回创建默认值 |
| `@@fifo_page_size` | 只读 | `main.mq` 的页大小（字节）；未创建时返回创建默认值 |
| `@@nemo_cache_size` | 只读 | NEMO 页缓存字节预算（`NEMO_CACHE_SIZE`，进程启动时读取） |
| `@@json_cache_size` | 只读 | JSON 页缓存字节预算（`JSON_CACHE_SIZE`） |
| `@@fifo_cache_size` | 只读 | FIFO 页缓存字节预算（`FIFO_CACHE_SIZE`） |
| `@@password_salt` | 只读 | 16 位密码盐；Web/database/sql 返回 16 个星号，CLI 返回明文 |

## FIFO 表

```sql
CREATE FIFO TABLE jobs (id BIGINT, name VARCHAR(20))
  CAPACITY 10000 DELAY 3 LEASE 30 RETRY 3 FAIL_ACTION REQUEUE;
INSERT INTO jobs (id, name) VALUES (1, 'a');
SELECT * FROM jobs;          -- 只读，不消费
FIFO PEEK jobs LIMIT 10;
FIFO POP jobs LIMIT 1;       -- 唯一出队路径
FIFO STAT jobs;
DROP FIFO TABLE jobs;
```

FIFO 是独立引擎（`main.mq` + `F*.wal`），不与 NEMO 交叉事务；不允许
`UPDATE`/`DELETE`、显式事务，也不允许和其它表/引擎 JOIN 或 `INSERT ... SELECT`
跨引擎。`FIFO CLAIM` 后必须用同一 token `ACK` 或 `FAIL`，租约到期在下次 CLAIM
时回收。详见 `docs/fifo-engine.md`。

## KV

## 新函数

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

## 语句

### DDL

| 语句 | 支持形态与说明 |
| --- | --- |
| `CREATE SCHEMA` | `CREATE SCHEMA [IF NOT EXISTS] name` |
| `DROP SCHEMA` | `DROP SCHEMA [IF EXISTS] name`；非空 schema 拒绝 |
| `CREATE TABLE` | 列定义、列级/表级 `PRIMARY KEY`、`UNIQUE`、`NOT NULL`、`DEFAULT` 字面量、`AUTOINCREMENT`、`IDENTITY`、`COMMENT`；单列或复合 `PRIMARY KEY`（表级/列级）都自动建隐藏唯一索引；`CREATE NEMO TABLE` 是默认引擎的显式写法，与 `CREATE TABLE` 同义；`IN [NEMO] SPACE <name>` 把表建到指定 tablespace（表与 space 引擎必须一致）。列类型不接受 `TEXT`/`BLOB`/`JSON`/`JSONB`（报 `NEMO 引擎不支持列类型 …`） |
| `CREATE/DROP/ALTER/FORMAT SPACE` | `CREATE [NEMO|JSON|FIFO|LOG] SPACE name [PAGE n]`、`DROP ... SPACE`、`ALTER ... SPACE name PAGE n`、`FORMAT ... SPACE name AS engine [PAGE n]`；DROP、ALTER PAGE、FORMAT 只允许空 space，FORMAT 删旧文件后按新引擎/页大小重建；schema 默认 space 需先 `ALTER SCHEMA ... DETACH` |
| `CREATE JSON/FIFO TABLE ... IN SPACE` | `CREATE JSON TABLE ... IN JSON SPACE x`、`CREATE FIFO TABLE (...) IN FIFO SPACE x`；space 引擎必须匹配 |
| `DROP TABLE` | `DROP TABLE [IF EXISTS] name`；不写引擎，按元数据里的 engine 处理 |
| `ALTER TABLE` | `ADD [COLUMN]`、`DROP [COLUMN]`、`RENAME COLUMN`、`RENAME TO`、`COMMENT='...'` |
| `CREATE INDEX` | `CREATE [UNIQUE] INDEX [IF NOT EXISTS] name ON table(col[, col...])`；支持多列组合索引与多列 `UNIQUE`；`WHERE a=? AND b=?` 走全键、`WHERE a=?` 走最左前缀、后续列的范围/等值（含跳过中间列，如 `a=? AND c>?`）在前缀扫描后过滤 |
| `DROP INDEX` | `DROP INDEX [IF EXISTS] name` |
| `CREATE VIEW` | `CREATE [OR REPLACE] VIEW name AS <select>`；视图 SQL 以 token 拼接，字符串字面量可能丢失 |
| `DROP VIEW` | `DROP VIEW [IF EXISTS] name` |
| `CREATE SEQUENCE` | `START WITH`、`INCREMENT BY`、`MINVALUE`、`MAXVALUE`、`CYCLE` |
| `DROP SEQUENCE` | `DROP SEQUENCE [IF EXISTS] name` |
| `TRUNCATE` | `TRUNCATE [TABLE] name`；存在活跃事务时拒绝。LOG 表的 TRUNCATE 会同时删除该表的全部归档（归档是历史副本，需要保留时不要 TRUNCATE） |
| `ANALYZE` | 接受可选表名，实际执行刷新 |
| `SHOW TABLES [FROM schema]` | 列出当前/指定模式中的表 |
| `DESCRIBE table` / `DESC table` | 列出字段、类型、NULL、键、默认值和 Extra |
| `CHECKPOINT` | 落盘 state/header/master 并截断旧 WAL 段 |
| `COMMENT ON TABLE/COLUMN` | 持久化表/列注释，并递增表 version |
| `REMOUNT` | `REMOUNT [SCHEMA] name` 或 `REMOUNT ALL`；重新加载外部 SQLite 挂载的表/列元数据与行缓存 |
| `ROTATE LOG TABLE` | `ROTATE LOG TABLE name BEFORE 'YYYY-MM-DD' [IN LOG SPACE x]`；按日期把更早的行复制到 `<name>_<YYYYMMDD>` 归档，再剪掉源表对应行。归档复制按行数/字节分块（受 64MB 帧上限约束），跨 space 也分批写；中途崩溃后重跑会跳过已复制的行并补完，最后一步才剪源表 |
| `DROP TYPE` | `DROP TYPE [IF EXISTS] name`；被表列引用时拒绝 |
| `VACUUM [FULL] [NEMO|JSON|FIFO|ALL]` | 在线整理；FIFO 只允许离线，选引擎只整理该引擎 |

列类型说明：NEMO 表只收短类型。`TEXT` 请改用 FT 表、`BLOB` 用 LFS 引擎、`JSON`/`JSONB` 用 JSON 表；`ALTER TABLE ... ADD COLUMN` 与 `ALTER COLUMN ... TYPE` 同样拒绝。`CREATE JSON TABLE` 原型字段不受此限制。声明长度上限：`CHAR(N)` N ≤ 512、`VARCHAR(N)` N ≤ 1024 码点、`BYTEA(N)` N ≤ 512 字节，超限在 DDL 阶段直接拒绝。`ARRAY(SUBTYPE, LEN)` 只接受标量子类型（见[类型参考](types.md)），LEN 为 1..128。

列级约束说明：

- 列级/表级 `PRIMARY KEY`（含复合）自动建隐藏唯一索引；等值全键、最左前缀、以及后续列的范围/等值过滤（含跳过中间列）都走索引；多列 `UNIQUE INDEX` 同样支持，唯一性由约束校验强制。
- 列级 `CHECK` 会执行；表级 `CHECK` 目前只解析、不执行。
- `CHECK` 内可用 `MATCH` 运算符（`expr MATCH 'regex'` / `expr NOT MATCH 'regex'`）做正则匹配；使用 Go `regexp` 语法，按子串匹配（整串匹配请自行加 `^$`），pattern 必须是字符串字面量，其它 SQL 语句中不可用。
- `UNIQUE` 的 NULL 语义按当前实现处理：含 NULL 的复合键不参与冲突。
- `VARCHAR(n)`/`CHAR(n)` 的 `n` 会持久化并在 INSERT/UPDATE 时按字符数校验。
- `CHAR`/`VARCHAR`/`TEXT` 支持 `LOWER` / `UPPER` 列修饰；写入和更新时自动规范化，索引使用规范化后的值。
- 当前 state 版本为 v6；旧库按重建处理。
- 列注释可内联 `COMMENT '...'`，表/列也支持 `COMMENT ON` 和 `ALTER TABLE ... COMMENT='...'`。
- `NOT NULL` 可解析，但当前 INSERT/UPDATE 不强制执行。
- `CHECK`、`REFERENCES` 可出现在列定义中，但解析后不建立约束；表级 `PRIMARY KEY`/`UNIQUE` 已支持，表级 `FOREIGN KEY`/`CHECK` 不支持，可能直接解析失败。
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
| 字面量 | 数字、单引号字符串、`TRUE`、`FALSE`、`NULL`；数组字面量 `[1,2,3]`（元素类型自动推断，扁平数组、不支持嵌套） |
| 参数 | `?` 位置参数，按出现顺序绑定 |
| 列引用 | `col`、`table.col`（表别名或裸表名）；不支持 `schema.table.col` |
| 算术 | `+`、`-`、`*`、`/`、`%`、字符串连接 `||` |
| 比较 | `=`、`==`、`<>`、`!=`、`<`、`>`、`<=`、`>=` |
| 逻辑 | `AND`、`OR`、`NOT` |
| 空值判断 | `IS [NOT] NULL`、`IS [NOT] TRUE/FALSE` |
| 集合判断 | `[NOT] IN (...)`、`[NOT] BETWEEN ... AND ...` |
| 模式匹配 | `[NOT] LIKE`、`[NOT] ILIKE`；无 `ESCAPE` 子句 |
| 正则匹配 | `expr MATCH 'regex'`、`expr NOT MATCH 'regex'`；仅 CHECK 列约束内可用，Go regexp 语法，pattern 必须是字符串字面量 |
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

## STARTSWITH / ENDSWITH

```sql
SELECT * FROM t WHERE name STARTSWITH 'ab';
SELECT * FROM t WHERE name ENDSWITH 'ta';
SELECT * FROM t WHERE name NOT STARTSWITH 'ab';
```

大小写敏感；`NULL` 传播与 `LIKE` 一致。KV 表的 `__key` 同样支持这两个谓词。
