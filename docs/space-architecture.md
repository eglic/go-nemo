# 多 Space 架构设计（0.4）

状态：**架构冻结；Phase 1 路由骨架、Phase 2 NemoSpace 已实现，仍单 space。**本文只定抽象和边界，不描述当前补丁式实现。
表分区、跨引擎表移动不在范围内。

## 1. 目标

一个逻辑数据库可以包含多个物理 tablespace，每个 space 绑定一个引擎和一个文件；
逻辑 schema 与物理 space 解耦；所有引擎都通过同一套表路由访问。

不变量：

1. 一张表只属于一个 space；不存在一张表跨文件；
2. schema 是逻辑命名空间，可以跨多个 space；
3. 一个 space 文件可以承载多个 schema；
4. 不同引擎不共用文件；
5. 所有表解析先经过 master，再到 space；
6. 每个 space 一个引擎实例，不存在全局单 `d.pf`/`d.jsonEng`；
7. NEMO 多 space 使用**单一全局 WAL**，支持跨 space 事务/JOIN；
8. JSON/FIFO 不参与 NEMO 事务；
9. archive/checkpoint/VACUUM 以 space 为单位遍历；
10. 不做旧库迁移，不做跨引擎表移动。

## 2. 当前实现的差距

现状：

- NEMO 只有 `DB.pf` 一个 `PagedFile`，表、索引、页、WAL、checkpoint 都绑定它；
- JSON/FIFO 各一个全局实例；
- master 有 tablespace/table 记录，但执行器没有按它路由；
- 自定义 space 只有 LOG ROTATE 真正创建文件；
- 表定义在 master 与引擎本地 catalog 有重复，缺少统一校验。

本设计完成后，上述“单实例”假设全部移除。

## 3. 对象模型

```text
Space {
  id          SpaceID
  engine      nemo|json|fifo|log|...
  name        string
  file        string
  page_size   int
  builtin     bool
  state       active|empty|...
}

TableRef {
  object_id   uint64
  schema      string
  name        string
  engine      EngineKind
  space_id    SpaceID
  local_id    uint64
  version     uint64
}
```

- `TableRef` 是逻辑权威，存在 master.ms；
- `local_id` 是 space 文件内物理对象 ID；
- `schema` 只在 master，engine 本地 catalog 不依赖 schema 名；
- 表名/schema 重命名只改 master，不动物理对象。

## 4. 分层

```text
SQL / planner
   ↓ tableRouter
SpaceManager ── SpaceHandle ── Engine
   ↓
master.ms（逻辑）
   ↓
各 space 文件（物理 catalog + 数据）
```

### SpaceManager

- 启动时从 master 载入 Space 列表；
- 按需打开 space 文件；
- 缓存 `SpaceID -> SpaceHandle`；
- 统一关闭、checkpoint、vacuum、archive；
- 文件存在性/引擎 magic/页大小校验。

### SpaceHandle

```go
type SpaceHandle struct {
    ID     SpaceID
    Info   Space
    Engine EngineKind
    // NEMO: pf *PagedFile, wal cursor, local catalog
    // JSON/FIFO: engine instance
}
```

### tableRouter

```go
func (d *DB) ResolveTable(schema, name string) (TableRef, error)
func (d *DB) SpaceFor(ref TableRef) (*SpaceHandle, error)
```

所有 DDL/DML/查询必须走 `ResolveTable`，禁止直接 `d.pf` 或 `d.jsonEng`。

## 5. NEMO 多 space

### 5.1 物理布局

```text
master.ms
main.nm          builtin NEMO space
ts2.nm           custom NEMO space
wal/
  N00000001.wal  # 单一全局 NEMO WAL
```

每个 NEMO space 文件：

- header；
- 本地物理 catalog：表根、索引根、空闲位图；
- 表记录页；
- 每表独立的 B+ 树根/索引根；
- 不存 schema 名，只存 `object_id`/`local_id`。

### 5.2 全局 WAL

WAL 记录增加 `space_id`：

```text
TxnBegin(txid)
PageImage(txid, space_id, page_id, before, after)
TxnCommit(txid)
TxnAbort(txid)
```

- 一个事务可以修改多个 NEMO space；
- page image 按 `space_id` 路由到对应 `PagedFile`；
- commit 一次 fsync；
- 崩溃恢复扫描一个 WAL，按 space 重放/回滚；
- 每个 space header 记录自己的 LSN；全局 checkpoint LSN 在 master/全局位置；
- 不允许每个 space 单独 commit，也不允许“先提交 A 再提交 B”。

### 5.3 页缓存

缓存键从 `pageID` 改为：

```text
(spaceID, pageID)
```

页缓存、脏页表、free page bitmap 都按 space 隔离。

### 5.4 事务与 MVCC

- 事务快照仍是 DB 级；
- 行版本链在表级，不跨 space；
- 写集按 space 分组，但统一提交；
- 跨 space JOIN 走 tableRouter，读取各 space 的同一快照；
- 跨 space 写必须全部成功或全部回滚；
- DDL 的 master 提交与 NEMO 页提交分开：先保证物理对象隐藏创建，再提交 master，最后激活。

### 5.5 checkpoint / recovery / VACUUM

- checkpoint：遍历所有 NEMO space，刷脏页、写各自 header，再写全局 checkpoint 记录；
- recovery：一个 WAL 扫描器，按 space 分发 redo/undo；
- VACUUM：按 space 独立重建；不跨 space 合并；
- archive：master + 全部 space 文件。

## 6. JSON / FIFO 多 space

- 每个 space 一个 `jsonEngine` / `fifoEngine` 实例；
- 每个实例有自己的文件、WAL、catalog；
- 一个 space 文件可承载多个 schema；schema 只在 master；
- 查询/INSERT/DROP 通过 tableRouter 找到实例；
- JSON/FIFO 不参与 NEMO 事务，也不跨引擎 JOIN；
- 同一个 space 内多个 schema 的表共享该引擎实例；
- 以后新增表引擎沿用同一模型：一个 space 一个文件、一个实例、可承载多 schema。

## 7. DDL 规则

```sql
CREATE NEMO TABLE t (...) IN NEMO SPACE ts2;
CREATE JSON TABLE c ...   IN JSON SPACE ts3;
CREATE FIFO TABLE q (...) IN FIFO SPACE ts4;
```

规则：

- `table.engine == space.engine`，否则拒绝；
- 不写 `IN` 时使用 schema 的对应引擎默认 space；
- schema 默认 space 必须存在且引擎匹配；
- 一个 space 可以承载多个 schema；
- 一张表不能跨 space；
- `DROP/ALTER SPACE` 仍只允许空 space；
- 跨引擎表移动明确不支持；
- 表分区不在本设计范围。

## 8. 打开与一致性

启动流程：

1. 读 `master.ms` + M*.wal；
2. 校验 space 文件存在、引擎 magic、页大小；
3. 按需打开 space；
4. 校验每个 `TableRef` 的 `object_id/local_id`；
5. 建立 tableRouter；
6. 执行 NEMO 全局 WAL 恢复；
7. 构建页缓存/row window。

冲突处理：

- master 有表、本地没有：报错，不自动建；
- 本地有表、master 没有：标记 orphan，启动 GC；
- object_id 不一致：拒绝打开，要求人工修复；
- 同名表跨引擎：由 master 唯一键 `(schema,name)` 拒绝；
- 同名 space：由 `(engine,name)` 唯一键拒绝。

## 9. 归档

archive 必须：

- 包含 `master.ms`；
- 包含所有 space 文件（默认、自定义、LOG archive）；
- 不包含 `wal/`、`lock`；
- extract 后按 master 重建 SpaceManager；
- 外部 SQLite `.db` 不打包，部署时单独提供。

## 10. 实施阶段

### Phase 0：架构（本文）

- 冻结对象模型、路由、WAL 规则；
- 不改代码。

### Phase 1：路由骨架

- master TableRef 完整化；
- SpaceManager、tableRouter；
- 仍只有默认 space，行为不变；
- 全量回归通过。

当前：`ResolveTable` / `ResolveQualifiedTable` / `Spaces()` 已实现，`LocalID` 暂用 object_id 占位；
尚未接 read/write 路由。

### Phase 2：NEMO 单 space 拆分

- `d.pf` 从 DB 移到 `NemoSpace`；✅
- 页/WAL/checkpoint 参数化；WAL 仍在 DB，下一阶段处理；
- 仍一个 space，行为不变；
- 崩溃恢复测试通过。

### Phase 3：NEMO 多 space + 全局 WAL

- WAL space_id；✅ 页图载荷已带 SpaceID（仍单 space）
- NemoSpace 文件物化/SpaceManager.OpenNemoSpace；✅ 仍只支持空自定义空间
- 多 space 表路由/提交/恢复仍待做；
- 多 PagedFile；
- 跨 space 事务/JOIN；
- DDL `IN SPACE`；
- recovery/checkpoint/VACUUM。

### Phase 4：JSON/FIFO 多 space

- 每 space 引擎实例；
- tableRouter 路由；
- 多 schema/space 测试。

### Phase 5：工具与运维

- archive 动态 space；
- Web 空间页；
- CLI `.spaces`；
- 冲突校验、orphan GC；
- 文档和压测。

## 11. 决策记录

| 决策 | 结论 |
| :-- | :-- |
| NEMO 多 space WAL | 单一全局 WAL + space_id |
| master 与本地 catalog | master 逻辑权威，本地物理自描述 |
| 跨 space NEMO 事务/JOIN | 必须支持 |
| JSON/FIFO 一 space 多 schema | 允许 |
| 新表引擎 space 模型 | 同一模型：一 space 一文件一实例，可多 schema |
| 跨引擎表移动 | 不支持 |
| 表分区 | 不在范围 |
| 旧库迁移 | 不做，删除重建 |
