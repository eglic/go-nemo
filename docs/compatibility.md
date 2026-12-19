# 兼容性与升级边界

读者是准备把 nss-nemo 接进应用、或评估数据迁移风险的开发者。本文说明当前版本承诺什么、不承诺什么，以及格式或 API 发生不兼容变化时如何识别。

## 当前基线

当前开发线为 0.4。项目使用自有磁盘格式，不再读取或写出外部参考引擎、nemo-py 的完整格式；旧版 Go 格式也不保证可打开。0.4 的数据库目录包含：

```text
main.nm
main.jb
main.mq
main.lg
<space>.<ext>
master.ms
master.nm
wal/
lock
```

NEMO 此前的 JSON sidecar 已并入 `main.nm`（JSON 引擎自己的数据在 `main.jb`），不再生成 `constraints.json`、`index_roots.json`、`row_ids.json`、`version_roots.json` 或 `meta.json`。

当前 state 版本为 12，保存 COMMENT、VARCHAR 长度、复合唯一/主键、全局 ENUM（含大小写模式、说明、逐值注释与稳定 case ID）和 JSON TABLE 原型。普通表不允许 `JSON`/`JSONB` 列，`INTERVAL` 只能作为表达式/函数结果。WAL 段名自 0.4 起带引擎前缀（NEMO 为 `N*.wal`）；不含前缀的旧段不再被读取，升级前应先 `checkpoint` 或按重建处理。

## 承诺范围

| 范围 | 当前承诺 |
| --- | --- |
| Go API | `database/sql` 驱动入口；公开方法与错误类型按 0.x 版本演进 |
| SQL | 文档列出的语法与类型；JSON TABLE/ENUM/复合 CHECK 见 SQL 参考 |
| 磁盘格式 | 当前 state v8；只保证当前开发线，旧库按重建处理 |
| 崩溃恢复 | WAL、checkpoint、约束、索引根和 content version 的现有测试矩阵 |
| Python | 不提供；主线已移除 Python 绑定与 C ABI |

项目处于 0.x，没有 1.0 格式稳定性承诺。版本号中的 minor 变化可能带来磁盘或 API 不兼容；出现不兼容时以 Git tag 和变更日志为准，不提供自动迁移器。

## 已验证

- `main.nm` 重开后从记录头恢复行 ID，并恢复主键/UNIQUE/DEFAULT、CHECK/FK、索引根和 content version。
- WAL 回放、checkpoint、崩溃恢复和 free page 复用有测试。
- 数据库目录关闭后不产生 JSON sidecar。
- 并发读写与 `-race` 通过现有测试。

验证范围是当前仓库的 Go 测试与单机场景，不代表所有文件系统、所有崩溃时序或所有 SQL 组合。

## 不承诺

- 读取 0.3 或更早的 Go 数据库；旧库需要用旧二进制导出后重灌。
- 读取或写出 外部参考引擎 的完整格式；页字节可能相似，但 state、索引、约束和版本日志不保证互操作。
- Python 绑定；主线不提供 CPython 调用接口。
- 跨平台数据库目录直接拷贝后的行为；路径、锁和 fsync 语义按本机文件系统测试。

## 升级规则

1. 读取 `@@engine_version` 与 `@@content_version` 识别库版本。
2. 备份时停止写入，执行 `checkpoint`，再复制整个数据库目录。
3. 跨 minor 升级前先在副本上打开并跑校验查询；不要直接覆盖生产目录。
4. 发生不兼容时保留旧二进制和旧目录，按变更日志重灌，而不是尝试手工改 `main.nm`。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 1.0 | 重写兼容性文档：移除 外部 承诺，改为自有格式/API 边界 |
| 2026-12-08 | 0.4 | state v7；JSON TABLE、ENUM、复合约束与 SQLite 只读下推 |
| 2026-12-09 | 0.4 | state v8：`ARRAY(SUBTYPE,LEN)` 声明与元素类型；数组字面量 `[1,2,3]`；WAL 段名带引擎前缀（`N*`）；NEMO 表拒绝 TEXT/BLOB/JSON/JSONB 并限制声明长度 |
| 2026-12-09 | 0.4 | JSON 引擎 P1：`main.jb` + `J*.wal`、文档编解码 v1、chunk/DocRef、集合目录 JSC1、CRUD 与 SQL 表面；`CREATE JSON TABLE` 不再创建 NEMO 隐藏子表 |
| 2026-12-09 | 0.4 | JSON 路径索引（`CREATE INDEX ... ON coll ($.path)`）与等值规划器下推；JSC1 目录 v2 |
| 2026-12-09 | 0.4 | JSON 文档编码 v2（32B 标量槽、字符串余量）与原地 patch；v1 文档只读兼容 |
| 2026-12-09 | 0.4 | JSONB 成为一等二进制值：JSON 函数不再做文本往返；JSONB 不能隐式写入文本/标量列（显式 CAST 除外） |
| 2026-12-09 | 0.4 | 旧 `JSON` 类型并入 `JSONB`（`JSON` 关键字成为别名），删除传统 JSON 节点编码；`TypeJSON` 常量移除 |
| 2026-12-09 | 0.4 | `JSON_TABLE` 表函数取代 JSON TABLE 隐藏子表（`<table>__<field>`） |
| 2026-12-09 | 0.4 | JSON 版本 CAS：虚拟表暴露 `__version`，`UPDATE/DELETE ... WHERE __version = n` 原子校验 |
| 2026-12-09 | 0.4 | JSON 批量写 API 与 WAL 组提交；SQL INSERT/UPDATE/DELETE 按语句单次提交 |
| 2026-12-09 | 0.4 | JSON 原型校验补全（$ 插入/UPDATE/嵌套/类型）；SELECT * 隐藏 __id/__version；metadata.columns 列出 JSON 原型字段 |
| 2026-12-09 | 0.4 | JSON_TABLE 支持相关（lateral）源与 LEFT JOIN 展开 |
| 2026-12-09 | 0.4 | JSON WAL 运行时截断：提交后删除已 checkpoint 的旧段（`walMaxSegmentSize` 改为可测试变量） |
| 2026-12-09 | 0.4 | JSON 崩溃恢复补 undo：先倒序回滚未提交页图、再正序重放已提交组；新增真实硬杀恢复测试 |
| 2026-12-09 | 0.4 | B+ 树删除合并（空页摘除/根折叠）与 JSON 集合 Compact/关闭时自动重建 |
| 2026-12-09 | 0.4 | JSON 并发读写安全：延迟回收、瞬态读重试、读/写 RWMutex；Close 先回收再持久化空闲位图 |
| 2026-12-09 | 0.4 | ALTER JSON TABLE 支持 ADD/MODIFY/DROP，带存量文档迁移与不兼容回退 |
| 2026-12-10 | 0.4 | JSON 引擎只读打开：只读页文件 + 读取目录/文档；WAL 待恢复时拒绝只读 |
| 2026-12-10 | 0.4 | JSON 路径索引支持 UNIQUE（JSC1 v3）；字符串等值/范围下推；整文档 flate 压缩块（PageType=8） |
| 2026-12-11 | 0.4 | JSON 共享 slab 页（PageType=9）：动态桶、多文档一页、桶内原地 patch；JSC1 v4 带 bucket heads |
| 2026-12-11 | 0.4 | JSON 文档编码 v3：紧凑标量（null/bool 1B、int/double 8B），v1/v2 只读；同长标量原地 patch |
| 2026-12-11 | 0.4 | NST1 v10：索引元数据支持复合列；复合 PRIMARY KEY 自动建隐藏唯一索引（等值规划下推） |
| 2026-12-10 | 0.4 | 库级页大小：连接串 `NemoPageSize`/`JsonPageSize` 创建时生效；新增只读 `@@nemo_page_size`/`@@json_page_size` |
| 2026-12-10 | 0.4 | 新增 FIFO 引擎（`main.mq` + `F*.wal`，默认 1KB 页，`FifoPageSize`、`@@fifo_page_size`）；归档格式 v4 |
| 2026-12-10 | 0.4 | FIFO 表支持 `CAPACITY`（默认 10000）与 `DELAY`（默认 3s，0..3600），FSC1 升 v2 |
| 2026-12-10 | 0.4 | FIFO 支持 `CLAIM/ACK/FAIL/FAILED/RETRY`、`LEASE/RETRY/FAIL_ACTION` 与 `INSERT RETURNING`，FSC1 升 v3 |
| 2026-12-10 | 0.4 | 新增 KV 表引擎（`main.kv`、`CREATE KV TABLE`、CRUD）；归档格式 v5 |
| 2026-12-10 | 0.4 | 默认文件改为 main.nm/main.jb/main.mq/main.lg；master.ms 为 MST1 二进制 + M*.wal；archive v8 |
| 2026-12-10 | 0.4 | VACUUM 统一入口：SQL `VACUUM [FULL] [engine]`、CLI `--engine/--full`；JSON/FIFO 完整重建 |
| 2026-12-18 | 0.4 | `nemo.cnf` 的 `page_size` 更名为 `nemo_page_size`；`auto_mount_sqlite` 每次打开按 `nemo.cnf`/显式 OpenOptions 生效，默认 2 |
| 2026-12-18 | 0.4 | MST1 v4：space 元数据增加 comment；`CREATE NEMO/JSON/FIFO/LOG SPACE` 支持 `IF NOT EXISTS` 与 `COMMENT` |
