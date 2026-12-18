# nss-nemo 类型参考

读者是编写 SQL 的应用开发者。本文按存储引擎归属说明类型；语句与表达式见 [SQL 参考](sql.md)，页格式与行上限见[架构](architecture.md)。

## 引擎归属

| 引擎 | 类型面 | 状态 |
| --- | --- | --- |
| NEMO 表（默认引擎） | 定长/短变长类型：`BOOLEAN`、`SMALLINT`、`INTEGER`、`BIGINT`、`REAL`、`DOUBLE`、`NUMERIC`、`CHAR`、`VARCHAR`、`DATE`、`TIME`、`TIMESTAMP`、`TIMESTAMPTZ`、`UUID`、`ENUM`、`BIT`、`VARBIT`、`INET`、`CIDR`、`MACADDR`、`RANGE`、`POINT`；`BYTEA` 仅限短字节 | 已实现；单行须放进一个表页（约 8KB，超出报 `row too large`，见[架构](architecture.md)） |
| —（已从 NEMO 表移除） | `TEXT`、`BLOB`、`JSON`、`JSONB` | **CREATE TABLE / ALTER TABLE 直接拒绝**，报 `NEMO 引擎不支持列类型 …`：`TEXT` → FT 表、`BLOB` → LFS 引擎、`JSON`/`JSONB` → JSON 表 |
| JSON 表 | 文档 + 路径索引，独立 WAL（`J*.wal`） | 规划中 |
| KV 表 | `KEY-VALUE` / `KEY-HASH`，独立 WAL（`K*.wal`） | 规划中 |
| FT 表 | `id` + `text` + 隐藏检索字段 | 规划中 |
| LFS | `id` + 虚拟 `BLOB`（读文件）+ Meta | 不着急；业务层用 NEMO 表管元数据、目录管文件内容 |

NEMO 表的声明长度上限（已强制）：`CHAR(N)` N ≤ 512、`VARCHAR(N)` N ≤ 1024（UTF-8 码点）、`BYTEA(N)` N ≤ 512 字节；省缺长度不校验（仍受单行 ~8KB 限制）。`TEXT`/`BLOB`/`JSON`/`JSONB` 已不再作为 NEMO 表列类型（`CREATE TABLE`/`ALTER TABLE` 报错并给出替代引擎）。`CREATE NEMO TABLE` 用于显式声明默认引擎，`DROP TABLE` 不带引擎。JSON 表原型（`CREATE JSON TABLE ... PROTOTYPE`）是 JSON 引擎自己的类型空间，原型字段仍可写 `TEXT`。

## 类型

类型名大小写不敏感。插入/更新时按声明长度校验：`CHAR`/`VARCHAR(N)` 按 UTF-8 码点，`BYTEA(N)` 按字节。默认超长报 `value too long`；`SET @@length_strict = off` 改为静默按声明长度截断（开关是进程内数据库设置，与 `@@point_precision` 一样，重新打开数据库回到 `on`；见 [SQL 参考](sql.md#系统变量)）。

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
| 19 | `JSONB` | 无（二进制文档节点） | JSON 值唯一类型；`JSON` 关键字是别名，不保留传统文本 JSON。不能建普通表列，JSON 文档用 JSON 表 |
| 20 | `DICT` | 无 | 字符串键到任意 `Value` 的映射，不是仅 `str:str` |
| 21 | `ARRAY` | 无 | 声明为 `ARRAY(SUBTYPE, LEN)`；字面量 `[1,2,3]` 自动推断元素类型；元素上限 128 |
| 22 | `ENUM` | 无 | 全局 `CREATE TYPE ... AS ENUM`；普通表可用 |
| 23 | `BIT` | 无 | 位串文本 |
| 24 | `VARBIT` | 无 | 变长位串文本 |
| 25 | `INET` | 无 | 网络地址文本 |
| 26 | `CIDR` | 无 | 网段文本 |
| 27 | `MACADDR` | 无 | MAC 地址文本 |
| 28 | `RANGE` | 无 | 范围文本 |
| 30 | `POINT` | 无 | 1、2 或 3 维点；坐标按 float64 存储 |

复合类型（`ARRAY`、`DICT`、`JSONB`、`ENUM`、`INTERVAL`、`RANGE`）主要作为函数结果或内部类型使用；`ARRAY` 必须声明为 `ARRAY(SUBTYPE, LEN)`：SUBTYPE 仅限 `BOOL`、`SMALLINT`/`INTEGER`/`BIGINT`、`REAL`、`DOUBLE`、`DATE`、`TIME`、`TIMESTAMP`（别名 `DTIMESTAMP`）、`ENUM`（用枚举类型名）、`UUID`、`INET`、`CIDR`、`MACADDR`、`POINT`，LEN 为 1..128；`CHAR`/`VARCHAR`/`NUMERIC` 与复杂类型不可作元素类型。字面量 `[1,2,3]` 由元素推断类型；数组是扁平的，**不支持嵌套数组**（`[[1]]`、`array_append([1],[2])` 均报 `nested ARRAY is not supported`）；超限在构造与 INSERT/UPDATE 校验时报错；SQL 字面量与通用 `CAST` 支持不完整。`JSON`/`JSONB`（同一类型）不能出现在普通表列定义中，`INTERVAL` 不能作为表列类型；JSON 表与原型是后续独立能力。日期时间列按整数或函数产生的值存储，ISO 文本主要在时间函数中解析，列级文本转换不保证。长文本、长字节与 JSON 文档由 FT/LFS/JSON 表承载，不进入 NEMO 表。


### ENUM 类型

ENUM 是数据库级全局类型（不按 schema 隔离），普通表可以直接使用：

```sql
CREATE TYPE mood AS ENUM ('happy', 'sad');
CREATE TABLE t (id INT PRIMARY KEY, m mood);
```

完整写法支持逐值/枚举级 COMMENT 与大小写模式：

```sql
CREATE TYPE mood AS ENUM (
    CASE 'happy' COMMENT '开心',
    CASE 'sad' COMMENT '悲伤'
) UPPER COMMENT '心情';
```

- `CASE` 可省略；值的 `COMMENT`、枚举级 `COMMENT` 可省略
- 默认匹配不区分大小写，存储与显示保持定义时的标签拼写；输入若匹配会统一存为定义里的 label
- `UPPER`：插入值必须全大写；`LOWER`：插入值必须全小写
- 同一枚举内标签不区分大小写去重
- 不接受内联匿名 `ENUM(...)` 列定义；ENUM 定义随 state 持久化，`dump --ddl` 会输出 `CREATE TYPE`

枚举演进语法：

```sql
CREATE TYPE IF NOT EXISTS moon AS ENUM ('happy', 'sad');
ALTER TYPE moon ADD CASE 'cry' COMMENT '哭泣';
ALTER TYPE moon RENAME CASE 'happy' TO 'smile' COMMENT '微笑';
ALTER TYPE moon DROP CASE 'sad' REPLACE WITH 'smile';
DROP TYPE moon REPLACE WITH VARCHAR;
```

- 每个 case 有稳定 ID；行数据只存 case ID，label 从枚举定义解析
- `ADD CASE` 只能追加到末尾（不支持 `AFTER`），已在使用的 case 不允许无替换删除
- `DROP CASE ... REPLACE WITH` 会把现有数据里的旧 case 改写为替换 case；替换目标必须存在
- `DROP TYPE` 被列引用时拒绝；`REPLACE WITH VARCHAR` 强制删除并把相关标量枚举列转成 VARCHAR，长度按枚举标签与现存数据的最大 UTF-8 码点长度自动计算（超过 1024 拒绝）；`ARRAY(ENUM)` 列拒绝转换
- 改写只覆盖行数据与列默认值；CHECK/view 文本里的旧标签字面量不会自动改写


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
