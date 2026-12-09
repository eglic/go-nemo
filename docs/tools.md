# nss-nemo 命令行工具

读者是使用 `nss-nemo` 排查数据、导入导出或做本地维护的开发者与运维人员。本文记录 CLI 的用法、边界与开发进展；SQL 语法见[SQL 参考](sql.md)，函数见[函数参考](functions.md)，存储设计见[架构](architecture.md)。

## 适用对象与前置条件

工具面向单进程本地使用，不提供多用户并发或远程服务。使用前需要：

- Go1.27 及以上，能够构建本仓库。
- 对目标数据库目录有读写权限。
- 没有其他进程同时写同一个数据库目录；CLI 不是多进程协调器。

## 构建

在仓库根目录执行：

```bash
go build -o nss-nemo ./cmd/nss-nemo
go test ./internal/cli
```

Windows 产物为 `nss-nemo.exe`。CLI 已合并到 master 0.4 线。

## 数据库路径

| 写法 | 含义 |
| --- | --- |
| `mydb` | `<当前目录>/.nemo/mydb` |
| `./data/mydb` | 显式目录路径 |
| `file:./data/mydb` | 去掉前缀后按目录路径 |
| `nss-nemo://./data/mydb` | 去掉前缀后按目录路径 |

裸名字会落到当前目录的 `.nemo` 下；路径含 `/` 或 `\` 时按路径处理。数据库目录包含 `data.nm`、`json.nm`（JSON 引擎）、`wal/`、`lock`，以及可选的 `*.db` 外部只读 SQLite 和 `error.log`。WAL 段按引擎前缀命名：NEMO 为 `N*.wal`、JSON 为 `J*.wal`（KV 规划 `K*`），`lock` 保存占用进程 PID；只读打开同样不能绕过独占锁。

`.db` 文件会在打开时自动挂载为同名 schema，例如 `region.db` 提供 `region.region_a`。文件必须满足：扩展名 `.db`、不以 `.` 开头、不是 SQL 关键字，且不是 `main/public/master/meta/metadata/data/catalog/volumn/volume/user/role`。外部 schema 只读，不支持热插拔，表在首次查询时物化。

## 快速开始

```bash
./nss-nemo --create mydb
./nss-nemo -c "SELECT 1" mydb
./nss-nemo -f schema.sql mydb
./nss-nemo dump mydb --ddl -o schema.sql
./nss-nemo load mydb --table users --csv users.csv --header
```

## 命令参考

### shell

不带子命令时进入交互 shell。数据库必须已存在；`--create` 允许在不存在时创建。`-c`/`-f` 不做隐式创建，库不存在直接报错。命令从 stdin 读取，支持多语句；输出为简单表格。

| 选项或命令 | 说明 |
| --- | --- |
| `-c SQL` | 执行 SQL 后退出；可包含多条语句 |
| `-f file` | 执行 SQL 文件后退出 |
| `--create` | 仅交互 shell：数据库不存在时创建 |
| `--bail` | 脚本遇错即停，默认 true |
| `.schemas` | 列出 schema（含 metadata 和外部挂载） |
| `.use [schema]` | 切换当前 schema；省略参数回到 main |
| `.tables [prefix]` | 列出当前 schema 下匹配前缀的表 |
| `.enums [prefix]` | 列出枚举 |
| `.sequences [prefix]` | 列出序列 |
| `.views [prefix]` | 列出当前 schema 视图 |
| `.functions [prefix]` | 列出内置函数 |
| `.mounts` | 列出外部挂载（当前为 SQLite） |
| `.version` | 输出版本 |
| `.help` | 输出 SQL shell 命令帮助 |
| `.quit`、`.exit`、`Ctrl+D` | 退出 |

交互提示符为 `nemo[<数据库名>.<schema>]>`，例如 `nemo[nss.main]>`。交互模式使用 readline：方向键、历史、`Ctrl+U`、`Ctrl+D`；stdin 不是终端时按脚本模式读取全部输入（长语句建议放进 `-f` 文件）。

### dump

| 用法 | 说明 |
| --- | --- |
| `dump <db> --ddl [-o file]` | 导出 schema、序列、表、索引与视图 |
| `dump <db> --data --table T --format sql [-o file]` | 导出数据 SQL，`BEGIN`、每 128 行多值 INSERT、`COMMIT` |
| `dump <db> --data --table T --format csv [--header] [-o file]` | 导出 CSV |
| `-o -` | 输出到 stdout，也是默认值 |

DDL 导出会跳过内部隐藏唯一索引和外部 SQLite schema。主键、复合 UNIQUE/PRIMARY KEY、NOT NULL、DEFAULT、CHECK/FK、COMMENT、VARCHAR 长度、全局 ENUM 和 JSON TABLE 原型随 state 持久化，重开后可恢复。视图 SQL 仍按文本导出，复杂表达式可能丢失原始括号风格。

### load

`load <db> --table T --csv file [--header] [--null '\N'] [--batch 500]`

- 表必须已存在，列名按表定义匹配。
- 无 `--header` 时按表列顺序读入；有 header 时按列名映射，且 header 必须覆盖表的全部列。
- `--null` 指定 NULL 单元格，默认 `\N`。
- `--batch` 控制每次 `InsertRows` 的行数；默认 500。
- 多 batch 目前不是整文件原子；需要整文件原子时用 `--batch 0` 一次写入。

CSV 值先按文本读入，再由引擎按列类型转换。日期时间列使用引擎的整数/时间函数表示，ISO 文本列转换不保证。

### info 与 checkpoint

- `info <db>` 输出路径、引擎版本、content version、`data.nm` 大小、WAL 段数、schema/table/view/index/sequence 数量。
- `info <file.nmz>` 不解压归档，列出 manifest 与 entry 数；不要求目标目录可写。
- `checkpoint <db>` 在独占锁下刷新 state、索引根、free bitmap 与 header，写 `master.nm` 并截断安全 WAL；SQL 也可执行 `CHECKPOINT`。存在活跃事务时失败。
- `info` 会显示外部 SQLite schema 和表的数量；外部表不参与 checkpoint 或 dump DDL。
- `checkpoint` 不再重写表页，也不压缩删除后的空间；需要压缩时执行 `vacuum`。

### archive 与 extract

```bash
nss-nemo archive <db> [-o out.nmz]
nss-nemo extract out.nmz -o <dir> [--force]
```

`archive` 以独占锁打开数据库、先 checkpoint，再把 `data.nm` 写入 zip（deflate level 5）。`wal/`、`master.nm` 和 `lock` 不打包；所有元数据已经在 `data.nm` 内。默认文件名 `<db>-v<contentVersion>-<sha8>.nmz`，`-o` 可指定路径。

manifest 记录格式版本、引擎版本、content version、database id、页大小、数据大小与 sha256，并为 entry 记录大小与 sha256。`extract` 在写目标目录前逐个校验，校验失败不落盘；目标目录非空需 `--force`。解包后重建空 `wal/`，不写 `meta.json`。

归档必须 extract 后才能由引擎打开；引擎不接受 `.nmz` 作为数据库目录。外部 `.db` 文件需要在部署时单独放到数据库目录。

### vacuum

`vacuum <db>` 以独占锁打开数据库，执行全表重写和尾页回收，然后写 checkpoint。它等价于 SQL `VACUUM`，用于删除或 TRUNCATE 后回收空间。普通 `checkpoint` 不做压缩。

### 错误日志与系统变量

错误日志固定为 `<db>/error.log`，只记录失败事件，默认开启。每行格式：

```text
时间 , 来源 , 操作 , 错误类型 , 消息
```

来源为 `shell`、`web`、`driver` 或 `engine`（直接使用引擎 API）。SQL 可以控制：

```sql
SET @@ERROR_LOG = OFF;
SET @@ERROR_LOG = ON;
SELECT @@ERROR_LOG;
```

设置持久化在 `data.nm` header；关闭后失败事件不再写日志。只读打开时不能修改该开关。

### 事务

CLI 拦截 `BEGIN`、`COMMIT`、`ROLLBACK` 并驱动引擎事务；`SAVEPOINT` 等语句在事务内交给引擎。DDL 不参与事务。脚本失败退出时，未提交事务会在进程结束前回滚。

### web

`nss-nemo web <db>` 启动本地 Web 控制台，参数与页面见 [Web 控制台](web.md)。`--version` 输出引擎版本、版权和源码地址。

## 开发进展

CLI 已合并到主线 0.4。当前状态：

| 能力 | 状态 | 说明 |
| --- | --- | --- |
| shell、`-c`、`-f`、stdin | 可用 | 基础交互与脚本 |
| 事务控制 | 可用 | CLI 拦截 BEGIN/COMMIT/ROLLBACK |
| `dump --ddl` | 可用 | 主键/复合约束/COMMENT/ENUM/JSON 原型随 state 持久化 |
| `dump --data` SQL/CSV | 可用 | 128 行批量、CSV header |
| `load` CSV | 可用 | header、null、batch |
| `info`、`checkpoint` | 可用 | archive info；checkpoint 只写元数据 |
| `archive`、`extract` | 可用 | 只打包 data.nm，zip + manifest + sha256 |
| `vacuum` | 可用 | 全表压缩并 checkpoint |
| 外部 SQLite schema | 可用 | `*.db` 只读挂载，名称受限，不支持热插拔 |
| `@@ERROR_LOG` / error.log | 可用 | 数据库级持久开关，只记失败 |
| readline | 已实现 | 方向键、历史、`Ctrl+U`；无多行续行 |
| `web` | 可用 | 页面、查询历史与只读控制 |
| `Tx.InsertRows` | 待主线 | 用于多 batch 原子导入 |

已知验证：`go test ./internal/cli`、`go test ./...` 通过；已冒烟验证 shell、dump SQL/CSV、SQL 回放、CSV 导入、事务回滚/提交、archive/extract、info 与 vacuum。

## 已知限制

- 无行编辑、多行续行与语法高亮；交互体验有限。
- `load` 多 batch 非原子；`--batch 0` 可整文件一次写入。
- 复杂类型（ARRAY、DICT、JSON 等）在 CSV 中按文本处理，回读能力有限。
- CLI 不是多进程锁服务，不能替代 engine 的并发约束。
- `archive` 只打包 `data.nm`，归档前必须 checkpoint；WAL 中未 checkpoint 的尾部不进入归档。

## 回滚方式

SQL 脚本用 `BEGIN`/`COMMIT` 包裹；失败时执行 `ROLLBACK`。CLI 退出会回滚未提交事务。

导入失败时，已提交 batch 不会自动撤销；需要整文件原子时使用 `--batch 0`，或先导入临时表再切换。

DDL 失败或需要回退时，使用 checkpoint 后的目录副本恢复；整个数据库目录包含 `data.nm`、`wal/` 和可能的 `master.nm`，不要只复制 `data.nm` 而丢掉 WAL。

## 常见问题

| 现象 | 处理 |
| --- | --- |
| `command not found` | 用 `go build -o nss-nemo ./cmd/nss-nemo` 或加 `./` 前缀 |
| `database is locked` | 另一个进程持有锁；退出对方进程或换数据库 |
| `unexpected trailing token` | 当前引擎语法限制，拆成单条语句或用 `-f` |
| `load` 列数不匹配 | 检查 `--header`、`--null` 与表列顺序 |
| archive 后缺少 region 表 | 把对应 `.db` 文件单独放回数据库目录；archive 不打包外部文件 |
| 第二个进程打不开 | 数据库目录默认独占进程锁；关闭原进程再看 `lock` |

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 0.4 | 合并 master 0.4 线；CLI/Web 合并主线、Python 绑定移除 |
| 2026-12-08 | 0.4 | state v7、CHECKPOINT、SQLite 下推、ENUM、JSON TABLE |

## JSON 表（JSON 引擎）在 CLI 下的现状

SQL 层面 JSON 表完全可用：`-c`/`-f` 里直接 `CREATE JSON TABLE`、`INSERT ... $`、`SELECT $`、`UPDATE/DELETE`、`JSON_TABLE`、`CREATE INDEX ... ($.path)`、`WHERE __version = n` 的 CAS 都可以。

需要注意的特别之处：

| 工具/命令 | 现状 | 说明 |
| --- | --- | --- |
| `-c` / `-f` / 交互 SQL | ✅ | 与普通 SQL 相同；JSONB 结果按 JSON 文本输出 |
| `.tables` | ⚠ 只列 NEMO 表 | JSON 集合用 `SELECT table_name FROM metadata.tables WHERE engine = 'json'` |
| `.schemas` / `.enums` / `.sequences` | ✅ | 元数据来自 NEMO catalog；JSON 集合不参与 schema |
| `info` | ⚠ | `tables:` 计数不含 JSON 集合；`data.nm` 大小不包含 `json.nm` |
| `dump --ddl` | ❌ 不含 JSON 表 | 目前遍历 NEMO catalog；JSON 原型尚未生成 DDL |
| `dump --data --table <JSON集合>` | ❌ 报 table does not exist | 数据导出走 NEMO catalog，需用 `SELECT $ FROM ...` 手工导出 |
| `archive` / `extract` | ❌ 只打包 `data.nm` | **JSON 数据不在备份里**；`json.nm` 未纳入 archive 成员 |
| `vacuum` | ⚠ 仅 NEMO | JSON 引擎的压缩靠关闭时自动 Compact 或引擎内置 `Compact()` |
| `load` / `extract` | 依赖 dump SQL | JSON 表无法从当前 dump 恢复 |

因此当前**备份 JSON 数据**的可靠做法是：停机后直接复制整个数据库目录（含 `json.nm`），不要只依赖 `archive`；SQL 恢复需自行导出 `SELECT $` 再 `INSERT INTO ... ($) VALUES (...)`。

规划中的 CLI 适配：`.tables` 标注 engine、`info` 统计 `json.nm` 与 JSON 集合数、`dump --ddl` 输出 `CREATE JSON TABLE ... PROTOTYPE`、`dump --data` 用 `$` 文档生成 INSERT、`archive` 纳入 `json.nm`（归档格式版本升级）。
