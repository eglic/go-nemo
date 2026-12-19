# nss-nemo 协作规约

module 路径：`git.ziima.cn/eglic/nss-nemo`　Go 版本：1.27.1
开发负责人：张海瑞 `<hairui.zhang@ziima.cn>`

## 定位

`nss-nemo` 是嵌入式关系型数据库 **nemo** 的实现仓库，仓库名仍为 `nss-nemo`，可执行文件名与程序内显示名统一为 `nemo`。

- 作为库链接进 Go 应用，不启动独立数据库服务；
- 自带 SQL Shell、本地 Web 控制台和自有磁盘格式；
- 提供 NEMO / JSON / FIFO / LOG / KV 表引擎；
- 业务装配、脚本宿主、HTTP 站点不在本仓库，分别由 nss 主仓与上层 module 负责。

当前版本线与边界以 [README.md](README.md) 为准；`README.md` 是能力状态、版本与使用说明的
唯一入口，`docs/` 下是字节格式、SQL、CLI/Web 等专题文档。

## 依赖方向

- 只依赖 Go 标准库与少量成熟第三方库；新增依赖需在 README 或本文件登记理由。
- 本仓库只依赖 nss-core（httpd/render/result/template 等）；不依赖 nss 主仓、nss-script、nss-httpd、nss-broker 等上层 module。
- nss 主仓通过 `internal/workspace/nemo` / `nss-nemo` 适配层使用本引擎；反向不成立。
- `driver` 提供 managed `database/sql` 适配；`nemo.Runtime` 负责每目录共享 engine、
  引用计数、串行执行器与逻辑连接，不把 Runtime 逻辑复制到调用方。

## 包清册（简）

| 包/目录 | 职责 |
| :--- | :--- |
| `engine` | 页存储、WAL、事务、catalog、SQL 执行、NEMO/JSON/FIFO/LOG/KV 表引擎 |
| `nemo` | `Runtime`、`nemo.cnf`、逻辑连接、共享 engine |
| `driver` | `database/sql` managed driver |
| `exclusive` | 维护期独占打开 |
| `cmd/nemo` | 命令入口、子命令、SQL Shell、导入导出、归档/恢复、Web 启动装配 |
| `cmd/nemo/web` | 本地 Web 控制台页面/API 处理器；模板与 `go:embed` 资源也在此包 |
| `docs/` | 格式、SQL、CLI/Web、兼容性、性能等文档 |
| `web/` | 对外发布的 assets 镜像（`css/`、`js/`、`font/`、`img/`），不参与 `go:embed` |

## 边界

- 单进程、本地目录；默认独占锁，多进程不能同时打开同一库。
- 0.4 不承诺旧库/旧格式迁移；删除重建优先，跨引擎表移动、表分区不在范围。
- `kv.nm` 字符串 AOF 是历史错误方向，已删除；KV 使用 `main.kv` 多表 AOF。
- `IN MEMORY` 与用户二级索引按当前决策不做；`STARTSWITH` / `ENDSWITH` 支持普通列与
  KV `__key`。
- SQL 可见版本字符串当前为 `nemo/0.4.0`，发布标签是 `v0.4.1`；该差异在 README 标注，
  修改版本号需同步 CLI 测试。
- 仓库内不维护临时 TODO / tmp 清单：路线图归 README，专题待办归 `docs/`。

## 验证

每次提交前必须通过：

```bash
go build ./...
go vet ./...
go test ./... -count=1
```

本仓库为纯 Go 实现，不需要额外动态库；压测与崩溃注入见
`docs/performance.md`、`docs/compatibility.md`。

## 环境与协作

- Windows 工作站；Shell 只有 Niubash（Bash 方言），不要写 PowerShell/CMD 语法。
- 改文件前先确认原文件行尾：`python read_bytes().count(b'\r\n')`；`gofmt -w` 会把 CRLF
  改成 LF，须按原始字节还原，避免整文件 diff。
- 只用 rebase，不 force push；一次提交只做一件事，提交信息带 `feat:` / `fix:` /
  `refactor:` / `docs:` 前缀。
- 改能力/版本/边界时同步更新 `README.md`；改字节格式、SQL 语义或归档版本时同步更新
  `docs/` 与兼容性说明。
- 契约变更（磁盘格式、`database/sql` 行为、`nemo.cnf` 键）先对齐后再改，不在本仓库
  内加兼容 shim。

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

