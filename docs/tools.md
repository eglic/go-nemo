# nss-nemo 命令行工具

读者是使用 `nss-nemo` 排查数据、导入导出或做本地维护的开发者与运维人员。本文记录当前 CLI 的用法、边界与开发进展；SQL 语法见[SQL 参考](sql.md)，函数见[函数参考](functions.md)，存储设计见[架构](architecture.md)。

## 适用对象与前置条件

工具面向单进程本地使用，不提供多用户并发或远程服务。使用前需要：

- Go1.27 及以上，能够构建本仓库。
- 对目标数据库目录有读写权限。
- 没有其他进程同时写同一个数据库目录；CLI 不是多进程协调器。

## 构建

在仓库根目录执行：

```bash
go build -o nss-nemo ./cmd/nss-nemo
go test ./...
```

Windows 产物为 `nss-nemo.exe`。当前 CLI 在 `features/CLI` 分支开发，远端同名分支可获取。

## 数据库路径

| 写法 | 含义 |
| --- | --- |
| `mydb` | `<当前目录>/.nemo/mydb` |
| `./data/mydb` | 显式目录路径 |
| `file:./data/mydb` | 去掉前缀后按目录路径 |
| `nss-nemo://./data/mydb` | 去掉前缀后按目录路径 |

裸名字会落到当前目录的 `.nemo` 下；路径含 `/` 或 `\` 时按路径处理。数据库不存在时打开操作会创建空库，执行 `dump`、`info` 前应确认目标正确。

## 快速开始

```bash
./nss-nemo mydb
./nss-nemo -c "SELECT 1" mydb
./nss-nemo -f schema.sql mydb
./nss-nemo dump mydb --ddl -o schema.sql
./nss-nemo load mydb --table users --csv users.csv --header
```

## 命令参考

### shell

不带子命令时进入交互 shell。命令从 stdin 读取，支持多语句；输出为简单表格。

| 选项或命令 | 说明 |
| --- | --- |
| `-c SQL` | 执行 SQL 后退出；可包含多条语句 |
| `-f file` | 执行 SQL 文件后退出 |
| `--bail` | 脚本遇错即停，默认 true |
| `.tables` | 列出表 |
| `.schema` | 输出当前 schema DDL |
| `.version` | 输出版本 |
| `.help` | 输出帮助 |
| `.quit`、`.exit` | 退出 |

stdin 不是终端时按脚本模式读取全部输入。当前没有 readline 行编辑与多行续行，长语句建议放进 `-f` 文件。

### dump

| 用法 | 说明 |
| --- | --- |
| `dump <db> --ddl [-o file]` | 导出 schema、序列、表、索引与视图 |
| `dump <db> --data --table T --format sql [-o file]` | 导出数据 SQL，`BEGIN`、每 128 行多值 INSERT、`COMMIT` |
| `dump <db> --data --table T --format csv [--header] [-o file]` | 导出 CSV |
| `-o -` | 输出到 stdout，也是默认值 |

DDL 导出会跳过内部隐藏唯一索引。当前 `PRIMARY KEY`/`AUTOINCREMENT` 在重开数据库后会从 Catalog 丢失，因此导出的 DDL 暂时不能恢复这两个标志；代码中已标记 `TODO(mainline)`。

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
- `checkpoint <db>` 在独占锁下刷新数据与 WAL；存在活跃事务时会失败。

### archive 与 extract

```bash
nss-nemo archive <db> [-o out.nmz]
nss-nemo extract out.nmz -o <dir> [--force]
```

`archive` 以独占锁打开数据库、先 checkpoint，再把 `data.nm` 和全部 sidecar（`meta.json`、`constraints.json`、`index_roots.json`、`row_ids.json`、`version_roots.json`，存在才打包）写入 zip（deflate level 5）。`wal/`、`master.nm` 和 `lock` 不打包。默认文件名 `<db>-v<contentVersion>-<sha8>.nmz`，`-o` 可指定路径。

manifest 记录格式版本、引擎版本、content version、database id、页大小、数据大小与 sha256，并为每个 entry 记录大小与 sha256。`extract` 在写目标目录前逐个校验，校验失败不落盘；目标目录非空需 `--force`。解包后重建空 `wal/`，按 manifest 版本和解包后的 `data.nm` 重写 `meta.json` 指纹，避免 mtime 变化误增版本。

归档必须 extract 后才能由引擎打开；引擎不接受 `.nmz` 作为数据库目录。

### 事务

CLI 拦截 `BEGIN`、`COMMIT`、`ROLLBACK` 并驱动引擎事务；`SAVEPOINT` 等语句在事务内交给引擎。DDL 不参与事务。脚本失败退出时，未提交事务会在进程结束前回滚。

### 尚未实现

| 命令 | 状态 |
| --- | --- |
| `archive` | 可用；打包 data.nm 与全部 sidecar |
| `extract` | 可用；逐 entry 校验 sha256，`--force` 覆盖非空目录 |
| `vacuum` | 明确报未实现，退出码 3；等增量存储/空闲页回收 |
| `web` | 未实现，下一步 |

## 开发进展

当前分支为 `features/CLI`，骨架提交为 `754ef9e`。骨架状态：

| 能力 | 状态 | 说明 |
| --- | --- | --- |
| shell、`-c`、`-f`、stdin | 可用 | 基础交互与脚本 |
| 事务控制 | 可用 | CLI 拦截 BEGIN/COMMIT/ROLLBACK |
| `dump --ddl` | 可用 | PK/AUTOINCREMENT 待主线修复 |
| `dump --data` SQL/CSV | 可用 | 128 行批量、CSV header |
| `load` CSV | 可用 | header、null、batch |
| `info`、`checkpoint` | 可用 | `info` 支持 `.nmz` 不解压列目录 |
| `archive`、`extract` | 可用 | zip + sidecar + manifest，逐 entry sha256 校验 |
| `vacuum` | 占位 | 退出码 3，不静默别名 checkpoint |
| readline、多行编辑 | 未实现 | 后续接入纯 Go readline |
| `web` | 未开始 | 按计划后置 |
| `Tx.InsertRows` | 待主线 | 用于多 batch 原子导入 |
| PK/AUTOINCREMENT 持久化 | 待主线 | 影响 DDL 回放；format v3 正在处理 |

已知验证：`go test ./...` 与 `go vet` 通过；已冒烟验证 shell、dump SQL/CSV、SQL 回放、CSV 导入、事务回滚/提交、info 与 checkpoint。

## 已知限制

- 无行编辑、多行续行与语法高亮；交互体验有限。
- `dump --ddl` 暂时不能恢复主键与自增。
- `load` 多 batch 非原子；`--batch 0` 可整文件一次写入。
- 复杂类型（ARRAY、DICT、JSON 等）在 CSV 中按文本处理，回读能力有限。
- 没有 web；单文件备份用 `archive`，整目录备份仍可 `checkpoint` 后复制。
- `.nmz` 归档必须先 extract，不能直接作为数据库目录打开。
- CLI 不是多进程锁服务，不能替代 engine 的并发约束。

## 回滚方式

SQL 脚本用 `BEGIN`/`COMMIT` 包裹；失败时执行 `ROLLBACK`。CLI 退出会回滚未提交事务。

导入失败时，已提交 batch 不会自动撤销；需要整文件原子时使用 `--batch 0`，或先导入临时表再切换。

DDL 失败或需要回退时，使用 checkpoint 后的目录副本恢复；不要只复制 `data.nm`，`wal/`、`master.nm` 与 `constraints.json` 也需要保留。

## 常见问题

| 现象 | 处理 |
| --- | --- |
| `command not found` | 用 `go build -o nss-nemo ./cmd/nss-nemo` 或加 `./` 前缀 |
| `database is locked` | 另一个进程持有锁；退出对方进程或换数据库 |
| `unexpected trailing token` | 当前引擎语法限制，拆成单条语句或用 `-f` |
| `load` 列数不匹配 | 检查 `--header`、`--null` 与表列顺序 |
| dump 后主键丢失 | 主键持久化尚未修复，见开发进展 |

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 0.2 | 新增 archive/extract/归档 info/vacuum 占位；archive 纳入全部 sidecar |
| 2026-12-07 | 0.1 | 新增 CLI 工具文档与开发进展 |
