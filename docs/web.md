# Web 控制台

读者是本地维护 nss-nemo 数据库、查看表数据和执行查询的开发者。Web 只面向单进程本地使用，不提供登录、多租户或远程服务。

## 启动

```bash
nemo web <db> [--bind 127.0.0.1] [--port 8888] [--readonly] [--prefix <prefix>] [--dev <dir>]
```

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--bind` | `127.0.0.1` | 允许 `0.0.0.0`，但没有认证，开放到非 loopback 前请自行评估风险 |
| `--port` | `8888` | HTTP 端口 |
| `--readonly` | false | 只读打开数据库；查询页拒绝写 SQL |
| `--prefix` | 无 | 所有页面、assets、API 统一加前缀 |
| `--dev` | 无 | 把内嵌的 `web/` 展开到指定目录，并用该目录调试；已有文件不覆盖 |

Web 进程持有数据库的独占锁；同一时间不能有第二个 CLI 或 Web 进程打开同一个数据库。页面和接口只绑定一个 `engine.DB`。

## 页面

| URL | 内容 |
| --- | --- |
| `/` | 首页：引擎、content version、全局变量（含三个页缓存预算）、模式列表、本地/SQLite 图标 |
| `/db/<schema>` | 模式页：默认/其它 space、表列表（引擎 + space）、表注释、ENUM/SEQUENCE |
| `/db/<schema>/<table>` | 表页：字段名称/类型（含 VARCHAR/CHAR/ARRAY 长度）、长度、默认值、自增、唯一、NULL、主键、注释，数据分页；NEMO/JSON/FIFO/LOG 表都可浏览；LOG 表另显示行数/段数/SEGMENT |
| `/enums` | 枚举清单：名称、大小写模式、说明、取值及取值注释 |
| `/query` | 查询页：SQL、结果表格、笔记本 |
| `/events` | error.log 最近 20/50/100/200 条 |
| `/folder` | 数据库目录文件列表；`?path=wal` 可进入子目录 |
| `/help` | 类型、函数、CREATE TABLE / CREATE JSON TABLE 示例；`@@password_salt` 在 Web 展示为星号 |

默认 schema 为 `main`。外部 SQLite 文件 `region.db` 对应 `/db/region`，表 URL 为 `/db/region/region_a`。

页面顶部左侧显示图标、`Nemo` 和当前数据库路径，右侧 `关闭` 按钮会 POST `/api/shutdown`。前端每 5 秒请求 `/api/ping`；请求中断时覆盖显示“服务器已下线”。

## 查询历史

历史记录写在 `<db>/history.xml`：

```xml
<?xml version="1.0" encoding="utf-8"?>
<Notebook>
 <Query ID="1" TM="2026-12-07 20:34:00" TOP="1" N="7" SCHEMA="main"><![CDATA[SELECT ...]]></Query>
</Notebook>
```

- `TOP="1"` 表示置顶，最多 10 条；置顶不会被自动删除或挤出。
- `N` 是执行次数；同一 SQL 再次执行时递增并更新时间。
- 非置顶记录最多 100 条，按 `N` 降序、`TM` 降序排列；新查询在 `N=1` 组内排最前。
- 置顶记录必须先取消置顶才能删除。
- 写文件使用进程内锁和原子 rename；`CDATA` 中的 `]]>` 会拆分转义。

## API

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/ping` | 前端每 5 秒探活，失败显示“服务器已下线” |
| `POST` | `/api/query` | JSON `{"sql":"...","schema":"main"}`，返回列、行、affected |
| `POST` | `/api/history/pin` | 表单 `id`、`top=1/0` |
| `POST` | `/api/history/delete` | 表单 `id`，仅非置顶 |
| `POST` | `/api/shutdown` | 关闭 Web 服务 |

`/api/shutdown` 只接受 POST。`--bind 0.0.0.0` 且没有认证时，任何能连接端口的人都能执行 SQL、关闭服务；这是本地工具的已知边界。

## 目录与只读

Web 不修改外部 SQLite schema；`/db/region/...` 只读。`error.log` 和 `history.xml` 是 Web 运行时文件，不进入 archive。`/folder` 只允许浏览数据库目录及其子目录，`..` 和目录外路径会被拒绝。模式列表、文件列表使用 Font Awesome 图标；Font Awesome 资源从 nss-ui 复制，许可证随资源放在 `web/assets/font/awesome/LICENSE.txt`。

默认使用 `go:embed` 打进二进制的 `web/`，部署时不需要额外目录。`--dev <dir>` 会把内嵌模板和 assets 展开到 `<dir>`（不覆盖已有文件），然后从该目录加载，便于修改后重启调试。当前没有复制 nss-ui 的 GPL 资源，使用项目自带的轻量 CSS。

## JSON 表在 Web 控制台下的现状

| 页面/能力 | 现状 | 说明 |
| --- | --- | --- |
| 查询页 `/query`、`/api/query` | ✅ | JSON 集合的 DDL/DML/JSON_TABLE/CAS 都能执行；JSONB 结果按 JSON 文本展示 |
| 首页统计 | ✅ | 表计数包含 JSON 集合；KV 键数/字节数卡片 |
| 模式页 `/db/main` | ✅ | 列出 JSON 集合，带“JSON 引擎”徽标 |
| 表页 `/db/main/<集合>` | ✅ | 列来自原型（嵌套/对象数组显示为 JSONB，另加 `$` 完整文档列），数据分页可看文档；另展示 JSON 路径索引 |
| 帮助页 `/help` | ✅ | 已包含 CREATE JSON TABLE 示例 |
| `--readonly` | ✅ | JSON 引擎支持只读打开：可列集合、浏览文档与查询；若 J WAL 非空（崩溃遗留）会明确提示先用可写模式打开一次完成恢复 |
| 索引展示 | ✅ | 表页“路径索引”面板列出索引名与路径 |
| JSON 单元格美化 | ✅ | 表格里以 `{`/`[` 开头的单元格自动折叠为 `<details>`，展开显示格式化 JSON（app.js） |
| 大集合分页 | ✅ | 表页对 JSON 集合走 `DB.JSONTablePage`：只读当前页文档，10 万文档 offset 5 万约 48ms；NEMO 表仍用内存扫描 |

Web 对 JSON 集合的浏览能力已补齐：模式/表页、路径索引、pretty 折叠、只读模式。
LOG 表也进入模式页与表页（数据按 `__seq` 分页，含归档链）。
剩余主要是 CSV 回灌与超大集合的分页体验。

## 空间页

`/spaces` 展示 master 注册的 tablespace、关联 schema、表数、页大小、文件大小与状态，
并列出 master 的 LOG archive 记录（源表、归档、space、文件、截止时间）；
外部 SQLite 挂载以 `external/readonly` 行追加显示。
