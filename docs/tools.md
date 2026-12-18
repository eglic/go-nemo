# nss-nemo 命令行工具

读者是使用 `nemo` 排查数据、导入导出或做本地维护的开发者与运维人员。本文记录 CLI 的用法、边界与开发进展；SQL 语法见[SQL 参考](sql.md)，函数见[函数参考](functions.md)，存储设计见[架构](architecture.md)。

## 适用对象与前置条件

工具面向单进程本地使用，不提供多用户并发或远程服务。使用前需要：

- Go1.27 及以上，能够构建本仓库。
- 对目标数据库目录有读写权限。
- 没有其他进程同时写同一个数据库目录；CLI 不是多进程协调器。

## 构建

在仓库根目录执行：

```bash
go build -o nemo ./cmd/nemo
go test ./cmd/nemo
```

Windows 产物为 `nemo.exe`。CLI 已合并到 master 0.4 线。

## 数据库路径

| 写法 | 含义 |
| --- | --- |
| `mydb` | `<当前目录>/.nemo/mydb` |
| `./data/mydb` | 显式目录路径 |
| `file:./data/mydb` | 去掉前缀后按目录路径 |
| `nss-nemo://./data/mydb` | 去掉前缀后按目录路径 |
| `nss-nemo://./data/mydb?NemoPageSize=8192&JsonPageSize=1536&FifoPageSize=1024` | 目录 + 创建时页大小选项 |

页大小选项只在 `main.nm` / `main.jb` / `main.mq` **首次创建**时生效，之后以文件 header 为准；
新建库时指定 `JsonPageSize` 会立即建出空的 `main.jb` 把页大小固定下来，后续会话无需再传。
可选项大小写不敏感，范围 512..65536；未知选项直接报错。例子：

```bash
nemo "nss-nemo://D:/data/mydb?NemoPageSize=8192&JsonPageSize=2048" --create
nemo -c "SELECT @@nemo_page_size, @@json_page_size" D:/data/mydb
```

裸名字会落到当前目录的 `.nemo` 下；路径含 `/` 或 `\` 时按路径处理。数据库目录包含 `main.nm`（NEMO）、`main.jb`（JSON）、`main.mq`（FIFO）、`main.lg`（LOG）、`main.kv`（KV 表 AOF）、自定义 tablespace 文件（`<space>.nm/.jb/.mq/.lg`）、`master.ms`（MST1 注册表 + M WAL）、`master.nm`（32B checkpoint 指针）、`nemo.cnf`（数据库参数）、`wal/`、`lock`，以及可选的 `*.db` 外部只读 SQLite 和 `error.log`。WAL 段按引擎前缀命名：NEMO 为 `N*.wal`、JSON 为 `J*.wal`、FIFO 为 `F*.wal`，`lock` 保存占用进程 PID；只读打开同样不能绕过独占锁。

### nemo.cnf

新建数据库时自动生成 `<db>/nemo.cnf`，用于保存数据库级默认参数；已有库没有该文件时按内置默认运行，不自动补写。

- 支持把 `nemo.cnf` 换成软链（Windows symlink/junction、Linux/macOS symlink），读取时按平台语义跟随；链接断开/目标不存在会报错，不静默回退。
- 语法是 nemo 自己的最小块/键值语法：`nemo { nemo_page_size : 8192; pool { max_active : 32 } }`；支持 `#`/`//` 注释、`:` 或 `=`，未知键报错；`page_size` 旧键不再识别。
- 优先级：内置默认 < `nemo.cnf` < 连接参数/OpenOptions；页大小最终以数据文件 header 为准。
- 可配置：页大小（创建期）、`auto_mount_sqlite`、`row_window_capacity`、`persist_versions`、池参数 `max_active`/`acquire_timeout`/`hold_timeout`/`tx_timeout`、KV 的 `kv_garbage_percent`（1..99，默认 50）。
- `auto_mount_sqlite` 每次打开按 `nemo.cnf` 的值生效（设置 0 即不自动挂载 SQLite）；显式 `OpenOptions` 优先；默认值 2。
- 进程级 `NEMO_CACHE_SIZE`/`JSON_CACHE_SIZE`/`FIFO_CACHE_SIZE` 仍走环境变量，不进入 nemo.cnf。
- `archive` 会把 `nemo.cnf` 解引用后按普通文件打入归档；恢复后是本地配置副本，不保留原软链。

`.db` 文件会在打开时自动挂载为同名 schema，例如 `region.db` 提供 `region.region_a`。文件必须满足：扩展名 `.db`、不以 `.` 开头、不是 SQL 关键字，且不是 `main/public/master/meta/metadata/data/catalog/volumn/volume/user/role`。外部 schema 只读（SQL 写入被拒绝），挂载在打开数据库时完成；`.db` 文件的写入由 SQLite
driver/应用自己负责，改完用 `remount`（或重新打开数据库）刷新表/列与行缓存。表在首次查询时物化。

### 按引擎迁移

0.4 起表归属与 space 登记在 `master.ms`，单个引擎文件不再是“完整库”：只搬 `main.nm` 会得到一个没有表定义的空库。整库迁移请用 `archive`/`extract`；确实要按引擎搬移时必须连注册表一起带：

| 想迁移 | 复制内容 | 说明 |
| :-- | :-- | :-- |
| 单个引擎 | 引擎文件 + `master.ms` + `master.nm` + 对应 `wal/<前缀>*.wal` | 注册表会残留其它引擎的 space/表登记，需确认这些文件缺失可接受 |
| 整个目录 | `archive`/`extract` | 唯一受支持的整库迁移路径，manifest 校验所有成员 |

`master.ms` 是 MST1 逻辑注册表（spaces/schemas/tables/log_archives）；32B `NEMOMCP1` 记录在 `master.nm`，只保存**最近 checkpoint 的 begin LSN**：

- 复制 WAL 时必须同时复制 `master.nm`，否则 NEMO recovery 会从最早段开始重放（页 LSN 幂等，通常仍能恢复，但更慢）；
- 缺 `master.ms` 会丢掉表定义，只复制引擎文件得到的是空库；
- `archive`/`extract` **包含** `master.ms` 与 `master.nm`（两者都匹配归档扩展名），extract 后可直接打开；
- JSON/FIFO 没有各自的 checkpoint 指针文件，`J*.wal`/`F*.wal` 自身携带提交信息。

注意：

- 必须在源库完全关闭后复制；运行中复制会得到撕裂页/WAL。干净关闭后 WAL 为空，只需复制 `.nm`；
- 复制 `wal/` 时必须带匹配前缀的段（NEMO `N*`、JSON `J*`），其它引擎的段不要混入；
- 页大小随各自文件 header 走，目标库另一个引擎的页大小可以不同；
- 两个引擎没有跨引擎事务；只搬一个引擎时，另一引擎的数据/目录不存在是预期行为（如只搬 JSON 时 NEMO 表为空）；
- 整库迁移优先用 `archive`/`extract`（manifest 会校验两个文件），手工按引擎复制属于开发期操作。

## 页缓存与内存

每个引擎的页缓存按字节预算配置，进程启动时从环境变量读取一次，运行期只读：

| 变量 | 默认 | 范围 | 说明 |
| :-- | ---: | :-- | :-- |
| `NEMO_CACHE_SIZE` | 16MiB | 1MiB–64MiB | NEMO 数据/索引页 |
| `JSON_CACHE_SIZE` | 16MiB | 1MiB–64MiB | JSON 文档与路径索引页 |
| `FIFO_CACHE_SIZE` | 4MiB | 1MiB–64MiB | FIFO 队列页 |
| LOG | 不使用页缓存 | — | append-only 帧文件，依赖 OS 页缓存与 segment 裁剪 |

值可写字节数或 `K`/`KiB`/`M`/`MiB`/`G`/`GiB` 后缀；按文件页大小换算成页数并 clamp 到
`[64, 4096]`。每个 space 文件独立预算；多 space 时按引擎变量各自分配，总内存需自行规划。

## 快速开始

```bash
./nemo --create mydb
./nemo -c "SELECT 1" mydb
./nemo -f schema.sql mydb
./nemo dump mydb --ddl -o schema.sql
./nemo load mydb --table users --csv users.csv --header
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
| `.enums [prefix]` | 按前缀列出枚举，输出大小写模式、枚举说明、取值及取值注释 |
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
| `dump <db> --ddl [-o file]` | 导出自定义 space、schema、序列、表、索引与视图；支持 NEMO/JSON/FIFO/LOG 表；自定义 space 的表带 `IN <engine> SPACE` |
| `dump <db> --data --table T --format sql [-o file]` | 导出数据 SQL，`BEGIN`、每 128 行多值 INSERT、`COMMIT`（LOG 表不带事务，且只保留可见列） |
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

- `info <db>` 输出路径、引擎版本、content version、`main.nm`/`main.jb`/`main.mq`/`main.lg`/`master.ms` 大小、WAL 段数、schema/table/view/index/sequence 数量；另给每个 space 的 `tables=`/`bytes=` 与 `log_archive_issues`。
- `info <file.nmz>` 不解压归档，列出 manifest 与 entry 数；不要求目标目录可写。
- `remount <db> [schema]` 重新打开外部 SQLite 挂载（schema 省略=全部）：重读表/列并替换缓存；
  外部文件由 SQLite driver/应用写入，改完先 remount 再查询。
- `check <db>` 只检查不改库：orphan object、master 有但本地缺失的 LOG archive 逐条打印，
  有问题返回非零；开库时同样会跑一次并记录到进程全局 `StartupHealth()`。
- `checkpoint <db>` 在独占锁下刷新 state、索引根、free bitmap 与 header、写 `master.nm` 指针并截断安全 WAL；SQL 也可执行 `CHECKPOINT`。存在活跃事务时失败。`master.ms` 由 DDL 独立原子写入。
- `info` 会显示外部 SQLite schema 和表的数量；外部表不参与 checkpoint 或 dump DDL。
- `checkpoint` 不再重写表页，也不压缩删除后的空间；需要压缩时执行 `vacuum`。

### archive 与 extract

```bash
nemo archive <db> [-o out.nmz]
nemo extract out.nmz -o <dir> [--force]
```

`archive` 以独占锁打开数据库、先 checkpoint，然后只收 master 登记的成员：`master.ms`、`master.nm`、全部 tablespace 文件（默认与自定义）和 LOG archive 文件，写入 zip（deflate level 5）。同目录里未登记的文件即使带引擎扩展名也不入档（`stray.nm` 之类的残留不会污染归档）。`wal/` 和 `lock` 不打包；各引擎元数据仍在各自文件内，逻辑注册表在 `master.ms`。默认文件名 `<db>-v<contentVersion>-<sha8>.nmz`，`-o` 可指定路径。

manifest 记录格式版本、引擎版本、content version、database id、页大小、数据大小与 sha256，并为 entry 记录大小与 sha256。`extract` 在写目标目录前逐个校验，校验失败不落盘；目标目录非空需 `--force`。解包后重建空 `wal/`，不写 `meta.json`。

归档必须 extract 后才能由引擎打开；引擎不接受 `.nmz` 作为数据库目录。外部 `.db` 文件
不进归档，需要在部署时单独放到数据库目录（打开时按扩展名自动挂载为同名 schema）。

### vacuum

`vacuum <db>` 以独占锁打开数据库，调用 `DB.Vacuum`：NEMO 全表重写 + 尾页回收；JSON/FIFO 默认完整重建（`--full=false` 只做快速回收）。`--engine nemo|json|fifo` 可只整理一个引擎；FIFO 只支持离线。普通 `checkpoint` 不做压缩。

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

设置持久化在 `main.nm` header；关闭后失败事件不再写日志。只读打开时不能修改该开关。

### 事务

CLI 拦截 `BEGIN`、`COMMIT`、`ROLLBACK` 并驱动引擎事务；`SAVEPOINT` 等语句在事务内交给引擎。DDL 不参与事务。脚本失败退出时，未提交事务会在进程结束前回滚。

### web

`nemo web <db>` 启动本地 Web 控制台，参数与页面见 [Web 控制台](web.md)。`--version` 输出引擎版本、版权和源码地址。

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
| `archive`、`extract` | 可用 | 只打包 main.nm，zip + manifest + sha256 |
| `vacuum` | 可用 | 全表压缩并 checkpoint |
| 外部 SQLite schema | 可用 | `*.db` 只读挂载，名称受限，不支持热插拔 |
| `@@ERROR_LOG` / error.log | 可用 | 数据库级持久开关，只记失败 |
| readline | 已实现 | 方向键、历史、`Ctrl+U`；无多行续行 |
| `web` | 可用 | 页面、查询历史与只读控制 |
| `Tx.InsertRows` | 待主线 | 用于多 batch 原子导入 |

已知验证：`go test ./cmd/nemo`、`go test ./...` 通过；已冒烟验证 shell、dump SQL/CSV、SQL 回放、CSV 导入、事务回滚/提交、archive/extract、info 与 vacuum。

## 已知限制

- 无行编辑、多行续行与语法高亮；交互体验有限。
- `load` 多 batch 非原子；`--batch 0` 可整文件一次写入。
- 复杂类型（ARRAY、DICT、JSON 等）在 CSV 中按文本处理，回读能力有限。
- CLI 不是多进程锁服务，不能替代 engine 的并发约束。
- `archive` 只打包 `main.nm`，归档前必须 checkpoint；WAL 中未 checkpoint 的尾部不进入归档。

## 回滚方式

SQL 脚本用 `BEGIN`/`COMMIT` 包裹；失败时执行 `ROLLBACK`。CLI 退出会回滚未提交事务。

导入失败时，已提交 batch 不会自动撤销；需要整文件原子时使用 `--batch 0`，或先导入临时表再切换。

DDL 失败或需要回退时，使用 checkpoint 后的目录副本恢复；整个数据库目录包含引擎文件、`master.ms`、`master.nm` 与 `wal/`，不要只复制 `main.nm` 而丢掉注册表或 WAL。

## 常见问题

| 现象 | 处理 |
| --- | --- |
| `command not found` | 用 `go build -o nemo ./cmd/nemo` 或加 `./` 前缀 |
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

## FIFO 队列在 CLI 下的现状

| 命令 | 现状 | 说明 |
| --- | --- | --- |
| 连接串 `FifoPageSize=` / `@@fifo_page_size` | ✅ | 新建 `main.mq` 时生效 |
| `.tables` | ✅ | 队列带 ` (fifo)` 后缀 |
| `info` | ✅ | 输出 `main.mq` 大小与 `fifo_queues` |
| `dump --ddl` | ✅ | `CREATE FIFO TABLE ...` |
| `dump --data --table` | ✅ | 按 seq 输出 INSERT，可回灌 |
| `archive` / `extract` | ✅ | 成员含 `main.mq`，当前格式 v8 |
| `vacuum` | ⚠ | 仅离线规划中：`vacuum --engine fifo`；在线 SQL `VACUUM FIFO` 拒绝 |
| 只读打开 | ✅ | `--readonly` 可浏览，POP/INSERT 被拒 |

## JSON 表（JSON 引擎）在 CLI 下的现状

SQL 层面 JSON 表与普通表一样：`-c`/`-f` 里可直接 `CREATE JSON TABLE`、`INSERT ... $`、`SELECT $`、`UPDATE/DELETE`、`JSON_TABLE`、`CREATE INDEX ... ($.path)`、`WHERE __version = n` 的 CAS。JSONB 结果按 JSON 文本输出。

| 工具/命令 | 现状 | 说明 |
| --- | --- | --- |
| `-c` / `-f` / 交互 SQL | ✅ | 与普通 SQL 相同 |
| `.tables` | ✅ | 列出 NEMO 表与 main schema 下的 JSON 集合（JSON 条目带 ` (json)` 后缀） |
| `info` | ✅ | 输出 `main.jb`/`main.mq` 大小、`json_tables`、`fifo_queues` 计数 |
| `dump --ddl` | ✅ | 输出 `CREATE JSON TABLE ... PROTOTYPE`（保留 VARCHAR(N) 等原始类型拼写）、`ALLOW EXTRA` 与 JSON 路径索引 |
| `dump --data --table <JSON集合>` | ✅ | 生成 `INSERT INTO <表> ($) VALUES (...)`（不包 `BEGIN`，JSON 集合不支持显式事务） |
| `archive` / `extract` | ✅ | 归档成员包含 `master.ms`/`main.jb`/`main.mq`/`main.lg`/`main.kv`，格式版本 8；v2-v7 旧归档仍可解 |
| `vacuum` | ✅ | 统一 DB.Vacuum：`--engine nemo/json/fifo`、`--full`（默认 true）；FIFO 仅离线 |
| `dump --data --format csv` | ⚠ | 走 `Scan`，列为“原型字段 + `$`”，适合查看；不保证 CSV 能原样回灌 |
| 备份 | ✅ | `archive` 已包含 JSON 数据；停机复制整个目录仍然最稳 |

已知取舍：JSON 数据 dump 使用 `$` 文档（`__id`/`__version` 恢复后重置，文档里的业务 id 字段保留）；JSON DDL dump 只覆盖原型与索引，不输出 NEMO 的 ENUM/SEQUENCE（JSON 原型不依赖它们）。
