# Web 控制台

读者是本地维护 nss-nemo 数据库、查看表数据和执行查询的开发者。Web 只面向单进程本地使用，不提供登录、多租户或远程服务。

## 启动

```bash
nss-nemo web <db> [--bind 127.0.0.1] [--port 8888] [--readonly] [--prefix /nss] [--dev ./web]
```

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--bind` | `127.0.0.1` | 允许 `0.0.0.0`，但没有认证，开放到非 loopback 前请自行评估风险 |
| `--port` | `8888` | HTTP 端口 |
| `--readonly` | false | 只读打开数据库；查询页拒绝写 SQL |
| `--prefix` | 无 | 所有页面、assets、API 统一加前缀 |
| `--dev` | 无 | 从指定目录加载 `/web` 模板和 assets，便于开发 |

Web 进程持有数据库的独占锁；同一时间不能有第二个 CLI、Web 或 Python 进程打开同一个数据库。页面和接口只绑定一个 `engine.DB`。

## 页面

| URL | 内容 |
| --- | --- |
| `/` | 首页：引擎、content version、模式列表、本地/SQLite 图标 |
| `/db/<schema>` | 模式页：表列表、内外部类型 |
| `/db/<schema>/<table>` | 表页：字段、数据分页 |
| `/query` | 查询页：SQL、结果表格、笔记本 |
| `/events` | error.log 最近 20/50/100/200 条 |
| `/folder` | 数据库目录文件列表 |

默认 schema 为 `main`。外部 SQLite 文件 `region.db` 对应 `/db/region`，表 URL 为 `/db/region/region_a`。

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
| `POST` | `/api/query` | JSON `{"sql":"...","schema":"main"}`，返回列、行、affected |
| `POST` | `/api/history/pin` | 表单 `id`、`top=1/0` |
| `POST` | `/api/history/delete` | 表单 `id`，仅非置顶 |
| `POST` | `/api/shutdown` | 关闭 Web 服务 |

`/api/shutdown` 只接受 POST。`--bind 0.0.0.0` 且没有认证时，任何能连接端口的人都能执行 SQL、关闭服务；这是本地工具的已知边界。

## 目录与只读

Web 不修改外部 SQLite schema；`/db/region/...` 只读。`error.log` 和 `history.xml` 是 Web 运行时文件，不进入 archive。`/folder` 只列数据库目录，不接受路径参数。

`--dev` 使用磁盘上的 `web/` 模板和 assets；生产部署需要把 `web/` 目录放在可执行文件附近，或显式传 `--dev`。没有复制 nss-ui 的 GPL 资源，当前使用项目自带的轻量 CSS。
