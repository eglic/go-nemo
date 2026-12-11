# nemo

[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

nemo 是用 Go 实现的嵌入式关系型数据库。

它作为库链接进 Go 应用，不启动独立数据库服务；自带 SQL Shell、Web 控制台和自有磁盘格式。

> 仓库名和可执行文件名仍为 `nss-nemo`；程序内显示名统一为 **nemo**。

> 当前为 0.4 开发线，尚未达到生产可用标准。

## 特性

| 能力 | 说明 |
| --- | --- |
| SQL | DDL、DML、JOIN、聚合、窗口、集合运算、UPSERT、RETURNING |
| 事务 | 快照隔离、savepoint；先写 WAL 再发布 |
| 存储 | NEMO 表：自有 8KB 页格式 `main.nm`，单行须放进一个表页（约 8KB，超出报错）；JSON 引擎：`main.jb` + 文档 chunk 链；FIFO 引擎：`main.mq`（默认 1KB 页）+ 队列；KV 引擎：`kv.nm` append-only AOF |
| 完整性 | 主键、单列/复合 UNIQUE、复合 PRIMARY KEY、NOT NULL、外键、列级 CHECK |
| 元数据 | 表/列 COMMENT、VARCHAR(N)、UPPER/LOWER 列修饰、全局 ENUM、`ARRAY(SUBTYPE,LEN)`；state v8 |
| Schema | 多 schema、`metadata` 只读虚拟 schema、外部 SQLite 只读 schema |
| JSON | 独立 JSON 引擎：`CREATE JSON TABLE` 原型、JSONB 二进制值、原型校验、`JSON_TABLE` 表函数、路径索引（等值/范围下推）、版本 CAS、批量写 |
| 外部数据 | 只读 SQLite，简单 SELECT 下推；CSV 导入导出 |
| 安全 | 16 位数据库密码盐、MD5/SHA1/PASSWD、口令生成/强度评估 |
| 接入 | `database/sql`、CLI、本地 Web 控制台（NEMO/JSON/FIFO/LOG 均可浏览，见 [Web 文档](docs/web.md)） |

## 快速开始

前置条件：Go 1.27+。

```bash
go test ./...
go vet ./...

go build -o nss-nemo ./cmd/nss-nemo
./nss-nemo --create ./data/mydb
./nss-nemo ./data/mydb
```

进入 SQL Shell：

```text
nemo[nss.main]>
type .help for commands, .quit to exit
```

Shell 支持 readline：方向键、历史记录、`Ctrl+U`、`Ctrl+D` 退出。

### Web 控制台

```bash
./nss-nemo web ./data/mydb
```

默认地址：

```text
http://127.0.0.1:8888
```

页面包含：

- 数据库概览、全局变量、schema/table/column 注释
- ENUM / SEQUENCE 列表
- `metadata` 虚拟 schema 的 SQL 查询
- 带 SQL 语法高亮的查询编辑器
- 查询历史、错误日志、文件浏览
- `/help` 类型、函数和建表示例

模板和 assets 通过 `go:embed` 打入二进制；`--dev` 可从磁盘加载开发目录。

### database/sql

```go
import (
    "database/sql"
    _ "git.ziima.cn/eglic/nss-nemo/driver"
)

db, err := sql.Open("nss-nemo", "./data/mydb")
if err != nil {
    log.Fatal(err)
}
defer db.Close()

_, err = db.Exec(`CREATE TABLE account (
    id BIGINT PRIMARY KEY AUTOINCREMENT,
    name VARCHAR(64) NOT NULL UNIQUE
)`)
```

数据库目录包含：

```text
main.nm
main.jb          # 可选，JSON 引擎
main.mq          # 可选，FIFO 引擎
kv.nm            # 可选，KV AOF 引擎
wal/             # N*.wal / J*.wal（按引擎前缀）
master.ms
lock
error.log        # 可选，默认开启
*.db             # 可选，只读外部 SQLite
```

## SQL Shell

### Meta 命令

```text
.help
.version
.quit / .exit / Ctrl+D

.schemas
.use [schema]
.tables [prefix]
.enums [prefix]
.sequences [prefix]
.views [prefix]
.functions [prefix]
.mounts
```

示例：

```text
nemo[nss.main]> .use region
nemo[nss.region]> .tables
nemo[nss.region]> SELECT * FROM region_a;
```

`.use` 会同时影响提示符、列表命令和未限定 schema 的读写。

### SHOW / DESCRIBE

```sql
SHOW TABLES;
SHOW TABLES FROM region;

DESCRIBE account;
DESC account;
```

### metadata 虚拟 schema

只读、查询时从 Catalog 生成，不写页、不写 WAL：

```text
metadata.schemas
metadata.tables
metadata.columns
metadata.sequences
metadata.enums
metadata.indexes
metadata.views
```

```sql
SELECT table_schema, table_name, comment
FROM metadata.tables;

SELECT column_name, data_type, is_nullable
FROM metadata.columns
WHERE table_schema = 'main' AND table_name = 'account'
ORDER BY ordinal_position;
```

## SQL 示例

### ENUM、COMMENT、序列和复合约束

```sql
CREATE TYPE account_status AS ENUM ('active', 'disabled');
CREATE SEQUENCE account_id_seq START 1001;

CREATE TABLE account (
    id BIGINT PRIMARY KEY DEFAULT nextval('account_id_seq'),
    login VARCHAR(64) NOT NULL UNIQUE COMMENT '登录名',
    display_name VARCHAR(64) LOWER COMMENT '显示名',
    passwd VARCHAR(129),
    status account_status NOT NULL DEFAULT 'active',
    created_at TIMESTAMP,
    UNIQUE (login, status)
) COMMENT='账户表';
```

- `DEFAULT nextval(...)` 绑定实际 sequence，省略或传 NULL 时自动取值
- `VARCHAR(N)` 校验长度
- `UPPER` / `LOWER` 在写入和更新时规范化
- 复合 UNIQUE/PRIMARY KEY 目前是 CHECK 语义，没有复合 B+ 树

### JSON TABLE（JSON 引擎）

```sql
CREATE JSON TABLE user_setting
PROTOTYPE {
    user_id: BIGINT REQUIRED PRIMARY KEY,
    view: { size: INT, lang: TEXT },
    items: OBJECT ARRAY { sku: TEXT, qty: INT }
}
ALLOW EXTRA;

INSERT INTO user_setting(user_id, $)
VALUES (1, '{"user_id":1,"view":{"size":2},"items":[{"sku":"A","qty":1}]}');

SELECT user_setting.$.view.size
FROM user_setting
WHERE user_id = 1;

-- 把每个文档的 items 摊平成行（相关 JSON_TABLE）
SELECT u.user_id, jt.sku, jt.qty
FROM user_setting u,
     JSON_TABLE(u.$, '$.items[*]'
       COLUMNS (sku TEXT PATH '$.sku', qty INT PATH '$.qty')) jt;

-- 路径索引（等值/数值范围会下推）
CREATE INDEX user_setting_items ON user_setting ($.items[*]);

-- 版本 CAS：版本不匹配返回 0 行
UPDATE user_setting SET $ = '…' WHERE user_id = 1 AND __version = 1;
```

支持：

- 独立 JSON 引擎（`main.jb` + `J*.wal`），JSONB 二进制值（`$` 即整篇文档）
- 独立 KV 引擎（`kv.nm` append-only AOF）与 FIFO 队列引擎（`main.mq` + `F*.wal`）
- 原型校验：`REQUIRED`/`DEFAULT`/`ALLOW EXTRA`/标量与嵌套类型，`INSERT` 与 `UPDATE` 都强制
- 嵌套与数组下标路径、`JSON_TABLE`（相关展开、LEFT JOIN、JSONB 列）
- 路径索引（`$.a`、`$.a.b`、`$.a[0]`、`$.items[*]`），等值与数值范围下推
- `ALTER JSON TABLE ... MODIFY PROTOTYPE ADD/MODIFY/DROP`，带存量文档迁移
- 版本 CAS（隐藏列 `__version`）、批量写、删除后在关闭时自动压缩

限制：对象数组不再建隐藏子表（用 `JSON_TABLE`）；无倒排/唯一索引；不做压缩；
JSON 集合不支持显式事务（单文档原子）；CLI/Web 目前只能通过 SQL 访问 JSON 表，
列表/导出/浏览支持仍在补齐（见 [CLI](docs/tools.md)、[Web](docs/web.md)）。

### 口令函数

```sql
SELECT MD5('abc');
SELECT SHA1('abc');
SELECT PASSWD('123456');

SELECT * FROM account
WHERE name = 'eglic' AND passwd = PASSWD('123456');
```

`PASSWD` 使用数据库级 `@@password_salt` 做带盐 SHA-256 摘要。

该变量在 Web 和 `database/sql` 中返回 16 个星号，只有 CLI 显示明文。

另外提供：

```text
nss_cipher_generate([len])   默认 12 位，4..64 位
nss_cipher_evaluate(str)     估算猜测熵 E（bit，两位小数）
```

以及 JSON 构造/修改函数：

```text
json_new_object / json_object_set / json_object_unset
json_new_array / json_array_push / json_array_pop / json_array_shift
```

## CHECKPOINT 与 WAL

```sql
CHECKPOINT;
```

或：

```bash
./nss-nemo checkpoint ./data/mydb
```

checkpoint 刷新 state/header/master，写 checkpoint 记录并截断安全 WAL；不重写表页，也不压缩删除空间。压缩使用 `VACUUM`。

## 外部 SQLite

将只读 SQLite 文件放在数据库目录下，打开后作为外部 schema：

```text
region.db      -> region schema
inventory.db   -> inventory schema
```

简单单表 SELECT 的投影、WHERE、ORDER BY、LIMIT/OFFSET 会下推到 SQLite；复杂查询可能回退到物化。

## 当前边界

- 单进程、本地目录；默认独占锁，多进程不能同时打开。
- 表级 CHECK 解析但暂不执行；列级 CHECK 有效。
- `VALUES` 中的标量子查询暂不支持。
- `INSERT ... DEFAULT VALUES` 不支持。
- 没有存储过程；不支持连接级或过程式 `IF ... ELSE`，只有 `CASE` 表达式。
- 没有复合索引；复合唯一性为 CHECK 语义。
- JSON 集合不支持显式事务（单文档原子）；CLI/Web 的列表、导出与浏览支持仍在补齐。
- ENUM/SEQUENCE 当前是数据库级，不是 schema 级。
- 不提供 Python 绑定/C ABI。
- 不建议直接承载生产数据。

完整待办见 [SQL 待办](docs/sql-todo.md)。

## 文档

| 文档 | 内容 |
| --- | --- |
| [架构](docs/architecture.md) | 分层、存储、事务与 WAL |
| [编码规范](docs/encoding.md) | 页/记录/值/WAL/B+ 树的字节级布局 |
| [SQL 参考](docs/sql.md) | 语句、表达式与限制 |
| [类型参考](docs/types.md) | 类型面、长度上限与引擎归属 |
| [CLI](docs/tools.md) | 命令、Shell、导入导出 |
| [函数](docs/functions.md) | 聚合、窗口、JSON、口令函数 |
| [兼容性](docs/compatibility.md) | 格式版本、API 边界与升级规则 |
| [性能](docs/performance.md) | 本机读写基线与测量方法 |
| [Web](docs/web.md) | 页面、查询历史、探活与关闭 |
| [SQL 待办](docs/sql-todo.md) | 已知未实现/受限能力 |
| [实现来源](docs/provenance.md) | 独立实现与来源声明 |
| [JSON 引擎](docs/json-engine.md) | 文档格式、chunk 存储、路径索引、恢复与阶段进度 |

## 许可

MIT，见 [LICENSE](LICENSE)。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 0.4 | 自有格式、粗粒度行存储、B+ 树与稀疏写路径 |
| 2026-12-07 | 0.4 | CLI/Web 合并主线，移除 Python 绑定与旧分支 |
| 2026-12-08 | 0.4 | SQLite 只读下推、CHECKPOINT、state v7、ENUM、JSON TABLE |
| 2026-12-08 | 0.4 | metadata 虚拟 schema、SQL Shell、口令盐与哈希函数、Web 帮助/高亮 |
