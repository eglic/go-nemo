# nemo

[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

nemo 是用 Go 实现的嵌入式关系型数据库。

它作为库链接进 Go 应用，不启动独立数据库服务；自带 SQL Shell、Web 控制台和自有磁盘格式。

> 仓库名仍为 `nss-nemo`；可执行文件名与程序内显示名统一为 **nemo**。

> 当前为 0.4 开发线（发布标签 v0.4.1），0.5 的脚本数据层底座与 KV 表引擎已落地；SQL 可见版本仍为
> `nemo/0.4.0`，尚未随发布标签更新。不建议直接承载生产数据。

## 特性

| 能力 | 说明 |
| --- | --- |
| SQL | DDL、DML、JOIN、聚合、窗口、集合运算、UPSERT、RETURNING；`STARTSWITH` / `ENDSWITH` |
| 事务 | 快照隔离、savepoint；先写 WAL 再发布 |
| 存储 | NEMO 表：自有 8KB 页格式 `main.nm`，单行须放进一个表页（约 8KB，超出报错）；JSON 引擎：`main.jb` + 文档 chunk 链；FIFO 引擎：`main.mq`（默认 1KB 页）+ 队列；KV 表引擎：`main.kv` 多表 AOF |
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

go build -o nemo ./cmd/nemo
./nemo --create ./data/mydb
./nemo ./data/mydb
```

进入 SQL Shell：

```text
nemo[nss.main]>
type .help for commands, .quit to exit
```

Shell 支持 readline：方向键、历史记录、`Ctrl+U`、`Ctrl+D` 退出。

### Web 控制台

```bash
./nemo web ./data/mydb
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

模板和 assets 由 `cmd/nemo/web` 内的 `go:embed` 打入二进制；`--dev` 可从磁盘加载开发目录。仓库根 `web/assets/` 为发布镜像，其它项目 import 库包不会打包资源。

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
main.kv           # 可选，KV 表引擎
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
- KV 表引擎（`main.kv` 多表 AOF）与 FIFO 队列引擎（`main.mq` + `F*.wal`）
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
./nemo checkpoint ./data/mydb
```

checkpoint 刷新 state/header/master，写 checkpoint 记录并截断安全 WAL；不重写表页，也不压缩删除空间。压缩使用 `VACUUM`。

## 外部 SQLite

将只读 SQLite 文件放在数据库目录下，打开后作为外部 schema：

```text
region.db      -> region schema
inventory.db   -> inventory schema
```

简单单表 SELECT 的投影、WHERE、ORDER BY、LIMIT/OFFSET 会下推到 SQLite；复杂查询可能回退到物化。

## 当前边界（0.4 冻结）

- 单进程、本地目录；默认独占锁，多进程不能同时打开。
- 表级 CHECK 解析但暂不执行；列级 CHECK 有效。`VALUES` 中的标量子查询与 `INSERT ... DEFAULT VALUES` 不支持。
- 没有存储过程；不支持连接级或过程式 `IF ... ELSE`，只有 `CASE` 表达式。函数 DDL 只有元数据，SQL 函数不执行；全局 Go builtin 已登记 master。
- 复合索引至少需要最左等值前缀，无前缀范围仍走扫描；复合唯一性为 CHECK 语义。
- `master.ms` 是完整快照 WAL，不是逐操作 WAL。archive 按扩展名扫描，可能误收同目录同名文件。
- LOG 复杂 SELECT 仍物化，只有简单时间/分页下推；LOG segment bitmap / 前缀索引未做。
- 跨引擎移动明确不支持；FIFO 表仍限 main schema；NEMO 不同 schema 的同名裸表仍受旧格式守卫拒绝。
- WAL / checkpoint / page cache 未进一步下沉。显式事务 INSERT 唯一性仍走全表键集，批量 INSERT 树查找未批量化。
- JSON 集合不支持显式事务（单文档原子）；CLI/Web 的列表、导出与浏览支持仍在补齐。
- ENUM/SEQUENCE 当前是数据库级，不是 schema 级。
- 不提供 Python 绑定 / C ABI；不建议直接承载生产数据。

SQL 层未实现与受限能力见 [SQL 待办](docs/sql-todo.md)。开发线与验收状态见下节。

## 开发状态与路线图

版本线：0.4 已冻结并发布 v0.4.1；0.5 侧重脚本数据层底座与 KV 引擎。
0.4 不承诺旧库/旧格式迁移，删除重建优先；跨引擎表移动、表分区不在范围。

### 0.4 已完成

- 多 space 架构（Phase 1–5）：`SpaceRef` / `TableRef` / `SpaceManager`，路由由 `Table.pf` 承载；NEMO / JSON / FIFO 各自独立 catalog / WAL / checkpoint，VACUUM 与恢复按 space；空间稳定 ID 不复用，删除前做全空检查。
- LOG 引擎：AOF + segment 标记、隐藏 `__timestamp` / `__seq`、ROTATE 同文件与跨 space 分批可重入、archive 链与部分复制检测；50 万 / 100 万行压测通过。
- master.ms：MST1 v1 二进制、`M*.wal` 快照追加 + checkpoint，tables / types / sequences / functions 注册表 payload v2；DDL version 递增，master 与 space 文件做过 DDL 原子性崩溃注入。
- SQLite 挂载：默认 2、上限 12、0 关闭；独立内存 schema + external space，只读下推，REMOUNT 刷新。
- SQL 规则：CREATE / DROP / ALTER / FORMAT SPACE|TABLESPACE，CREATE SCHEMA ... INTO ... SPACE，DDL 全空定义与 FORMAT 物理重建统一。
- 归档与运维：archive v8 动态收集 `.ms/.nm/.jb/.mq/.lg/.kv`，master/local catalog 校验与 orphan 告警，Web 空间页 / `.spaces` / `info` 统计。
- 性能与验收：页缓存按引擎字节预算、复合索引最左前缀下推、B+ 树增量维护、JSON slab / 紧凑编码 v3；`go test -race`、fuzz、崩溃注入每轮验证，基线见 [性能](docs/performance.md)。

### 0.5 进行中

- 脚本数据层底座（nss-nemo 侧）：`nemo.cnf`（软链跟随、参数覆盖、archive 解引用）、`nemo.Runtime`（每目录共享 engine、引用计数、串行执行器、逻辑连接）、Managed `database/sql` driver、`exclusive` 维护驱动均已落地；nss status 已展示 `nemo.runtime.*` 指标。连接参数 / 池上限由用户直接维护数据库目录下的 `nemo.cnf`，nss.cnf 不自动覆盖。
- KV 表引擎：`main.kv` 多表 AOF（PUT / DEL / DELPREFIX / TRUNCATE、TTL、重启回放、archive）、`__key/__val/__ttl` 投影、DICT 路径更新、垃圾比例自动 Compaction、`KV_FSYNC_GATE` / `KV_GARBAGE_PERCENT` 配置均已落地；`IN MEMORY` 与用户二级索引按决策不做。`__key` 支持 `STARTSWITH` / `ENDSWITH`。

### 0.5 backlog（不阻塞 0.4）

- WAL / checkpoint / page cache 下沉；LOG segment bitmap 与前缀索引。
- 空间改名 / 迁移；显式事务 INSERT 唯一性 pending 键集、批量 INSERT 树查找批量化、DELETE / 大批量提交成本。
- 索引-only 扫描、复合索引无前缀范围、缓存内存上限。

仓库内不维护临时 TODO 清单；路线图与边界归并到本节，SQL 细节留在 `docs/sql-todo.md`。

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
| 2026-12-09 | 0.4.1 | 0.4 收口验收：50 万行基准、崩溃注入、fuzz、多 space 回归；发布标签 v0.4.1 |

## 交接状态（2026-12-15）

本仓本周重点：环境变量/配置名改用 `nss-core/consts/nemo.go`，实际环境变量字符串未变；测试通过。

跨仓最近完成：
- nss-lua CLI 已迁到 nss-script：nss 主仓删除 `cmd/nss-lua`，Makefile/build.sh 移除 nss-lua/nss-luaw；Lua 工具以 `nss-script/cmd/nss-lua` 为准。
- `nss-core/consts` 已增加 `nss.go` / `solo.go` / `httpd.go` / `nemo.go` / `script.go`；常量统一 `NSS_/SOLO_/HTTPD_/NEMO_/SCRIPT_` 前缀，环境变量用 `*_ENV_*`，默认值用 `*_DEFAULT_*`，各仓环境变量已改引用。
- `nss-core/cache` 定义 Driver/Table/Array 抽象；`nss-core/cache/valkey` 为 go-redis 实现；`nss-script/lib/valkey` 为脚本直连与句柄绑定；`nss-script/lib/nss` 只保留 cache/database 模拟层；`nss-broker/cache` 保持原实现，未迁移。
- `Result.Meta` 已改为强类型结构体，结构化 JSON 输出，不再兼容旧扁平 key，也不接受未知 meta；`consts/result_meta.go` 和 `HTTPD_META_*` 已删除。
- nss-script 的 `op.Result.Meta` 同步强类型化；删除通用 `res.meta` / `ok(fail)` 的 meta 参数，新增显式 `res.render/template/status/location/content_type/content_disposition/audit/token`；脚本 `r.meta` 为结构化 table；HTTP JSON 结果 meta 按强类型解码。
- nss-httpd render 测试已适配；nss 主仓 conformance 的旧 C-03 规则已移除；`result/meta.md` 已更新。
- nss 主仓 gardenhost 已改用 `nss-script/lib/valkey`，移除旧 `NSSInstanceQueue` 适配；`go build ./...` 通过。
- `nss-lua web` 已有 `--with-valkey-host/port/user/pass`（环境变量 `NSS_VALKEY_*`，默认 `127.0.0.1`/`6379`/`redis`/空）；`--with-session` 仍在评估，未实现。

验证状态：
- `nss-core` / `nss-script` / `nss-httpd`: `go test ./... -count=1` 通过。
- `nss-nemo` / `nss-conf` / `nss-broker` / `nss`: `go build ./...` 通过；nss 的 `cmd/nss-ci`、`cmd/nss-vbs`、`cmd/nss-npy` 测试通过。
- 已知未解决：`nss` 全量测试中 `internal/units/script-unit` 的 `TestUnitResourcesNSSNamespace` / `TestUnitResourcesWithoutValkey` 失败；测试脚本仍使用已删除的 `nss.pool.database/cache/queue`，需改为当前 `nss.database` / `nss.cache` 契约或重写测试。

明天优先 / 待拍板：
1. 修 `internal/units/script-unit` 两个测试，跑通 nss 全量测试。
2. 评审并实现 `nss-core/httpd/session`：Session 强类型（建议 Key/ACLID/Name/CreatedAt/ExpiresAt，不用 map）；Manager 建议提供 `NewKey() (SessionKey, error)`、`Load(ctx, key) (*Session, error)`、`Save(ctx, *Session) error`、`Delete(ctx, key) error`；`impl` 提供 HostFileSessionManager（建议目录 per-key 文件，避免单文件跨进程丢写）和 InMemorySessionManager；`nss-lua` 加 `--with-session=<path>` 并注入 `web.session`。
3. session 落地前需拍板：Session 字段范围；HostFile 路径是目录还是单文件；Cookie/HTTP 绑定由谁负责；HostServices 用可选接口注入；是否迁移 `nss/cmd/nss/auth/local.go` 的旧 session。
4. 重新构建并发布 `nss-lua` 到 `D:\Programs\GNU\bin`（当前安装版停留在 f879fe3，早于 consts/强类型 meta 变更）。
5. 旧文档中仍有扁平 meta key/旧 `nss.pool` 示例的地方，后续逐批同步；代码已不兼容旧协议。

