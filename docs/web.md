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
| `--readonly` | false | 只读打开数据库；查询页拒绝写 SQL，`/api/op/*` 拒绝写操作 |
| `--prefix` | 无 | 所有页面、assets、API 统一加前缀 |
| `--dev` | 无 | 把内嵌的 `cmd/nemo/web/` 展开到指定目录，并用该目录调试；已有文件不覆盖 |

Web 进程持有数据库的独占锁；同一时间不能有第二个 CLI 或 Web 进程打开同一个数据库。页面和接口只绑定一个 `engine.DB`。

## 架构

HTTP 服务按 `nss-core/httpd` 规范装配，模式与 `nss-lua` web 服务一致：

1. `server.NewServer` 创建服务，`DefaultSite()` 提供默认站点；
2. DocRoot 是数据库根目录，只读挂载，**仅用于文件列表页面 `/ui/files`**；数据库文件不允许静态下载；
3. `/assets` 从 `go:embed` 或 `--dev` 目录挂载；
4. 渲染器通过 `Site.GetRender("html")` / `Site.GetRender("json")` 懒取；
5. 所有页面和接口都是 `httpd.Endpoint`，经 `Site.AddNativeHandler` 注册；
6. API 与 UI 都返回 `result.Result`，由 Site 的渲染器统一渲染；
7. 代码按功能分目录：`cmd/nemo/web/ui` 放页面入口，`cmd/nemo/web/api` 放接口入口，每个功能一个 Go 文件。

过滤器按作用域挂载：

| Filter | 作用域 | 用途 |
| --- | --- | --- |
| `FirewallFilter` | 全部请求 | 安全边界 |
| `ReqIDFilter` | `/api` | 写入 `X-Request-Id` 与 `request.id` |
| `TokenFilter` | `/api` | 提取 `X-Token` / `Authorization: Bearer` / Cookie / `?token=` |
| `DocRootGuard` | 全部请求 | 阻止数据库目录被当作静态文件下载 |

`ReqID` 与 `Token` 只提取、不鉴权；当前本地 Web 没有登录与租户隔离。

## 页面路由

| URL | 内容 |
| --- | --- |
| `/` | 首页：引擎、content version、模式列表、表数统计 |
| `/ui/space` | 表空间：空间列表、LOG 归档、创建表空间 |
| `/ui/types/enum` | 全局枚举：清单、点击行右侧抽屉显示取值、创建枚举 |
| `/ui/schemas` | 模式列表、创建模式（默认空间下拉选择，默认 nemo/main 即 main.nm；无需选引擎） |
| `/ui/schemas/<name>` | 模式详情：数据表清单、右侧抽屉创建表、左侧抽屉查看序列 |
| `/ui/tables/<schema>/<table>` | 表结构：列清单、添加/删除/改名列、右侧抽屉显示建表脚本；写操作按目录/表空间/schema 三级只读校验 |
| `/ui/data/<schema>/<table>` | 表数据，按 100 行分页 |
| `/ui/files` | 数据库目录文件列表；DocRoot 的唯一 UI 出口 |
| `/ui/query` | SQL 查询页，执行走 `/api/query` |
| `/ui/help` | 帮助首页：新手引导（对象层级、建表查询示例、页面导航）与专题目录 |
| `/ui/help/<topic>` | 帮助子页：`types`、`config`、`engines`、`functions`、`variables`、`language`、`sql-select`、`sql-space`、`sql-schema`、`sql-table`、`sql-type`、`sql-data`、`sql-misc`、`tools`，每页含语法、示例与边界说明 |

导航栏：首页 / 查询 / 空间 / 模式 / 数据表 / 文件 / 类型 / 帮助。

旧路由全部删除：`/query`、`/spaces`、`/types`、`/vars`、`/folder`、`/events`、`/help`、`/db/*`、`/enums`。这些 URL 现在返回 404。

## API 契约

`/api/op/*` 用于 UI 操控，统一 `POST`，请求体必须是 `Content-Type: application/json`，返回 `result` 信封：

```json
{
  "code": "OK",
  "text": "",
  "data": { "...": "..." },
  "meta": { "mvc": { "render": "json" } }
}
```

失败时 `code` 为 `PARAM`、`ERROR`、`DENY`、`LOST` 等，原因写入 `text`。

页面每 5 秒调用 `GET /api/ping`；仅当信封 `code` 为 `OK` 且 `data.ok` 为 `true` 时显示在线，否则显示「服务器已下线」遮罩。关闭按钮调用 `POST /api/shutdown`，按同一信封判定；请求成功或连接中断后进入离线状态。

| 方法 | 路径 | 请求体 | 说明 |
| --- | --- | --- | --- |
| `GET` | `/api/ping` | — | 探活 |
| `POST` | `/api/shutdown` | — | 关闭 Web 服务 |
| `POST` | `/api/query` | `{"sql":"...","schema":"main"}` | 返回 `columns`、`rows`、`affected` |
| `POST` | `/api/op/space/create` | `engine`、`name`、`page`、`comment` | `CREATE ... SPACE` |
| `POST` | `/api/op/schema/create` | `name`、`engine`、`space` | `CREATE SCHEMA` |
| `POST` | `/api/op/table/create` | `name`、`schema`、`engine`、`space`、`columns`、`comment` | `CREATE TABLE` |
| `POST` | `/api/op/enum/create` | `name`、`values`、`case_mode`、`comment` | `CREATE TYPE ... AS ENUM` |
| `POST` | `/api/op/column/add` | `table`、`column`、`type`、`length`、`nullable`、`default`、`comment` | `ALTER TABLE ... ADD COLUMN` |
| `POST` | `/api/op/column/drop` | `table`、`column` | `ALTER TABLE ... DROP COLUMN` |
| `POST` | `/api/op/column/rename` | `table`、`column`、`new_name` | `ALTER TABLE ... RENAME COLUMN` |
| `POST` | `/api/op/table/ddl` | `{"table":"schema.name"}` | 返回元数据生成的建表脚本 |
| `POST` | `/api/op/sequences` | `{}` | 返回当前 catalog 的序列清单 |

前端交互集中在 `cmd/nemo/web/assets/js/ui-admin.js`：创建表单、列操作、序列/DDL 抽屉、查询执行都通过上述接口提交，不直接写 DOM 到后端路由。

## 查询历史

历史记录写在 `<db>/history.json`，UTF-8 JSON，由标准库 `encoding/json` 读写：

```json
{
  "version": 1,
  "entries": [
    {
      "id": "1",
      "tm": "2026-12-07 20:34:00",
      "top": true,
      "n": 7,
      "schema": "main",
      "sql": "SELECT ..."
    }
  ]
}
```

- `top` 表示置顶，最多 10 条；置顶不会被自动删除或挤出。
- `n` 是执行次数；同一 SQL（同一 schema）再次执行时递增并更新时间。
- 非置顶记录最多 100 条，按 `n` 降序、`tm` 降序排列；新查询在 `n=1` 组内排最前。
- 写文件使用进程内锁和原子 rename；文件在 `--readonly` 模式下仍可写，属于 Web 运行时状态，不与数据库目录的只读保护冲突。
- 查询页列出最近记录；旧的 pin/delete 接口已删除。旧版本留下的 `history.xml` 不再读取，可手工删除。

## 只读、文件与安全

- `/ui/files` 只读浏览数据库目录；`..` 和目录外路径会被拒绝。
- 数据库文件不通过 HTTP 直接下载；`/data.nm`、`/master.nm`、`/nemo.cnf` 等路径返回 404。
- 外部 SQLite schema 只读；Web 不修改外部 SQLite 文件。
- 表结构写操作（列增/删/改名、建表）与前端操作按钮执行三级只读校验：`--readonly` 目录、表空间状态（仅 `active`/`empty` 可写）、schema 只读（外部 SQLite）。命中任一级时按钮隐藏，API 返回 `DENY`。
- `error.log` 和 `history.json` 是 Web 运行时文件，不进入 archive。
- `--bind 0.0.0.0` 且无认证时，任何能连接端口的人都能执行 SQL、调用 `/api/op/*`、关闭服务。这是本地工具的已知边界。

## 开发与资源

默认使用 `go:embed` 打进二进制的 `cmd/nemo/web/`（embed 只服务于 `cmd/nemo`），部署时不需要额外目录。仓库根 `web/assets/` 只是对外发布的资源镜像，不参与 embed。`--dev <dir>` 会把内嵌模板和 assets 展开到 `<dir>`（不覆盖已有文件），然后从该目录加载，便于修改后重启调试。

模板入口包括 `cmd/nemo/web/head.html`、`menu.html`、`foot.html`、`index.html`、`ui/*.html` 与 `ui/help/*.html`；帮助页每个主题一个模板文件，由 `ui/help/side.html` 与 `ui/help/blocks.html` 提供共享片段。资源按 `css/`、`js/`、`font/`、`img/` 分目录：NSS-UI、Font Awesome 与 nss-icon 资源在 `cmd/nemo/web/assets/`，随 `go:embed` 一起发布；许可证随资源放在 `assets/font/awesome/LICENSE.txt` 与 `assets/font/nss/LICENSE.txt`。仓库根 `web/assets/` 与 nss 主仓 `html/assets/` 保持同一目录结构。

## 引擎浏览能力

| 引擎 | 页面 | 说明 |
| --- | --- | --- |
| NEMO | 模式页、表结构页、数据页 | 默认行存引擎，支持事务、索引、WAL |
| JSON | 模式页、表结构页、数据页 | 原型字段投影为列，另加 `$` 完整文档列；路径索引在建表脚本中体现 |
| FIFO | 模式页、表结构页、数据页 | 容量、delay、lease、retry 与失败动作写入表注释 |
| KV | 模式页、表结构页、数据页 | `main.kv` 多表 AOF，内建 `__key`、`__val`、`__ttl` 列 |
| LOG | 模式页、表结构页、数据页 | 按 `__seq` 分页，归档链在 `/ui/space` 展示 |

JSON 大集合的数据页走 `DB.JSONTablePage`，只读取当前页；NEMO 表数据页仍使用内存扫描后分页。
