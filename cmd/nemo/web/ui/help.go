// SPDX-License-Identifier: MIT

package ui

import (
	"git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
	"git.ziima.cn/eglic/nss-nemo/engine"
)

// HelpPageHandler implements GET /ui/help (index) and GET /ui/help/{topic}.
// Each topic is one help entry; the body is curated from docs/.
type HelpPageHandler struct{ Base }

func NewHelpPage(s *web.Server) *HelpPageHandler {
	return &HelpPageHandler{Base: Base{S: s}}
}

func (h *HelpPageHandler) GET(c *httpd.Ctx) *result.Result {
	topic := c.Params.Get("topic")
	if topic == "" {
		data := h.S.PageData("帮助", "help")
		data.HelpTitle = "帮助中心"
		data.HelpIntro = "nemo 嵌入式数据库的使用与开发参考。"
		data.HelpBlocks = helpIndex()
		return renderPage(c, "ui/help", data)
	}
	entry, ok := helpTopics[topic]
	if !ok {
		return notFound(c)
	}
	data := h.S.PageData(entry.Title, "help")
	data.HelpTitle = entry.Title
	data.HelpIntro = entry.Intro
	data.HelpBlocks = entry.Blocks
	if topic == "functions" {
		data.Functions = engine.FunctionNames()
	}
	if topic == "variables" {
		data.Globals = h.S.DB().SystemVariables()
	}
	return renderPage(c, "ui/help", data)
}

type helpEntry struct {
	Title  string
	Intro  string
	Blocks []web.HelpBlock
}

func hb(title, body, code string) web.HelpBlock {
	return web.HelpBlock{Title: title, Body: body, Code: code}
}

var helpTopics = map[string]helpEntry{
	"types": {
		Title: "类型", Intro: "nemo 支持的列类型与引擎归属。",
		Blocks: []web.HelpBlock{
			hb("标量类型", "BOOLEAN、SMALLINT、INTEGER、BIGINT、REAL、DOUBLE、NUMERIC、CHAR(N)、VARCHAR(N)、BYTEA(N)、DATE、TIME、TIMESTAMP、TIMESTAMPTZ、INTERVAL、UUID、INET、POINT。", ""),
			hb("复合类型", "ARRAY(SUBTYPE, LEN) 仅接受标量子类型，LEN 为 1..128；DICT 仅用于 KV 表；JSONB 用于 JSON 表。ENUM 为全局 CREATE TYPE 定义的命名类型。", ""),
			hb("引擎限制", "NEMO 表不接受 TEXT/BLOB/JSON/JSONB；长文本请用 FT 表，二进制用 LFS 引擎，文档用 JSON 表。", ""),
		},
	},
	"config": {
		Title: "配置文件 nemo.cnf", Intro: "数据库级默认参数保存在数据库目录的 nemo.cnf 中。",
		Blocks: []web.HelpBlock{
			hb("生成时机", "新建数据库时自动生成；已有库缺少该文件时按内置默认运行，不自动补写。", ""),
			hb("语法", "nemo 最小块/键值语法，支持 # 与 // 注释、: 或 = 分隔；未知键报错。", "nemo {\n  nemo_page_size : 8192;\n  pool { max_active : 32 }\n}"),
			hb("软链", "支持把 nemo.cnf 换成软链（Windows junction / Linux symlink），读取时跟随；链接断开会报错。", ""),
		},
	},
	"engines": {
		Title: "表引擎", Intro: "SPACE / SCHEMA / TABLE 组织对象，表由五种引擎承载。",
		Blocks: []web.HelpBlock{
			hb("对象层级", "SPACE 是物理文件与页大小单位；SCHEMA 是命名空间并绑定默认 space；TABLE 属于 schema，落在某个 space 上。", "SPACE → SCHEMA → TABLE"),
			hb("NEMO", "默认行存引擎，主文件 main.nm，支持事务、索引、WAL。", ""),
			hb("JSON", "文档集合引擎，主文件 main.jb，PROTOTYPE 定义字段，支持 $ 查询与路径索引。", ""),
			hb("FIFO", "队列引擎，主文件 main.mq，支持容量、delay、lease、retry 与失败动作。", ""),
			hb("KV", "键值表，主文件 main.kv（多表 AOF），__key/__val/__ttl 为内建列。", ""),
			hb("LOG", "追加日志表，主文件 main.lg，按 SEGMENT 分段，支持按日期 ROTATE 归档。", ""),
		},
	},
	"functions": {
		Title: "函数清单", Intro: "SQL 可用的聚合、窗口与标量函数。完整列表见下方表格。",
		Blocks: []web.HelpBlock{
			hb("分类", "聚合与窗口、数值、空值与类型、字符串与编码、数组、字典、JSON、时间、OOID、UUID、网络与范围、序列。", ""),
		},
	},
	"variables": {
		Title: "全局变量", Intro: "@@ 系统变量反映数据库当前配置与状态。",
		Blocks: []web.HelpBlock{
			hb("用途", "变量分为页缓存预算（@@nemo_page_size 等）、行为开关（@@length_strict 等）与库元信息（@@database_name 等）；部分变量可写。", ""),
		},
	},
	"language": {
		Title: "SQL 语法概览", Intro: "语句分为 DDL、DML、查询、事务与控制四类。",
		Blocks: []web.HelpBlock{
			hb("DDL", "CREATE/DROP/ALTER SPACE、SCHEMA、TABLE、TYPE、SEQUENCE、INDEX、VIEW。", ""),
			hb("DML", "INSERT / UPDATE / DELETE / TRUNCATE，支持 RETURNING 与 ON CONFLICT。", ""),
			hb("查询", "SELECT 支持 DISTINCT、GROUP BY、HAVING、ORDER BY、LIMIT/OFFSET/FETCH 及集合运算。", ""),
		},
	},
	"sql-select": {
		Title: "SELECT 语法", Intro: "查询为主读路径，支持过滤、分组、排序与集合运算。",
		Blocks: []web.HelpBlock{
			hb("形态", "SELECT [DISTINCT] <projection> [FROM ...] [WHERE ...] [GROUP BY ...] [HAVING ...] [ORDER BY ...] [LIMIT ...] [OFFSET ...] [FETCH ...]", "SELECT id, name FROM users WHERE id > 10 ORDER BY id LIMIT 20;"),
			hb("集合运算", "支持 UNION [ALL|DISTINCT]、INTERSECT、EXCEPT。", ""),
		},
	},
	"sql-space": {
		Title: "表空间 SPACE", Intro: "SPACE 是物理文件与页大小的单位。",
		Blocks: []web.HelpBlock{
			hb("创建", "CREATE [NEMO|JSON|FIFO|LOG] SPACE name [PAGE n] [COMMENT '...']", "CREATE NEMO SPACE cs PAGE 4096;"),
			hb("变更", "ALTER ... SPACE name PAGE n、FORMAT ... SPACE name AS engine [PAGE n]、DROP ... SPACE。DROP/ALTER PAGE/FORMAT 只允许空 space。", ""),
			hb("约束", "schema 默认 space 需先 ALTER SCHEMA ... DETACH 才能变更。", ""),
		},
	},
	"sql-schema": {
		Title: "模式 SCHEMA", Intro: "SCHEMA 是命名空间，绑定各引擎的默认 space。",
		Blocks: []web.HelpBlock{
			hb("创建", "CREATE SCHEMA [IF NOT EXISTS] name [INTO [ENGINE] SPACE space]", "CREATE SCHEMA ota INTO NEMO SPACE cs;"),
			hb("删除", "DROP SCHEMA [IF EXISTS] name；非空 schema 拒绝删除。", ""),
		},
	},
	"sql-table": {
		Title: "表 TABLE", Intro: "表属于 schema，落在 space 上，由引擎决定能力。",
		Blocks: []web.HelpBlock{
			hb("创建", "CREATE [NEMO|JSON|FIFO] TABLE name (cols) [IN ENGINE SPACE space] [COMMENT=...]", "CREATE TABLE orders (id INTEGER PRIMARY KEY, note VARCHAR(64));"),
			hb("变更", "ALTER TABLE 支持 ADD/DROP/RENAME COLUMN、RENAME TO、COMMENT。", ""),
			hb("约束", "列级/表级 PRIMARY KEY（含复合）自动建唯一索引；UNIQUE、NOT NULL、DEFAULT、AUTOINCREMENT、COMMENT 可声明。", ""),
		},
	},
	"sql-type": {
		Title: "类型 TYPE", Intro: "ENUM 是全局命名类型，由 CREATE TYPE 定义。",
		Blocks: []web.HelpBlock{
			hb("创建", "CREATE TYPE name AS ENUM ('a','b') [UPPER|LOWER] [COMMENT '...']", "CREATE TYPE mood AS ENUM ('happy','sad');"),
			hb("变更与删除", "ALTER TYPE 可调整取值大小写与注释；DROP TYPE 在仍被列引用时拒绝。", ""),
		},
	},
	"sql-data": {
		Title: "数据操纵", Intro: "INSERT / UPDATE / DELETE 及冲突处理。",
		Blocks: []web.HelpBlock{
			hb("INSERT", "INSERT INTO t [(cols)] VALUES (...), (...) 或 INSERT INTO t [(cols)] SELECT ...；多行在单语句内原子生效。", "INSERT INTO users (id, name) VALUES (1, 'a'), (2, 'b');"),
			hb("ON CONFLICT", "ON CONFLICT [(cols)] DO NOTHING 或 DO UPDATE SET ...，可用 EXCLUDED。", ""),
			hb("RETURNING", "INSERT、UPDATE、DELETE 均支持列列表或 *。", ""),
			hb("边界", "不支持 INSERT ... DEFAULT VALUES、UPDATE ... FROM、DELETE USING/LIMIT 与锁查询。", ""),
		},
	},
	"sql-misc": {
		Title: "其它特殊能力", Intro: "序列、索引、视图、归档与维护命令。",
		Blocks: []web.HelpBlock{
			hb("序列", "CREATE SEQUENCE 支持 START WITH、INCREMENT BY、MINVALUE、MAXVALUE、CYCLE；nextval 可作默认值映射为自增。", ""),
			hb("索引与视图", "CREATE [UNIQUE] INDEX 支持多列组合与最左前缀扫描；CREATE VIEW 的 SQL 以 token 拼接。", ""),
			hb("维护", "CHECKPOINT、ANALYZE、VACUUM、REMOUNT、ROTATE LOG TABLE、COMMENT ON。", ""),
		},
	},
	"tools": {
		Title: "命令行工具", Intro: "nemo 命令提供数据库排查、导入导出与本地维护能力。",
		Blocks: []web.HelpBlock{
			hb("构建", "go build -o nemo ./cmd/nemo；Windows 产物为 nemo.exe。", ""),
			hb("常用子命令", "shell（SQL 交互）、query、dump --ddl/--data、load、web、vacuum 等。", "nemo -c \"SELECT 1\" ./data/mydb"),
			hb("数据库路径", "mydb 落到 .nemo/mydb；./data/mydb 为显式目录；nss-nemo://...?NemoPageSize=8192 可带首次创建选项。", ""),
		},
	},
}

func helpIndex() []web.HelpBlock {
	order := []string{"types", "config", "engines", "functions", "variables", "language", "sql-select", "sql-space", "sql-schema", "sql-table", "sql-type", "sql-data", "sql-misc", "tools"}
	titles := map[string]string{
		"types": "类型", "config": "配置文件", "engines": "引擎", "functions": "函数",
		"variables": "全局变量", "language": "SQL 语法", "sql-select": "SELECT 语法",
		"sql-space": "表空间", "sql-schema": "模式", "sql-table": "表", "sql-type": "类型 DDL",
		"sql-data": "数据操纵", "sql-misc": "其它能力", "tools": "命令行工具",
	}
	out := make([]web.HelpBlock, 0, len(order))
	for _, k := range order {
		out = append(out, web.HelpBlock{Title: titles[k], Link: "/ui/help/" + k})
	}
	return out
}
