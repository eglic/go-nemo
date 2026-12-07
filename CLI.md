# CLI.md — 许可策略与 `nss-nemo` 命令行工具：评估、决策与实施计划

> 本文覆盖两件事：**（A）本仓库的授权选择与发布前清理**、**（B）`nss-nemo` CLI / WebUI 的设计评估与落地计划**。
> 代码质量评审见 [DS.md](DS.md)；本文只记录许可决策、CLI 设计与实施约束。
>
> **状态快照（2026-12-07 10:02，HEAD `ea0e68f`）**：WorkBuddy 正在持续修 P1，工作树有未提交的 `engine/mvcc.go`，`go test ./...` 当前因 `TestWindowExpressionAndExternalOrder` 失败而红。本文以设计决策为主，涉及“现状”的描述会随 WorkBuddy 的提交漂移；开始实现 CLI 前请以最新提交重新核对。
>
> **许可决定（2026-12-07）：MIT。** 从下次提交起，仓库不再包含任何来自 nemo-py 的代码；`NOTICE` 删除，`LICENSE` 替换为 MIT，执行清单见 §A0。
>
> 本文不是法律意见。

---

## 0. 一页结论

| 议题 | 决策 | 状态 |
|---|---|---|
| 仓库许可 | **MIT（已定）**；移除所有来自 nemo-py 的代码；删除 NOTICE；清理错误版权头 | 已定 |
| 上游关系 | Go 引擎独立实现，只兼容 `.nm` 格式；上游只有 C++；Python 层是开发期兼容测试，不随发布 | 已确认 |
| 二进制名 | **`nss-nemo`**（已定）；命令示例统一使用该名字 | 已定 |
| 分工 | WorkBuddy：`engine`/`driver`/`bindings`；CLI 线：`cmd`/`internal/cli`/CLI 文档；独立 worktree | 已定 |
| CLI 形态 | `cmd/nss-nemo` + `internal/cli`，只依赖 `engine` 公共 API；同一仓库、同一模块 | 已定 |
| 命令面 | shell / dump（`--ddl`、`--data`）/ load（仅 CSV）/ web / archive / extract / info / checkpoint / vacuum（占位） | 已定 |
| 导出格式 | 结构与数据分开；数据支持 SQL 与 CSV；XML 延后 | 已定 |
| 导入格式 | 仅 CSV；SQL 通过 stdin / `-f` 回放 | 已定 |
| WebUI | 本地单用户开发调试，无登录；语法高亮只在 Web；**`--readonly` / `-r`** | 已定 |
| 行编辑 | **不用 GNU libreadline**（GPL + cgo + Windows）；用纯 Go MIT/BSD 实现 | 已定 |
| VACUUM | 先留占位，明确报未实现；不做“优化”叙事 | 已定 |
| 单文件发布 | `nss-nemo archive` / `nss-nemo extract`，**zip + deflate level 5**，可不解压列目录 | 已定 |
| 内容版本 | DB 级持久化计数器，**不是 Go 全局变量**；`SELECT @@content_version` 只读访问；单调递增 | 已定 |
| SQL 批量 | `dump --data --format sql` 默认 **128 行/条** 多行 INSERT | 已定 |
| 外部贡献 | **暂不接受**（当前无需 CLA/DCO；未来再评估） | 已定 |
| COPY | 延后，无强需求 | 已定 |
| 前置条件 | 主干转绿、模块路径可 `go get`、P1 收敛、库 API 补齐 | 阻塞 |

估时：CLI 全量约 **3.5–5 周**（单人，不含引擎后续重写）；其中约 40% 是库 API 与引擎能力补全。

---

# Part A — 授权

## A0. WorkBuddy 下次提交的硬性要求（2026-12-07）

许可已定为 **MIT**，且仓库不再包含任何来自 nemo-py 的代码。下次提交请一并完成：

- [ ] **不新增**任何复制或改写自 nemo-py 的代码（含 Python facade、测试、代码片段）。
- [ ] **移除**已跟踪的 nemo-py 兼容层：`python/nemo/**` 与 `tests/python/**`。推荐从索引移除、本地保留，便于继续跑 90 用例：

  ```bash
  git rm -r --cached python/nemo tests/python
  printf '\n/python/nemo/\n/tests/python/\n' >> .gitignore
  ```

  如果确定不再需要，直接 `git rm -r python/nemo tests/python`。

- [ ] 提交信息注明：`Exclude nemo-py derived compatibility layer (MIT relicense prep)`。
- [ ] 本地构建产物不要入库：`python/nemo/_nemo_native.dll` 目前**未被** `.gitignore` 覆盖（只覆盖了 `.so`/`.h`），先补规则或删除；`engine.test.exe` 同理已在 ignore，但提交前确认。
- [ ] `tools/run_python_tests.py` 是自有代码，但依赖 `tests/python`；若保留在仓库，README 标注“本地开发用，需自备测试集”，或一并移出。
- [ ] **历史**：`git rm` 只影响新提交。如果仓库已经公开，历史里仍有这些文件；发布前要么用 `git filter-repo`/BFG 重写历史，要么确认历史泄露可接受。
- [ ] 本次不动 `bindings/go`、`driver`、`engine`——它们是自研代码，不受影响。

> 判定标准：下次提交后 `git ls-files | grep -E '^(python/nemo|tests/python)/'` 应为空。

## A1. 事实前提（用户确认）

- 上游项目只有 **C++ 实现**；本仓库未使用其代码。
- Go 引擎是独立实现，依据是公开的 `.nm` 文件格式与行为观察。
- `python/nemo/*.py` 与 `tests/python/*` 是**临时兼容测试**，不随发布产物分发。
- 现有的 `NOTICE`、`LICENSE` 及 Python 文件头由 WorkBuddy 复制粘贴产生，可以整体重写。

## A2. 法律框架（要点）

- 版权保护**表达**，不保护思想、算法、文件格式、API 形状；独立重写 + 格式兼容本身不构成侵权。互操作性的反向工程在美国通常属 fair use，欧盟有软件指令的专门例外。
- 但“把代码翻译成另一种语言”“把测试移植过来”仍然是**衍生作品**，换语言不改变版权归属。
- 之前误用的 Apache-2.0 **不是 copyleft**：不要求整个仓库都 Apache；即使包含 Apache 文件，也可以并入闭源产品，只需履约（保留声明、NOTICE、修改说明、许可证副本、专利条款）。本项目改为 MIT 后不再涉及这些义务，但也不能把别人的 Apache 代码直接改成 MIT。
- 因此“能否自选许可”取决于每个文件的实际来源，而不是仓库根目录的 LICENSE 文件名。

## A3. 当前仓库的三处矛盾（必须清理）

1. `NOTICE` 写着 "partially derived from the Nemo database engine"、"This project retains that license"，并且包含已过时的 "simplified JSONL WAL" 描述（现在的 WAL 是二进制、与 C++ 对齐的格式）。
2. 13 个 Python 文件带有 `Copyright 2026 Pravanjan Roy (kingmon6996)` + `SPDX-License-Identifier: Apache-2.0`。
3. `README.md` 写着 `tests/ 从 py-nemo 移植`、`复用 py-nemo 的 API 形态与测试集`。

按 A1 的事实与最新决定，这些文件不再进入仓库（§A0），因此不需要改头；`NOTICE` 直接删除。保留的唯一要求是：**不要**把其中任何代码片段贴回 Go 侧或新 CLI。

清理前仍建议花 10 分钟做来源确认，避免误删自有代码：

- Python 层是否真的由本仓库/工具生成？
- 是否有「原创但被贴错头」的文件需要保留（若要保留，使用 MIT 头单独审计）。
- 若发现确有来自第三方 py-nemo 的代码 → 不进入仓库，也不进入发布物。

## A4. 许可选择：MIT（已定）

| 许可 | 适合 | 取舍 |
|---|---|---|
| **MIT（已选）** | 库 + CLI、希望被广泛嵌入、想要最短文本 | 无专利授权条款；需保留版权与许可声明 |
| Apache-2.0 | 需要专利授权、企业法务偏好 | 文本长；如今已无必要 |
| Apache/MIT 双许可 | 生态兼容性最大化 | 两套文本；单作者可行 |
| BSL / 专有 | 防托管商、做商业版 | 非 OSI 许可，社区接受度低 |
| AGPL | 强 copyleft | **不适合嵌入式库**，会劝退使用者 |

决定：**MIT**。理由：

- 最短、最通用，Go/Python 生态都无摩擦；
- 库 + CLI 想被广泛嵌入时，MIT 的合规阅读成本最低；
- 放弃专利授权条款是可接受的取舍；若未来需要专利/企业条款，可再评估双许可（但已发布的 MIT 版本无法收回）；
- nemo-py 代码全部排除后，不存在「把 Apache 代码改成 MIT」的问题。

注意：

- MIT 不是 copyleft：允许闭源商用、允许并入 GPL/专有产品；
- 分发时必须保留版权与许可声明（`LICENSE` 随源码/二进制）；
- 接受外部贡献前想清楚是否需要 CLA，否则未来不能单方面换许可；
- 标准 MIT 文本见附录 D。

## A5. 发布前清理清单

### 必做

- [ ] **`LICENSE`**：整体替换为 MIT 文本（附录 D），版权行用 `Copyright (c) 2026 nss-nemo contributors`（或你的名字）。
- [ ] **`NOTICE`**：删除。原创作品 + MIT 不需要 NOTICE；致谢改放 README 的 `Acknowledgements`。
- [ ] **Python 兼容层**：按 §A0 从仓库移除 `python/nemo/**` 与 `tests/python/**`；不要保留任何带 `Pravanjan Roy` 头的文件。
  - 若之后确有「原创但写错头」的 Python 文件要保留，使用 MIT 头单独审计后再入库。
- [ ] **`README.md`**：
  - 删除 Python 接入章节（或标注“本地开发用、不随仓库发布”）；
  - 删除“派生/移植/复用测试集”的表述；
  - 新增 `License`（MIT，指向 LICENSE）、`Acknowledgements`（格式兼容致谢，可选）、`Not affiliated with the Nemo project`。
- [ ] **措辞统一**：文档里“按 C++ 命名/架构/算法对齐”改为“行为/格式兼容，独立实现”，避免被读成翻译代码。
- [ ] **`docs/provenance.md`（新增）**：半页说明独立实现依据（公开格式 + 行为观察）、不含上游 C++ 代码、不含 nemo-py 代码。
- [ ] **`.gitattributes`（新增）**：让 `git archive` 自动排除不随发布的目录：

  ```gitattributes
  /tests/python/  export-ignore
  /tools/cpp/     export-ignore
  /.vscode/       export-ignore
  ```

- [ ] **`tools/cpp/README.md`**：注明仅开发用、构建需自备上游 Nemo 头/库、不随发布；`nemo_golden.exe` 不打包。
- [ ] **源码 SPDX（推荐）**：Go 文件加 `// SPDX-License-Identifier: MIT`，让“自有代码”边界清晰。

### 建议

- [ ] **`tests/golden/*.nm`**：加一行来源说明（上游 C++ 引擎生成，仅测试数据）。
- [ ] **杂物**：`engine.test.exe`、`python/nemo/_nemo_native.*`、`tests/python/.run/`；注意 `.gitignore` 当前漏了 `_nemo_native.dll`，补规则或删除，发布脚本再显式排除一次。
- [ ] **贡献政策（已定：暂不接受外部贡献）**：在 README/CONTRIBUTING 写明"本仓库当前不接受外部贡献"；不需要 CLA/DCO。将来若要接受，再补贡献协议并重新评估换许可能力。

## A6. 商标与依赖

- MIT 与 Apache 一样不授予商标权。二进制已定名 **`nss-nemo`**，C ABI 符号仍是 `nemo_*`，模块名 `nss-nemo`；仍建议避免暗示与上游有关联：
  - README 加 `Not affiliated with the Nemo project`；
  - 商业发布前查上游商标政策；
  - `nss-nemo` 与 Linux 文件管理器 `nemo` 不冲突，PATH 安全。
- 依赖许可（CLI 阶段）：
  - 纯 Go readline：MIT/BSD（如 `chzyer/readline`、`ergochat/readline`）；
  - Web 高亮：Prism（MIT，vendored 单文件）；
  - 标准库：BSD；
  - **不要**链接 GNU readline（GPL-3.0+），也不建议为行编辑引入 cgo。
- 如果分发 `tools/cpp/nemo_golden.exe`（静态链接 `libnemo.a`），Apache-2.0 的 NOTICE 义务会跟过来——最省事的做法是永远不发布它。

## A7. 发布前检查表

- [ ] 仓库内不再有指向第三方版权的错误声明（`grep -r "Pravanjan\|partially derived"` 为空）。
- [ ] `LICENSE` 是 MIT，且每个源文件 SPDX 为 MIT。
- [ ] `git ls-files | grep -E '^(python/nemo|tests/python)/'` 为空。
- [ ] `git archive` 产物不包含 tests/python、tools/cpp。
- [ ] README 有 License / Acknowledgements / Not affiliated 三节。
- [ ] `docs/provenance.md` 存在。
- [ ] 发布二进制不含 cgo；`CGO_ENABLED=0 go build ./cmd/nss-nemo` 通过。
- [ ] 依赖清单（第三方库）与许可在 README 或 `THIRD_PARTY_NOTICES` 中列出。

---

# Part B — `nss-nemo` CLI / WebUI

## B1. 总体评估

方向合理：CLI 是 `.nemo` 目录的薄消费者，与 duckdb/sqlite3 同类；放在同一仓库不污染库的公共 API，反而能当**库 API 的第一个外部消费者**——凡是 CLI 需要而 `engine` 没导出的能力，都是库的缺口。

但当前引擎有三个硬约束，决定了 CLI 的能力上限：

1. **全库常驻内存** + 每次提交**全表重写** + 每页 before/after 全页镜像进 WAL。`dump`/`load` 的性能与内存要按此设计；逐条 INSERT 回放会退化成 O(N²)。
2. **事务是 COW**：写事务首次写某表会克隆整张表。`load` 一个已存在的大表 = 表大小 + 克隆 + 新行。
3. **没有只读打开、没有跨进程锁、ctx 只在入口检查**。`dump`/`web`/`archive` 的安全性与可中断性都依赖这三项补齐。

结论：**可行，但先把库 API 补齐，再写 CLI**；否则 CLI 会反向侵入 `engine` 内部（白盒访问 `tables`、自己拼 SQL、自己复制行），库化失败。

## B2. 与库的边界

```
cmd/nss-nemo/main.go      # flag 解析、退出码，调用 cli.Run
internal/cli/run.go       # Run(ctx, args, stdin, stdout, stderr) int —— 可测试
internal/cli/shell.go     # REPL、元命令、事务控制
internal/cli/dump.go      # --ddl / --data
internal/cli/load.go      # CSV
internal/cli/web.go       # net/http + //go:embed web/index.html
internal/cli/archive.go
internal/cli/info.go
```

- 只 import `git.ziima.cn/eglic/nss-nemo/engine`；**不** import `bindings/go`（cgo/`package main`）。
- `cmd/` 对库消费者零成本，不需要拆模块；等 API 稳定后再考虑独立仓库。
- 发布用 `CGO_ENABLED=0`，保持单二进制。

## B3. 命令面（定稿）

```text
nss-nemo [db]                                # 启动 shell（TTY）或执行 stdin（管道）
nss-nemo -c "SQL" [db]
nss-nemo -f script.sql [db] [--bail] [--echo]
nss-nemo dump <db> --ddl  [-o schema.sql]
nss-nemo dump <db> --data --table T --format sql|csv [-o out|-]
nss-nemo load <db> --table T --csv file [--header] [--null '\N'] [--delimiter ,] [--columns a,b] [--batch N]
nss-nemo web <db> [--bind 127.0.0.1] [--port 8888] [-r|--readonly]
nss-nemo archive <db> [-o name.nmz]
nss-nemo extract file.nmz -o dir [--force]
nss-nemo info <db|file.nmz>
nss-nemo checkpoint <db>
nss-nemo vacuum <db>                         # 占位：明确报未实现
```

设计约束：

- **不用两个可选位置参数**（`dump db schema table` 无法区分 schema/table）。schema/table 一律走 flag。
- `dump` 必须显式指定 `--ddl` 或 `--data`，避免误导出整库。
- `--format` 只作用于 `--data`；结构导出永远是 SQL。
- `-` 表示 stdout/stdin，便于管道与测试。

## B4. 全局约定

### DSN

与 py-nemo / 驱动的三种写法统一，放进 `engine.ResolvePath`：

- 含 `/`、`\` 或是绝对路径 → 当目录；
- `file:` / `nss-nemo://` 前缀 → 剥掉后按路径；
- 其余裸名 → `<cwd>/.nemo/<name>`。

CLI、驱动、C ABI 共用一份，不要各自实现。

### 退出码

| 码 | 含义 |
|---|---|
| 0 | 成功 |
| 1 | SQL / 运行时错误 |
| 2 | 用法错误 |
| 3 | 能力未实现（如 `vacuum` 占位） |

### 输出

- 非 TTY 不打印 banner / prompt / 进度；
- `--format table|csv|json` 只影响查询结果；错误永远走 stderr；
- DELETE/UPDATE 的 affected rows 打印到 stderr 或按模式关闭。

## B5. 子命令设计

### B5.1 shell

必须支持：

- TTY 检测：交互模式 vs 管道模式；
- `-c`、`-f`、`-`（stdin）；
- 多语句：**导出 `engine.SplitStatements`**（复用 tokenizer），不要手写 splitter；
- **事务控制拦截**：引擎的 `BEGIN/COMMIT/ROLLBACK` 在 `controlX` 里是空操作（注释写着交给 facade）。CLI 必须自己识别并调用 `DB.Begin/Commit/Rollback`，否则用户的 `BEGIN` 是假的、SQL dump 回放会逐条 autocommit；
- 元命令（控制在 8 个）：`.tables`、`.schema [table]`、`.mode table|csv|json`、`.headers on|off`、`.timer on|off`、`.read file`、`.output file`、`.quit`；
- DDL 错误要停：`-f` 默认 `--bail=true`。

行编辑：

- **不用 GNU libreadline**（GPL-3.0、cgo、Windows 不可用）；
- 用纯 Go MIT/BSD 实现（`ergochat/readline` 或 `chzyer/readline`），仅 TTY 启用，管道/CI 用 `bufio`；
- 功能只做：光标编辑、上下历史、Ctrl-C 清行；补全以后接 Catalog API 再做；
- 历史文件 `~/.nemo_history`，`--no-history` 可关；
- 落地前在 Windows Terminal / conhost 做 1 小时 spike（方向键、粘贴、中文、Ctrl-C）。

限制：引擎没有查询级取消，Ctrl-C 只能中断输入，不能中断正在执行的语句（后续 ctx 贯穿后再补）。

### B5.2 `dump --ddl`

输出顺序：`CREATE SCHEMA`（非 main）→ `CREATE SEQUENCE` → `CREATE TABLE`（列/类型/NOT NULL/UNIQUE/PK/AUTOINCREMENT/DEFAULT）→ `CREATE INDEX` → `CREATE VIEW`。

保真度边界（必须写进 help 或 `--help` 尾部）：

- 视图当前存储的是 token 拼接的 SQL，字符串字面量/引号可能丢失；v1 可跳过视图或标注 `--lossy`；
- CHECK / FOREIGN KEY 解析时即丢弃，无法导出；
- ARRAY / DICT 没有字面量语法，结构和数据都不保证往返。

### B5.3 `dump --data --format sql`

- 输出必须可被 `nss-nemo -f` / stdin 直接回放；
- 形如：`BEGIN;` + 多行 `INSERT INTO ... VALUES (...),(...);` 批量（**默认 128 行/条**，`--batch-rows` 可调；单条语句按约 1 MiB 字节上限提前切分）+ `COMMIT;`；
- **不要一行一条 INSERT**：当前每次提交全表重写，逐条回放是 O(N²)；
- 字符串/日期/UUID/bytea 用共享的 SQL 字面量编码器（与 CSV 编解码同一层），不要在 CLI 里手拼转义；
- 行顺序用物理顺序即可；需要稳定 golden 时按主键排序（可选）。

### B5.4 `dump --data --format csv`

- `--table` 必填（多表 CSV 未来用 `-o dir/`，v1 不做）；
- 标准 `encoding/csv`：双引号转义、引号内换行、CRLF；
- 表头默认无，`--header` 可开；
- 复杂单元格约定：JSON/JSONB 原样文本；ARRAY/DICT **v1 直接报错**，不要静默写坏。

### B5.5 `load --csv`

- 表必须已存在；不做隐式建表；
- 整个文件一个事务，失败默认回滚（INSERT 的 COW 回滚已可用）；
- `--null` 默认 `\N`；空串 ≠ NULL；
- `--header` 按列名、否则按位置；`--columns` 支持子集/重排；
- 错误报 `行号 + 列名 + 值`；
- `--batch N`：大文件按批提交，牺牲原子性换内存，默认关闭，文档写清；
- 类型转换走共享的文本编解码层（`engine` 导出），不要散落在 CLI。

文本编解码约定（CLI / Web / 未来 COPY 共用）：

| 类型 | 文本形式 |
|---|---|
| BOOL | `true` / `false` |
| INT / BIGINT | 十进制 |
| REAL / DOUBLE | 十进制/科学计数 |
| NUMERIC | 定点十进制 |
| DATE | `YYYY-MM-DD` |
| TIME | `HH:MM:SS[.ffffff]` |
| TIMESTAMP | ISO-8601 |
| UUID | 带连字符 36 字符 |
| BYTEA | hex |
| JSON / JSONB | 原样文本 |
| ARRAY / DICT | v1 不支持（明确报错） |

### B5.6 `web`

用法：`nss-nemo web <db> [--bind 127.0.0.1] [--port 8888] [-r|--readonly]`

定位：**本地单用户、开发调试、无登录**。仍需保留最低防线：

- 默认只绑 `127.0.0.1`；非回环地址必须 `--allow-remote` 并打印警告；
- API 只收 `Content-Type: application/json` 的 POST；校验 `Origin` / `Sec-Fetch-Site`；不开 CORS；
- 启动生成随机 token，打印 `http://127.0.0.1:8888/?t=...`；它不是登录，只是防跨站/防误连（5 行代码）；
- 所有引擎调用走一个 `sync.Mutex`，明确单用户；不要假装并发；
- 禁止 API 接收文件路径：导入走 multipart，导出走响应流；
- 结果用 `textContent` 渲染；CSP `default-src 'self'`；错误信息剥路径；
- 结果截断（如 10k 行）并提示；
- `http.Server.Shutdown` + `Checkpoint` 优雅退出。

**`-r` / `--readonly`（已定，需要引擎支持）**：

- 语义是"整个进程只读"：只允许 SELECT / EXPLAIN / `@@` 变量查询；拒绝 DDL/DML、`/api/import` 与任何写操作；
- 引擎打开为只读：不执行 checkpoint、不写 WAL、不修改 `data.nm`；
- 如果目录里有未 checkpoint 的 WAL（崩溃后未恢复），只读打开会**拒绝启动**并提示先运行 `nss-nemo checkpoint <db>`（该命令以读写方式恢复并落盘），避免只读进程偷偷写盘；
- 其余 Web 逻辑（串行化、token、导出）不变；导出仍然可用。

最小路由：

```
GET  /                 -> index.html（embed）
GET  /api/catalog      -> schemas/tables/columns/views/indexes
POST /api/query        -> {sql, max_rows} -> {columns, rows, ms, affected, truncated}
GET  /api/export       -> ?table=&format=csv|sql|json（流式）
POST /api/import       -> multipart CSV
GET  /healthz
```

语法高亮（Web 独有）：

- 不引 CodeMirror/Monaco、不做构建链；
- 方案：透明 `textarea` 叠加只读高亮 `<pre>`（约 50 行 JS），高亮器用 vendored Prism（MIT）或 100 行关键字/字符串/数字着色；
- 离线可用，CSP 允许本地脚本。

### B5.7 `archive` / `extract`

数据库是目录（`data.nm` + `wal/` + `master.nm` + `lock`），单文件发布用归档。

**结论：zip + deflate level 5。** tar+gz 不满足"不解压列目录"（gzip 是流，必须解压到结尾才能确认完整列表）；zip 的 central directory 天然支持随机访问与列目录，且 stdlib 就够。

1. 独占锁打开；先 `Checkpoint()`（数据全落进 `data.nm`，WAL 可截断）；
2. 打包 `data.nm` + `manifest.json`（+ 可选 `meta.json`）；**不打包** `wal/`、`master.nm`、`lock`；
3. **容器用 zip，deflate level 5**（不用 tar+gz）：
   - 需求是"不解压也能读文件列表"：zip 的 central directory 在文件尾部，`zip.OpenReader` / `unzip -l` 可以直接列目录；tar+gz 的 gzip 是流，必须解压整个文件才能确认完整列表，不满足需求；
   - 8 KB 页里有大量零填充，deflate level 5 已经能显著压缩；再往上（6–9）收益递减、CPU 明显上升，"适度压缩"取 5 合适；
   - Go 实现：`zw.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) { return flate.NewWriter(w, 5) })`；固定 `Modified` 时间戳、按名字排序 entry，保证可复现；
   - `archive/zip` 对超大文件自动写入 ZIP64，>4 GB 的库也能打；
4. `extract` 校验 sha256 与 format version，重建空 `wal/`，按 manifest 写入 `meta.json`（版本取 manifest，指纹按解包后的 `data.nm` 重算），目标非空需 `--force`；
5. **不让引擎直接打开 archive**；需要时先 extract（引擎保持目录语义，C++ 兼容不变）；
6. 文件名：`<db>-v<contentVersion>-<sha8>.nmz`；`.nmz` 表示 zip 容器；`nss-nemo info foo.nmz` 不解压即可列出 manifest 与 entry。

manifest 草案：

```json
{
  "format": "nss-nemo-archive",
  "format_version": 1,
  "engine_version": "nss-nemo/0.3.0",
  "content_version": 42,
  "database_id": "…16 bytes hex…",
  "page_size": 8192,
  "data_size": 12345678,
  "data_sha256": "…",
  "created_at": "2026-12-07T02:00:00Z"
}
```

### B5.8 `vacuum`

- v1 占位：明确打印“未实现，建议 `nss-nemo checkpoint` 或 `nss-nemo archive`”，退出码 3；
- 不要静默别名成 checkpoint——用户会以为文件被压小；
- 真正语义（重建到新目录、孤儿页回收、原子替换）等增量存储/空闲页模型落地后再做；
- 与 storage 相关的“优化索引”叙事不要写，当前索引是内存哈希，重启重建。

### B5.9 `info` / `checkpoint`

- `info`：路径、引擎版本、content version、文件大小、表/视图/索引/序列数量、WAL 段数；
- `checkpoint`：调用 `DB.Checkpoint()`，打印前后 WAL 大小；
- 两者都是只读/维护命令，不 bump content version。

## B6. 内容版本（CONTENT_VERSION）

目标：每次**成功提交的写事务**（数据或结构）递增，用于归档命名、缓存失效、增量备份；并且能通过 SQL 读取、能比较先后。

### B6.1 语义

- 类型：无符号 64 位计数器，SQL 里暴露为 `BIGINT`；只增不减，允许空洞（不要求连续）。
- 顺序：任意两个值可直接用 `>` / `<` / `=` 比较，表示"谁更新"，不是内容差异（不是哈希、不是 diff）。
- 每次成功提交 +1；一个显式事务多条语句只 +1；回滚、只读、`CHECKPOINT`、`ARCHIVE`、`VACUUM`（物理重排）不 +1；autocommit 每条 +1。
- 只保证**单库内**单调；跨库/跨副本比较无意义（需要全局序时再引入 HLC/时间戳混合版本，当前不做）。
- "暂时不需要严格版本跟踪" → 不做每提交的版本日志，只维护当前值 + 轻量校正（见 B6.3）。

### B6.2 SQL 访问（已定）

```sql
SELECT @@content_version;                -- 42（BIGINT）
SELECT @@engine_version, @@database;     -- 扩展变量
SELECT * FROM t WHERE @@content_version > 40;
```

实现要点：

- 词法：`@@` 作为单独 token（当前 tokenizer 会把 `@` 拆成两个符号，需要加一个双字符分支）；
- 语法：`@@ident` → `sysvarExpr{Name}`，大小写不敏感；出现在表达式任意位置，不需要 FROM；
- 求值：从 `DB.contentVersion` 读当前已提交值；**同一条语句内只读一次并缓存**，避免语句执行期间被其他提交改值导致同一查询里两个 `@@content_version` 不一致；
- 返回值：`@@content_version` 为 `IntValue`（BIGINT）；列名保持 `@@content_version`；
- 只读：`SET @@...` 不支持；未知变量报 `unknown system variable "@@xxx"`；
- 变量清单 v1：`@@content_version`、`@@engine_version`（TEXT）、`@@database`（TEXT）；后续可扩展 `@@schema` 等。

### B6.3 持久化与崩溃

**不要用 Go 包级全局变量**，原因：

1. 一个进程可能有多个 DB（驱动有 path→DB registry），全局会串库；
2. 库嵌入别人进程，重启归零，版本倒退/重复；
3. 并发自增还要额外锁，仍解决不了 1、2。

设计（简化版，够用即可）：

- 存 `<db>/meta.json`（或 `version.bin`）sidecar，原子写（tmp + rename + fsync）；
- 字段：`content_version`、`updated_at`、`data_size`、`data_mtime_ns`、`next_page_id`、`checkpoint_lsn`（后四项做指纹）；
- 提交成功后更新内存值并写 sidecar；如果写 sidecar 失败，提交本身已成功，版本允许滞后；
- `Open` 时用 `data.nm` 指纹与 sidecar 比对，不一致就 +1（可能有空洞，不会重复）；空洞无害；
- `extract` archive 时，按解包后 `data.nm` 的指纹重写 sidecar（版本取 manifest 中的值），避免"解包改变 mtime"被误判为内容变更而多 +1；
- C++ 互操作：sidecar 是 Go 私有约定；C++ 改库后指纹不一致，Go 打开时 +1 即可。**不要**把版本塞进 128B 数据库头或 NST1 payload——那是共享格式，会被 C++ 覆盖/拒绝；
- API：`DB.ContentVersion() uint64`；`nss-nemo info` 打印；`archive` manifest 携带；Web 右上角显示；SQL 通过 `@@content_version` 读取；
- 归档命名使用**已提交版本**，并加 `sha8` 防崩溃窗口内重名。

### B6.4 验收

- 连续两次 INSERT → 版本严格递增；
- `BEGIN; INSERT; ROLLBACK;` → 版本不变；
- 重启后版本不倒退；
- `SELECT @@content_version` 与 `nss-nemo info` 一致；
- 归档文件名中的版本与归档时 `@@content_version` 一致。

## B7. 库 API 前置条件（CLI 开工前）

| 能力 | 现状（快照） | 用途 | 量级 |
|---|---|---|---|
| 可 `go get` 的模块路径 | `nss-nemo` | 库化本身 | 0.5d |
| Catalog：Schemas/Tables/Columns/Views/Indexes/Sequences | 未导出 | `.tables`、`.schema`、dump DDL、Web | 1–2d |
| `DB.Scan(ctx, table, fn)` 流式扫描 | `ResultSet` 全量 | dump、Web 导出 | 1–2d |
| `Tx.InsertRows` / `DB.InsertRows` | 无 | load、未来 COPY | 1d |
| `SplitStatements` | 无导出 | REPL、`-f` | 0.5d |
| 类型化错误 | `fmt.Errorf` | 退出码、HTTP 状态、驱动分类 | 1–2d |
| ctx 贯穿扫描/写入 | 仅入口 | Ctrl-C、HTTP 超时 | 1d |
| 只读打开 | 无 | `web -r/--readonly`、安全 dump | 1–2d |
| 系统变量 `@@` | 无（tokenizer 不认 `@@`） | `SELECT @@content_version`、`@@engine_version`、`@@database` | 0.5–1d |
| 独占锁（flock / LockFileEx） | 无 | dump/load/web/archive 互斥 | 1d |
| 文本值编解码 | 无 | dump/load/Web | 1–2d |
| `ContentVersion` | 无 | archive 命名 | 0.5–1d |

这些 API 同时也是“库好不好用”的验收：CLI 不需要白盒，第三方项目才敢用。

## B8. 里程碑与验收

| 阶段 | 内容 | 验收 | 估时 |
|---|---|---|---|
| P0 | 主干转绿；模块路径；Catalog/Scan/InsertRows/Split/错误 | `go test ./...`、`-race` 绿；示例代码可 `go get` | 4–6d |
| P1 | shell（readline、事务控制、`-c/-f`/stdin、元命令） | 管道执行 SQL 文件；`BEGIN` 真实生效；退出码正确 | 3–4d |
| P2 | dump `--ddl`/`--data`（SQL/CSV，SQL 默认 128 行/条）、load CSV、文本编解码 | `dump --ddl` + `dump --data` + `load` 往返一致；损坏行报行号 | 6–8d |
| P3 | Web（单页、高亮、catalog/query/export、token/Origin、`-r/--readonly`） | `httptest` + 浏览器手测；只读拒绝写；并发请求串行不崩 | 4–5d |
| P4 | archive/extract/info（zip level 5）+ ContentVersion + `@@` 变量 | 不解压列目录；校验 sha；`SELECT @@content_version` 递增 | 3–4d |
| P5 | vacuum 占位、发布脚本 | `CGO_ENABLED=0` 构建；`git archive` 不含 dev 目录 | 1d |

测试策略：

- `internal/cli` 的 `Run()` 表驱动测试（不依赖真实终端）；
- dump 的 golden 文件；`dump → load → dump` 往返；
- CSV 语料：引号、换行、BOM、CRLF、UTF-8、空串 vs NULL；
- `httptest` 覆盖查询/导出/导入/鉴权/错误；
- 只读：`-r` 下 DDL/DML/import 全部拒绝；WAL 非空时拒绝启动并提示 checkpoint；
- 版本：写/回滚/重启/归档四个场景下 `SELECT @@content_version` 单调且与 `info` 一致；
- archive：`info foo.nmz` 不解压即可列目录；extract 后版本不被误增；
- 并发冒烟 + `-race`；
- `CGO_ENABLED=0 go build ./cmd/nss-nemo` 进 CI；
- 发布前跑 `git archive` 检查产物。

## B9. 明确不做（YAGNI）

- XML 导出（延后，无消费方）；
- SQL `COPY` 语法（等 dump/load 稳定）；
- `SET @@content_version` / 版本回写（只读变量，只增）；
- 归档直接打开（必须 extract；引擎保持目录语义）；
- Web 登录 / 权限 / TLS / 多用户（回环 + token 足够，远程交给反向代理）；
- GNU readline / cgo 行编辑；
- CLI 内语法高亮（只放 Web）；
- `vacuum` 的“性能优化”叙事；
- `schema`/`table` 两个可选位置参数；
- 多表 CSV 单文件（未来用目录或 zip）；
- 自研前端框架 / 构建链。

## B10. 与 WorkBuddy 并行开发的约定

- **合规优先**：下次提交先执行 §A0（MIT、删除 NOTICE、移除 nemo-py 代码），再做 P1 功能；两者分开提交，便于审计与回滚。
- WorkBuddy 正在修 P1（窗口函数、索引、MVCC 等），`engine` 在快速变化；CLI 分支**只依赖公共 API**，不读 `engine` 内部字段。
- CLI 开工前先等 P1 收敛、`go test ./...` 转绿；否则调试会混淆“引擎 bug”与“CLI bug”。
- 需要新 API 时，先在 `engine` 加最小导出面 + 测试，再在 CLI 使用；不要为了 CLI 把内部结构公开。
- 每次引擎 API 变更，更新本文 B7 表与 `cmd` 侧适配；固定一个引擎 commit 做 CLI 基线。
- 当前快照的 `go test` 失败（`TestWindowExpressionAndExternalOrder`）是 P1 期间状态，不作为 CLI 验收基线。

## B11. 决策与剩余问题

已定（2026-12-07）：

1. 许可：**MIT**。
2. 二进制名：**`nss-nemo`**。
3. Python 临时层：**从仓库移除**，本地保留用于兼容测试（§A0）。
4. Web 只读：**`-r` / `--readonly`**；引擎只读打开，WAL 非空时拒绝启动并提示先 `checkpoint`。
5. archive：**zip + deflate level 5**；不直接打开归档；`nss-nemo info foo.nmz` 可不解压列目录。
6. 外部贡献：**暂不接受**（当前无需 CLA/DCO；未来再评估）。
7. content version：**接受空洞**；`SELECT @@content_version` 暴露为 BIGINT，单调可比。
8. SQL dump 批量：**默认 128 行/条**，`--batch-rows` 可调，单条语句约 1 MiB 上限。
9. COPY：延后。

剩余小问题（不阻塞）：

- `@@` 变量是否再加 `@@schema` / `@@txid`（v1 先只做 `@@content_version`、`@@engine_version`、`@@database`）。
- archive 是否暴露 `--level`（v1 固定 5，够用再加）。
- 归档扩展名 `.nmz` 是否最终采用（也可用 `.nss-nemo`，内部都是 zip）。
- 仓库历史是否需要用 `git filter-repo` 清除 nemo-py 文件（取决于是否已公开）。

---

## B12. 与 WorkBuddy 的分工与并行开发协议

目标：引擎线和 CLI 线并行，**互不改对方的文件、互不阻塞**。核心手段：文件所有权 + 独立 git worktree + 契约先行 + Fake Backend。

### B12.1 分工与所有权

| 范围 | 引擎线（WorkBuddy） | CLI 线（lead） |
|---|---|---|
| 代码 | `engine/**`、`driver/**`、`bindings/**` | `cmd/nss-nemo/**`、`internal/cli/**` |
| 测试 | `engine/*_test.go`、`driver/*_test.go` | `internal/cli/*_test.go`、CLI e2e |
| 文档 | `docs/architecture.md`、`docs/compatibility.md`、`docs/performance.md` | `CLI.md`、`docs/cli-engine-api.md` |
| 仓库元数据 | `go.mod`/`go.sum`、`README.md`、`.gitignore`、`LICENSE`/`NOTICE`、移除 nemo-py | 不改这些文件；需要改时提交文字给引擎线 |
| 构建 | `go test ./engine ./driver`、c-shared | `go test ./internal/cli`、`go build ./cmd/nss-nemo` |

规则：

- **只在所有权范围内改文件**。CLI 线不碰 `engine/`，引擎线不碰 `cmd/`、`internal/cli/`。
- 共享文件（`go.mod`、`README.md`、`.gitignore`）由引擎线单独提交；CLI 线 rebase 后同步。
- 需要新引擎能力时，先写进本文 §B7 / `docs/cli-engine-api.md`（签名 + 语义 + 优先级），由引擎线实现；CLI 线先对接口编程，不白盒访问 `engine` 内部。
- `go mod tidy`、`gofmt ./...`、`git add -A` 这类全仓操作只在引擎线/主线执行；CLI 线只格式化自己的目录。

### B12.2 独立 worktree（避免 git index 与工作树互相踩）

两个 agent 在同一工作树里同时改文件，最大的风险不是代码冲突，而是：
- 共享一个 git index，`git add`/`commit` 会混入对方的文件；
- 一个 agent 的 `gofmt`/构建产物/`go test` 覆盖对方文件；
- 一个 agent 切分支，另一个的工作树被动变化。

用 git worktree 隔离（在同一个 DSH 工作区内、仓库内嵌套，Go 会忽略 `.` 开头的目录）：

```bash
# 0) 先让引擎线或用户把 DS.md / CLI.md 落到 main（避免两个 agent 同时操作 index）
#    git add DS.md CLI.md && git commit -m "docs: review and CLI plan"
#    若暂不提交：建好 worktree 后把这两个未跟踪文件复制进去，随 feat/cli 提交

# 1) 从 main 建 CLI 工作树
mkdir -p .worktrees
git worktree add .worktrees/cli -b feat/cli

# 2) 主工作树忽略该目录（本地规则，不写入版本库）
printf '\n.worktrees/\n' >> .git/info/exclude
```

之后：

- 引擎线：留在仓库根（`main`），继续改 `engine/`；
- CLI 线：`cd .worktrees/cli`（或工具 workdir 指向它），改 `cmd/`、`internal/cli/`；
- 两边的 `git status`、index、构建产物互不影响；`.worktrees/` 不会出现在主树的提交里。

注意：

- 当前 WorkBuddy 有未提交的 `engine/*` 与 `mvcc.go`；worktree 从 HEAD 建，**不带这些未提交改动**——CLI 线不需要它们，等引擎线提交后再 rebase。
- 如果当前 DSH 沙箱不允许在会话目录下建 worktree，退化方案见 §B12.7。

### B12.3 契约先行：引擎要给 CLI 的 API

CLI 线按以下接口编程（`internal/cli/backend.go` 定义接口，Fake 实现；真实 adapter 等 API 就绪后再写）。引擎线只需保证 `engine` 的公共方法满足语义，不需要 import CLI。

```go
// 打开选项
type OpenOptions struct {
    ReadOnly bool // 只读：不 checkpoint、不写 WAL/sidecar；有未恢复 WAL 时返回 ErrNeedsRecovery
    Lock     bool // 独占锁：被占用返回 ErrLocked；Close 释放
}
func OpenWithOptions(dir string, opts OpenOptions) (*DB, error)

// Catalog（返回值是快照，不暴露内部可写结构）
func (d *DB) Schemas() []SchemaInfo
func (d *DB) Tables(schema string) ([]TableInfo, error)
func (d *DB) Indexes(schema string) ([]IndexInfo, error)
func (d *DB) Views(schema string) ([]ViewInfo, error)
func (d *DB) Sequences(schema string) ([]SequenceInfo, error)

// 流式扫描（逐行回调，ctx 在行间检查；Row 不得引用内部 slice）
func (d *DB) Scan(ctx context.Context, schema, table string, fn func(Row) error) error

// 批量插入（单次调用原子；供 load 与未来 COPY 使用）
func (d *DB) InsertRows(ctx context.Context, schema, table string, cols []string, rows [][]Value) (int64, error)
func (tx *Tx) InsertRows(ctx context.Context, schema, table string, cols []string, rows [][]Value) (int64, error)

// 语句分割（REPL / -f / SQL dump 回放）
func SplitStatements(sql string) ([]string, error)

// 类型化错误
type ErrorKind int // Syntax / NotFound / Conflict / ReadOnly / NeedsRecovery / Locked / IO
func (e *Error) Kind() ErrorKind

// 内容版本
func (d *DB) ContentVersion() uint64
// SQL: SELECT @@content_version / @@engine_version / @@database
```

语义约定（写进 `docs/cli-engine-api.md`）：

- Catalog：返回副本/只读快照；调用后不受后续写入影响。
- Scan：按物理顺序；回调拿到的行是拷贝或不可变视图；`ctx` 取消返回 `ctx.Err()`。
- InsertRows：整批原子（失败不留下半批）；类型按表定义 Cast；`ctx` 在行间检查。
- SplitStatements：按顶层 `;` 切分，保留原始 SQL 文本（不重写注释/空白）；正确处理单引号、双引号、反引号、`--` 行注释、`/* */` 块注释；空语句忽略。
- 只读：所有写路径返回 `ErrReadOnly`；`Close` 不 checkpoint；WAL 非空返回 `ErrNeedsRecovery`，CLI 提示用户先 `checkpoint`。
- 锁：OS 级（flock/LockFileEx），进程崩溃后锁可回收；被占用返回 `ErrLocked`。
- `@@content_version`：同一条语句内只读一次；提交才递增；回滚/checkpoint/vacuum 不递增。
- 错误：syntax 带位置；conflict 带 `schema.table`/列名；notfound 带对象名。

优先级（对应 CLI 阶段）：

| 优先级 | 引擎 API | CLI 用途 | 何时需要 |
|---|---|---|---|
| P0 | 模块路径可 `go get`；`SplitStatements` | 所有 CLI 包的 import | 第一周 |
| P1 | Catalog、Scan、InsertRows、类型化错误 | `dump --ddl`、`dump --data`、`load` | 第二周 |
| P2 | `OpenOptions{ReadOnly}`、`OpenOptions{Lock}` | `web -r`、`archive`、互斥 | 第三周 |
| P2 | `ContentVersion` + `@@` | `info`、归档命名、SQL 读取 | 第三周 |
| P3 | ctx 贯穿、错误位置 | 可取消、友好报错 | 持续 |

### B12.4 CLI 侧：Fake Backend，先开工不等引擎

- `internal/cli` 只依赖 `Backend` 接口，不 import `engine`；单元测试用 `FakeBackend`（内存表、可控错误、可控版本号）。
- 真实 adapter 放在 `cmd/nss-nemo` 侧（`cmd/nss-nemo/adapter.go`），等 `engine/api-v1` tag 后再写；这样引擎树红了也不影响 CLI 逻辑开发与测试。
- 契约变更：先改 `CLI.md`/`docs/cli-engine-api.md`，再改 Fake/接口，最后通知引擎线；避免“CLI 依赖了还没实现的签名”。

### B12.5 同步节奏

- `main` 由引擎线独占提交；CLI 线只在 `feat/cli` 提交。
- 引擎线在每个里程碑打 tag：`engine/p1-green`、`engine/api-v1`；CLI 线**只 rebase 到绿色 tag**，不在红色中间态上集成。
- 每日/每完成一个引擎 API：CLI 线 rebase → 跑 `go test ./internal/cli`；adapter 就绪后加 `go build ./cmd/nss-nemo` 与 e2e。
- 集成验收（两周一次）：`go test ./...`、`go test -race ./...`、`CGO_ENABLED=0 go build ./cmd/nss-nemo`、CLI 冒烟。
- 合并方式：`feat/cli` rebase 后 fast-forward 合并到 `main`（或 PR）；合并前确认 `git diff --name-only main...feat/cli` 不含 `engine/`，反之亦然。

### B12.6 边界验收

- CLI 分支：`git diff --name-only main...feat/cli | grep '^engine/'` 为空。
- 引擎分支：`git diff --name-only feat/cli...main | grep -E '^(cmd|internal/cli)/'` 为空。
- 共享文件只由引擎线改；CLI 线 rebase 后 `go.mod`/`README` 自动同步。
- 契约文档（`docs/cli-engine-api.md`）每变一次，两线各跑一次对应单测。

### B12.7 退化方案（无法用 worktree 时）

- 严格文件所有权 + 串行化 git 操作：同一时刻只有一方执行 `git add/commit`；另一方只写文件、不提交。
- 禁止 `git add -A`、`gofmt ./...`、`go mod tidy`；构建输出放临时目录。
- CLI 线以 patch/文件形式交付，由引擎线应用；协调成本更高，不推荐。

### B12.8 风险

- **契约漂移**：引擎 P1/MVCC 改动可能改变 Catalog/Scan 语义；用 tag + 契约文档 + Fake 测试隔离。
- **模块路径变更**：引擎线改 `go.mod` 后，CLI 侧 import 需同步；集中在 adapter 一处，改一行。
- **共享文件**：README/.gitignore/go.mod 只归引擎线；CLI 的说明放 `CLI.md`，避免冲突。
- **集成窗口**：引擎红时不要合并 CLI；等绿色 tag。
- **协调开销**：预计 10–15% 时间花在 rebase/契约同步，属于合理成本。

## 附录 A：命令示例

```bash
# shell
./nss-nemo mydb
./nss-nemo ./data/mydb
./nss-nemo -c "SELECT count(*) FROM users" mydb
./nss-nemo -f data.sql mydb

# 结构 / 数据分开导出
./nss-nemo dump mydb --ddl -o schema.sql
./nss-nemo dump mydb --data --table users --format sql  -o users.sql
./nss-nemo dump mydb --data --table users --format csv  -o users.csv

# 导入（仅 CSV；SQL 用 -f 回放）
./nss-nemo load mydb --table users --csv users.csv --header --null '\N'

# 本地 Web（-r = 只读）
./nss-nemo web mydb --bind 127.0.0.1 --port 8888 -r

# 发布/备份
./nss-nemo archive mydb -o mydb-v42-1a2b3c4d.nmz
./nss-nemo extract mydb-v42-1a2b3c4d.nmz -o ./restored
./nss-nemo info mydb
./nss-nemo info mydb-v42-1a2b3c4d.nmz     # 不解压列目录
./nss-nemo checkpoint mydb

# 版本读取
./nss-nemo -c "SELECT @@content_version" mydb
```

## 附录 B：`nss-nemo info` 输出草案

```text
path:            /home/me/.nemo/mydb
engine:          nss-nemo/0.3.0
content_version: 42
data.nm:         12.3 MB
wal:             1 segment (256 KB)
schemas:         1 (main)
tables:          5
views:           2
indexes:         3
sequences:       1
```

对归档（`.nmz`）：

```text
archive:         mydb-v42-1a2b3c4d.nmz
format:          nss-nemo-archive v1
content_version: 42
engine:          nss-nemo/0.3.0
entries:
  manifest.json
  data.nm
  meta.json
```

## 附录 C：变更记录

| 日期 | 变更 |
|---|---|
| 2026-12-07 | 初稿：许可决策、CLI 评估与命令面、archive/content version 设计、里程碑 |
| 2026-12-07 | 许可最终定为 **MIT**；新增 §A0（下次提交移除 nemo-py 代码）；补充 MIT 文本与检查项 |
| 2026-12-07 | 二进制定名 `nss-nemo`；Web 增加 `-r/--readonly`；archive 采用 zip level 5；暂不接受外部贡献；新增 `@@content_version`；SQL dump 批量默认 128 行 |

## 附录 D：MIT LICENSE 文本

```text
MIT License

Copyright (c) 2026 nss-nemo contributors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```
