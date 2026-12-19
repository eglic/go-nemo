// SPDX-License-Identifier: MIT

package ui

import (
	"git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
	"git.ziima.cn/eglic/nss-nemo/engine"
)

// HelpPageHandler implements GET /ui/help (beginner guide) and GET /ui/help/{topic}.
// Each topic is one help entry; the body is curated from docs/.
type HelpPageHandler struct{ Base }

func NewHelpPage(s *web.Server) *HelpPageHandler {
	return &HelpPageHandler{Base: Base{S: s}}
}

func (h *HelpPageHandler) GET(c *httpd.Ctx) *result.Result {
	topic := c.Params.Get("topic")
	if topic == "" {
		data := h.S.PageData("帮助", "help")
		data.HelpTitle = "新手引导"
		data.HelpIntro = "nemo 是嵌在应用里的本地数据库，Web 控制台用于浏览数据库、执行 SQL 和维护表结构。按下面四步即可上手；左侧目录是完整专题参考。"
		data.HelpBlocks = append(helpGuide(), helpIndex()...)
		return renderPage(c, "ui/help/index", data)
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
	return renderPage(c, "ui/help/"+topic, data)
}

type helpEntry struct {
	Title  string
	Intro  string
	Blocks []web.HelpBlock
}

func hb(title, body, code string) web.HelpBlock {
	return web.HelpBlock{Title: title, Body: body, Code: code}
}

func hbi(title, body string, items []string) web.HelpBlock {
	return web.HelpBlock{Title: title, Body: body, Items: items}
}

func helpGuide() []web.HelpBlock {
	return []web.HelpBlock{
		hb("nemo 是什么", "nemo 是嵌入式关系型数据库：作为 Go 库链接进应用，不启动独立数据库服务。一个数据库就是一个本地目录，里面有 main.nm、main.jb、main.mq、main.kv、main.lg、wal/ 等文件；Web 控制台只是打开这个目录来查看和维护它。", ""),
		{
			Title: "第 1 步：认识对象层级",
			Body:  "表由 SPACE → SCHEMA → TABLE 三层组织：SPACE 是物理文件和页大小的单位，SCHEMA 是命名空间（默认 main），TABLE 属于 schema，能力由引擎决定。",
			Code:  "SPACE（main.nm） → SCHEMA（main） → TABLE（hello）",
		},
		{
			Title:    "第 2 步：创建第一张表",
			Body:     "点顶部「查询」进入 SQL 查询页，每次执行一条语句。依次执行下面的建表、写入、查询语句；执行成功后结果会显示在编辑框下方。",
			Code:     "CREATE TABLE hello (\n    id INTEGER PRIMARY KEY,\n    name VARCHAR(64)\n);\n\nINSERT INTO hello (id, name) VALUES (1, 'nemo');\n\nSELECT * FROM hello;",
			Link:     "/ui/query",
			LinkText: "打开查询页",
		},
		{
			Title: "第 3 步：用页面浏览数据",
			Body:  "查询之外，大多数日常操作都可以直接点页面完成：",
			Items: []string{
				"空间：查看表空间与 LOG 归档，创建表空间。",
				"模式：查看/创建 schema，进入模式看表清单。",
				"表结构：在模式里点表名进入，查看列与建表脚本，添加/删除/改名列。",
				"表数据：在表结构页点「表数据」，按 100 行分页浏览。",
				"类型：管理全局 ENUM；文件：浏览数据库目录（只读）。",
			},
			Link:     "/ui/schemas",
			LinkText: "打开模式列表",
		},
		{
			Title:    "第 4 步：按主题查参考",
			Body:     "左侧目录是完整专题：类型与表引擎、配置、函数/变量、SQL 语法、DDL/DML、命令行工具。写完 SQL 不确定语法或边界时，先看「SQL 语法」和「表引擎」。",
			Link:     "/ui/help/language",
			LinkText: "查看 SQL 语法",
		},
		hb("使用注意", "Web 进程独占打开数据库目录，同一时间不能再有另一个 CLI/Web 进程打开同一个库；以 --readonly 启动时只允许查询和浏览。查询页一次执行一条 SQL，多条语句请分次执行。", "nemo web ./data/mydb --readonly"),
	}
}

var helpTopics = map[string]helpEntry{
	"types": {
		Title: "类型", Intro: "nemo 支持的列类型、长度上限与引擎归属。",
		Blocks: []web.HelpBlock{
			hbi("标量类型", "类型名大小写不敏感，常用别名与说明如下：", []string{
				"整数：SMALLINT（TINYINT）、INTEGER（INT）、BIGINT（LONG/SERIAL）",
				"浮点与定点：REAL（FLOAT4）、DOUBLE（DOUBLE PRECISION/FLOAT8）、NUMERIC（DECIMAL，scaled int64）",
				"文本与字节：CHAR(N)、VARCHAR(N)、BYTEA(N)；VARCHAR 可加 LOWER/UPPER 列修饰",
				"时间：DATE、TIME、TIMESTAMP、TIMESTAMPTZ、INTERVAL（仅表达式/函数结果，不能建表列）",
				"其它：BOOLEAN、UUID、INET、CIDR、MACADDR、BIT、VARBIT、RANGE、POINT",
			}),
			hb("长度与超长", "声明长度上限：CHAR(N) 的 N ≤ 512、VARCHAR(N) 的 N ≤ 1024 码点、BYTEA(N) 的 N ≤ 512 字节，超出在 DDL 阶段拒绝。写入/更新时按声明长度校验：默认超长报 value too long；SET @@length_strict = off 可改为静默按声明长度截断（进程内设置，重开数据库恢复 on）。", "SET @@length_strict = off;"),
			hb("引擎限制", "NEMO 表只收短类型：不接受 TEXT、BLOB、JSON/JSONB（CREATE TABLE / ALTER TABLE 报 NEMO 引擎不支持列类型）；文档请用 JSON 表。单行必须放进一个表页（默认 8KB，超出报 row too large）。", ""),
			hbi("复合与特殊类型", "以下类型主要作为函数结果、内部类型或特定引擎使用：", []string{
				"ENUM：数据库级全局类型，CREATE TYPE name AS ENUM (...) 定义，普通表可直接作为列类型。",
				"ARRAY(SUBTYPE, LEN)：LEN 为 1..128，SUBTYPE 仅限标量类型；数组是扁平的，不支持嵌套数组。",
				"DICT：仅用于 KV 表；JSONB：JSON 引擎的文档值类型，不能建普通表列。",
				"POINT 坐标按 float64 存储，显示精度由 @@point_precision 控制（默认 6）。",
			}),
			hb("示例", "包含主键、长度校验、枚举与时间列的表定义。", "CREATE TYPE mood AS ENUM ('happy', 'sad');\nCREATE TABLE account (\n    id BIGINT PRIMARY KEY AUTOINCREMENT,\n    name VARCHAR(64) NOT NULL UNIQUE,\n    mood mood,\n    created_at TIMESTAMP\n);"),
		},
	},
	"config": {
		Title: "配置文件 nemo.cnf", Intro: "数据库级默认参数保存在数据库目录的 nemo.cnf 中。",
		Blocks: []web.HelpBlock{
			hb("生成时机", "新建数据库时自动生成；已有库缺少该文件时按内置默认运行，不自动补写。", ""),
			hb("语法", "nemo 最小块/键值语法，支持 # 与 // 注释、: 或 = 分隔、换行或分号分隔；未知键报错。", "nemo {\n    nemo_page_size : 8192;\n    auto_mount_sqlite : 2;\n    pool { max_active : 32 }\n}"),
			hbi("常用配置项", "页大小只在首次创建对应文件时生效，之后以数据文件 header 为准。", []string{
				"nemo_page_size / json_page_size / fifo_page_size：创建期页大小（512..65536）",
				"auto_mount_sqlite：打开时自动挂载的 *.db 数量，默认 2，上限 12，0 关闭",
				"row_window_capacity：解码行驻留窗口上限",
				"persist_versions：是否把 MVCC 版本链持久化到版本日志页链",
				"pool { max_active / acquire_timeout / hold_timeout / tx_timeout }：逻辑连接池参数",
				"kv_garbage_percent：KV AOF 自动 Compaction 的垃圾占比阈值（1..99，默认 50）",
				"timezone：数据库全局浮动时区，CST（默认）或 UTC",
			}),
			hb("优先级", "内置默认 < nemo.cnf < 连接参数/OpenOptions。", ""),
			hb("软链", "支持把 nemo.cnf 换成软链（Windows junction / Linux symlink），读取时跟随；链接断开会报错，不静默回退。", ""),
			hbi("进程级缓存", "页缓存预算走环境变量，不进入 nemo.cnf，进程启动时读取一次：NEMO_CACHE_SIZE（默认 16MiB）、JSON_CACHE_SIZE（16MiB）、FIFO_CACHE_SIZE（4MiB），范围 1MiB–64MiB。", nil),
		},
	},
	"engines": {
		Title: "表引擎", Intro: "SPACE / SCHEMA / TABLE 组织对象，表由五种引擎承载。",
		Blocks: []web.HelpBlock{
			hb("对象层级", "SPACE 是物理文件与页大小单位；SCHEMA 是命名空间并绑定默认 space；TABLE 属于 schema，落在某个 space 上。", "SPACE → SCHEMA → TABLE"),
			hbi("五种引擎", "引擎决定表能力与存储文件：", []string{
				"NEMO：默认行存引擎，主文件 main.nm，支持事务、索引、WAL；单行需放进一个表页（默认 8KB）。",
				"JSON：文档集合引擎，主文件 main.jb（J*.wal），PROTOTYPE 定义原型，支持 $ 文档、JSONB 值、JSON_TABLE 与路径索引。",
				"FIFO：队列引擎，主文件 main.mq（F*.wal），支持 CAPACITY、DELAY、LEASE、RETRY 与 FAIL_ACTION。",
				"KV：键值表，主文件 main.kv（多表 AOF），内建 __key、__val、__ttl 隐藏列。",
				"LOG：追加日志表，主文件 main.lg（L*.wal），按 SEGMENT 分段，支持按日期 ROTATE 归档。",
			}),
			hb("JSON 表示例", "原型字段作为集合虚拟表的列，$ 是完整文档，__id/__version 是隐藏列。", "CREATE JSON TABLE user_setting\nPROTOTYPE {\n    user_id: BIGINT REQUIRED PRIMARY KEY,\n    view: { size: INT, lang: TEXT }\n}\nALLOW EXTRA;\n\nINSERT INTO user_setting(user_id) VALUES (1);\nSELECT user_setting.$.user_id FROM user_setting WHERE user_id = 1;"),
			hb("FIFO / KV / LOG 示例", "各引擎的建表语句。", "CREATE FIFO TABLE jobs (id BIGINT, name VARCHAR(20)) CAPACITY 10000 DELAY 3 LEASE 30 RETRY 3 FAIL_ACTION REQUEUE;\n\nCREATE KV TABLE kv (name TEXT, n INTEGER);\n\nCREATE LOG TABLE audit (id BIGINT, level VARCHAR(8)) SEGMENT 64K;"),
			hbi("跨引擎边界", "各引擎独立事务与 WAL，以下限制需要遵守：", []string{
				"没有跨引擎事务、跨引擎 JOIN 或 INSERT ... SELECT；跨引擎移动表不支持。",
				"JSON 集合不支持显式事务（单文档原子）；FIFO 表仍限 main schema，不允许 UPDATE/DELETE 与显式事务。",
				"FIFO 唯一出队路径是 FIFO POP；FIFO PEEK 与 SELECT 只读不消费。",
				"DROP TABLE 不写引擎，按元数据里的 engine 分发处理。",
			}),
			hb("空间与页大小", "空间可按引擎创建，页大小 512..65536，创建后以文件 header 为准。", "CREATE NEMO SPACE cs PAGE 4096;\nCREATE SCHEMA ota INTO NEMO SPACE cs;"),
		},
	},
	"functions": {
		Title: "函数清单", Intro: "SQL 可用的聚合、窗口与标量函数。完整列表见下方表格。",
		Blocks: []web.HelpBlock{
			hbi("函数分类", "函数名大小写不敏感，调用形态为 name(args)；参数不足时多数函数返回 NULL。", []string{
				"聚合与窗口：count/sum/avg/min/max/total；row_number/rank/dense_rank/lag/lead/first_value/nth_value 等",
				"数值：abs、ceil、floor、round、trunc、sqrt、power、mod、greatest、least、random",
				"空值与类型：coalesce、ifnull、isnull、nullif、typeof",
				"字符串与编码：length、lower、upper、trim、substring、replace、concat、contains、hex/base64、string_split、位运算",
				"数组与字典：array_* 系列、dict_* 系列",
				"JSON：json_new_object、json_object_set/unset、json_new_array、json_array_push/pop/shift",
				"时间、网络与范围、序列（nextval）；口令：MD5/SHA1/PASSWD、nss_cipher_generate、nss_cipher_evaluate",
			}),
			hbi("使用注意", "部分标量函数不严格遵循 SQL 的 NULL 传播，可能把 NULL 当作 0、空串或字符串 NULL；使用前应显式 COALESCE。", []string{
				"聚合的 DISTINCT（如 COUNT(DISTINCT x)）当前被解析但不生效；GROUP BY 不强制非聚合列出现在分组键中。",
				"数组是扁平的，不支持嵌套；文本形式的数组会按 JSON 数组解析。",
				"JSONB 值只有渲染结果或 CAST(... AS TEXT) 时才序列化，不能直接写入 VARCHAR 或标量列。",
			}),
			hb("示例", "聚合、字符串、JSON 与口令函数。", "SELECT count(*), sum(balance) FROM account;\nSELECT lower(name), substring(name, 1, 3) FROM account;\nSELECT json_object_set(json_new_object(), 'a', 1);\nSELECT MD5('abc'), PASSWD('123456');"),
		},
	},
	"variables": {
		Title: "全局变量", Intro: "@@ 系统变量反映数据库当前配置与状态。",
		Blocks: []web.HelpBlock{
			hb("用途", "变量分为页缓存预算（@@nemo_page_size 等）、行为开关（@@length_strict 等）与库元信息（@@database_name 等）；完整清单与当前值见下方表格，用途列可快速判断是否可写。", "SELECT @@content_version, @@engine_version;\nSET @@length_strict = off;"),
			hbi("读取与设置", "变量用 SELECT @@name 读取，可写变量用 SET @@name = value 修改；权限见表格最后一列。", []string{
				"元信息只读：@@content_version、@@database_name、@@database_path、@@database_date、@@database_size、@@engine_version、@@timezone。",
				"页与缓存大小只读：@@nemo_page_size、@@json_page_size、@@fifo_page_size、@@nemo_cache_size、@@json_cache_size、@@fifo_cache_size。",
				"行为开关可写：@@error_log、@@length_strict、@@point_precision、@@decimal_precision、@@engine_idle_time、@@kv_fsync_gate。",
				"@@timezone 由 nemo.cnf 的 timezone 配置；@@kv_garbage_percent 由 nemo.cnf 的 kv_garbage_percent 配置。",
				"@@password_salt 在 Web 与 database/sql 下返回 16 个星号，仅 CLI 显示明文。",
			}),
			hb("示例", "查看当前值并切换长度检查开关。", "SELECT @@nemo_page_size, @@json_page_size, @@fifo_page_size;\nSET @@error_log = OFF;\nSELECT @@error_log;"),
		},
	},
	"language": {
		Title: "SQL 语法概览", Intro: "语句分为 DDL、DML、查询、事务与控制四类。",
		Blocks: []web.HelpBlock{
			hbi("DDL", "建表、改表与对象管理：", []string{
				"CREATE/DROP/ALTER/FORMAT SPACE|TABLESPACE、CREATE SCHEMA ... INTO [ENGINE] SPACE、CREATE/DROP/ALTER TABLE。",
				"CREATE/DROP TYPE ... AS ENUM、CREATE/DROP SEQUENCE、CREATE/DROP [UNIQUE] INDEX、CREATE/DROP VIEW。",
				"TRUNCATE、ANALYZE、COMMENT ON TABLE/COLUMN、CHECKPOINT、VACUUM、REMOUNT、ROTATE LOG TABLE。",
				"ALTER TABLE 支持 ADD/DROP/RENAME COLUMN、RENAME TO、COMMENT='...'。",
			}),
			hbi("DML", "写入与修改数据：", []string{
				"INSERT 支持多行 VALUES、INSERT ... SELECT，可选 ON CONFLICT（DO NOTHING 或 DO UPDATE）。",
				"UPDATE / DELETE 支持 WHERE 与 RETURNING；INSERT/UPDATE/DELETE 均可带 RETURNING。",
				"单次执行只处理一条语句，末尾分号允许；多条语句需要在客户端或 CLI 分次执行。",
			}),
			hbi("查询与控制", "常用查询能力与边界：", []string{
				"SELECT 支持 DISTINCT、JOIN、GROUP BY、HAVING、ORDER BY、LIMIT/OFFSET/FETCH 及 UNION/INTERSECT/EXCEPT。",
				"支持窗口函数、CASE 表达式、CAST/TRY_CAST、EXTRACT、LIKE/ILIKE、IN/BETWEEN、STARTSWITH/ENDSWITH。",
				"标识符大小写不敏感，双引号或反引号引用的标识符折叠为小写；字符串字面量区分大小写。",
				"不支持存储过程、过程式 IF...ELSE（只有 CASE 表达式与 DDL 的 IF [NOT] EXISTS）、子查询表达式。",
			}),
			hb("示例", "一条查询覆盖过滤、分组、排序与分页。", "SELECT status, count(*) AS n\nFROM account\nWHERE created_at IS NOT NULL\nGROUP BY status\nHAVING count(*) > 1\nORDER BY n DESC\nLIMIT 10 OFFSET 0;"),
			hbi("事务", "默认是快照隔离，支持 savepoint；先写 WAL 再发布。", []string{
				"BEGIN、COMMIT、ROLLBACK 由驱动 BeginTx / Tx API 或 CLI 控制；Web 查询页每次执行是自动提交。",
				"DDL 不参与事务；存在活跃事务时 TRUNCATE 与部分维护命令会被拒绝。",
				"JSON 集合不支持显式事务（单文档原子）。",
			}),
		},
	},
	"sql-select": {
		Title: "SELECT 语法", Intro: "查询为主读路径，支持过滤、分组、排序与集合运算。",
		Blocks: []web.HelpBlock{
			hb("基本形态", "SELECT 可以没有 FROM（例如 SELECT 1）；没有 ORDER BY 时不保证行顺序。", "SELECT [DISTINCT] <projection>\n[FROM ...] [WHERE ...]\n[GROUP BY ...] [HAVING ...]\n[ORDER BY ...] [LIMIT ...] [OFFSET ...] [FETCH ...]"),
			hbi("子句能力", "各子句的支持范围：", []string{
				"投影：列、表达式、别名、*；不支持 table.*",
				"FROM：表、schema 限定表、子查询、逗号连接、视图；JOIN 支持 INNER/LEFT/RIGHT/FULL/CROSS 与 ON/USING，不支持 NATURAL/LATERAL",
				"GROUP BY / HAVING：表达式列表与聚合过滤；不强制非聚合列出现在 GROUP BY 中",
				"ORDER BY：表达式、别名、序号、ASC/DESC；NULLS FIRST/LAST 仅窗口排序生效",
				"LIMIT/OFFSET/FETCH：支持 LIMIT n OFFSET m、LIMIT m, n 与 FETCH FIRST/NEXT n ROWS ONLY",
				"集合运算：UNION [ALL|DISTINCT]、INTERSECT、EXCEPT [ALL]",
			}),
			hbi("窗口函数", "窗口写在 OVER (...) 中，支持 PARTITION BY、ORDER BY 与 ROWS / RANGE 帧。", []string{
				"排名与分布：row_number、rank、dense_rank、percent_rank、cume_dist、ntile",
				"位移与取值：lag、lead、first_value、last_value、nth_value",
				"帧内聚合：count、sum、avg、min、max、total",
				"ROWS 支持数值前后偏移；RANGE 只支持无偏移帧边界；不支持 GROUPS、命名窗口与 FILTER。",
			}),
			hbi("表达式与已知边界", "表达式支持算术、比较、逻辑、空值判断、IN/BETWEEN、LIKE/ILIKE、CASE、CAST/TRY_CAST、EXTRACT、SUBSTRING；不支持子查询、EXISTS、ANY/ALL。", []string{
				"ILIKE 当前与 LIKE 一样按大小写敏感执行，属于已知偏差。",
				"正则 MATCH 仅在列 CHECK 约束内可用（Go regexp 语法，按子串匹配）。",
				"聚合的 DISTINCT 参数当前被解析但不生效；COUNT(*) 在空输入上的行为属于已知语义缺口，不要依赖非标准语义。",
			}),
			hb("示例", "分组统计与窗口排名。", "SELECT status, count(*) AS n\nFROM account\nGROUP BY status\nORDER BY n DESC;\n\nSELECT id, name,\n       row_number() OVER (ORDER BY id) AS rn\nFROM account;"),
		},
	},
	"sql-space": {
		Title: "表空间 SPACE", Intro: "SPACE 是物理文件与页大小的单位。",
		Blocks: []web.HelpBlock{
			hb("创建", "语法：CREATE [NEMO|JSON|FIFO|LOG] SPACE name [PAGE n] [COMMENT '...']，页大小 512..65536。不指定引擎时默认 NEMO。", "CREATE NEMO SPACE cs PAGE 4096;\nCREATE JSON SPACE js PAGE 2048 COMMENT 'JSON 数据';"),
			hbi("变更与删除", "DROP / ALTER PAGE / FORMAT 只允许空 space，也就是 space 里没有表或归档。", []string{
				"ALTER ... SPACE name PAGE n：调整空 space 的页大小。",
				"FORMAT ... SPACE name AS engine [PAGE n]：删旧文件后按新引擎/页大小重建，同样要求为空。",
				"DROP ... SPACE name：删除空 space 及其物理文件。",
				"schema 的默认 space 需先 ALTER SCHEMA ... DETACH 才能变更。",
			}),
			hb("物理文件", "默认 space 对应 main.nm / main.jb / main.mq / main.lg；自定义 space 使用 <space> 命名的对应扩展名文件，页大小随各自文件 header 走。", "main.nm      # 默认 NEMO space\nmain.jb      # 默认 JSON space\ncs.nm        # 自定义 NEMO space"),
			hb("使用", "建好 space 后，创建 schema 时用 INTO 指定默认 space；建表时可用 IN [ENGINE] SPACE 指定具体 space（引擎必须匹配）。", "CREATE SCHEMA ota INTO NEMO SPACE cs;\nCREATE TABLE orders (id BIGINT PRIMARY KEY) IN NEMO SPACE cs;"),
		},
	},
	"sql-schema": {
		Title: "模式 SCHEMA", Intro: "SCHEMA 是命名空间，绑定各引擎的默认 space。",
		Blocks: []web.HelpBlock{
			hb("创建与删除", "CREATE SCHEMA [IF NOT EXISTS] name [INTO [ENGINE] SPACE space]；非空 schema 拒绝删除。", "CREATE SCHEMA ota INTO NEMO SPACE cs;\nDROP SCHEMA ota;"),
			hbi("内置与外部 schema", "可查询的 schema 来源：", []string{
				"main：默认本地模式，随数据库创建。",
				"metadata：只读虚拟 schema，查询时从 Catalog 生成，不写页、不写 WAL。",
				"外部 SQLite：目录下的 *.db 在打开时自动挂载为同名 schema，只读；例如 region.db → region.region_a。",
			}),
			hb("外部挂载刷新", "外部 SQLite 文件由 SQLite driver 或应用写入；改完先 REMOUNT 或重新打开数据库，再查询。外部 schema/表的写入会被拒绝。", "REMOUNT region;\nREMOUNT ALL;"),
			hb("页面入口", "Web 的「模式」页面列出模式与表数量，点模式名进入模式详情，可查看表清单、创建表与序列清单。", ""),
		},
	},
	"sql-table": {
		Title: "表 TABLE", Intro: "表属于 schema，落在 space 上，由引擎决定能力。",
		Blocks: []web.HelpBlock{
			hb("创建 NEMO 表", "语法：CREATE [NEMO] TABLE name (cols) [IN ENGINE SPACE space] [COMMENT=...]；CREATE NEMO TABLE 与 CREATE TABLE 同义。", "CREATE TABLE orders (\n    id BIGINT PRIMARY KEY AUTOINCREMENT,\n    note VARCHAR(64) NOT NULL,\n    created_at TIMESTAMP\n) COMMENT='订单表';"),
			hbi("约束", "常用列级/表级定义：", []string{
				"PRIMARY KEY（单列或复合）自动建唯一索引；UNIQUE、NOT NULL、DEFAULT、AUTOINCREMENT、COMMENT 可声明。",
				"列级 CHECK 会执行；表级 CHECK 目前只解析、不执行。",
				"复合 UNIQUE / PRIMARY KEY 目前是 CHECK 语义（唯一性由约束校验强制）；含 NULL 的复合键不参与冲突。",
				"VARCHAR(n) / CHAR(n) 的长度会持久化并在写入/更新时校验；LOWER/UPPER 列修饰会在写入时规范化。",
			}),
			hbi("变更", "ALTER TABLE 支持表结构在线演进：", []string{
				"ALTER TABLE t ADD COLUMN ... / DROP COLUMN ... / RENAME COLUMN old TO new",
				"ALTER TABLE t RENAME TO new_name；ALTER TABLE t COMMENT='...'",
				"ALTER ... TABLE ... IN ... SPACE 的建表方式与对应引擎 space 必须匹配。",
			}),
			hbi("各引擎建表形态", "按引擎选择更合适的表类型：", []string{
				"JSON：CREATE JSON TABLE name PROTOTYPE { ... } [ALLOW EXTRA]；支持 IN JSON SPACE。",
				"FIFO：CREATE FIFO TABLE name (cols) [CAPACITY n] [DELAY n] [LEASE n] [RETRY n] [FAIL_ACTION ...]。",
				"KV：CREATE KV TABLE name (cols)（仅 main.kv，多表 AOF）。",
				"LOG：CREATE LOG TABLE name (cols) [SEGMENT n] [INDEX (...)]；支持按日期 ROTATE 归档。",
			}),
			hb("删除与维护", "DROP TABLE [IF EXISTS] name 按元数据里的 engine 分发；TRUNCATE 删除表数据（LOG 表会同时删除全部归档）。", "DROP TABLE IF EXISTS orders;\nTRUNCATE TABLE orders;"),
		},
	},
	"sql-type": {
		Title: "类型 TYPE（ENUM）", Intro: "ENUM 是全局命名类型，由 CREATE TYPE 定义。",
		Blocks: []web.HelpBlock{
			hb("创建", "支持逐值 COMMENT 与大小写模式 UPPER/LOWER；默认匹配不区分大小写，存储与显示保持定义时的标签拼写。", "CREATE TYPE mood AS ENUM (\n    CASE 'happy' COMMENT '开心',\n    CASE 'sad' COMMENT '悲伤'\n) UPPER COMMENT '心情';"),
			hb("使用", "ENUM 是数据库级全局类型（不按 schema 隔离），普通表可直接作为列类型；不接受内联匿名 ENUM(...) 列定义。", "CREATE TABLE t (id INT PRIMARY KEY, m mood);"),
			hbi("演进语法", "每个 case 有稳定 ID；行数据只存 case ID，label 从枚举定义解析。", []string{
				"CREATE TYPE IF NOT EXISTS moon AS ENUM ('happy', 'sad');",
				"ALTER TYPE moon ADD CASE 'cry' COMMENT '哭泣'；ADD CASE 只能追加到末尾。",
				"ALTER TYPE moon RENAME CASE 'happy' TO 'smile' COMMENT '微笑';",
				"ALTER TYPE moon DROP CASE 'sad' REPLACE WITH 'smile'；正在使用的 case 不允许无替换删除。",
				"DROP TYPE moon REPLACE WITH VARCHAR；被列引用时拒绝，REPLACE WITH 可把标量枚举列转成 VARCHAR。",
			}),
			hb("边界", "改写只覆盖行数据与列默认值；CHECK/view 文本里的旧标签字面量不会自动改写；ARRAY(ENUM) 列拒绝转换。Web 的「类型」页面可查看与创建全局枚举。", ""),
		},
	},
	"sql-data": {
		Title: "数据操纵", Intro: "INSERT / UPDATE / DELETE 及冲突处理。",
		Blocks: []web.HelpBlock{
			hb("INSERT", "支持多行 VALUES 与 INSERT ... SELECT；多行在单语句内原子生效。", "INSERT INTO users (id, name) VALUES (1, 'a'), (2, 'b');\nINSERT INTO backup (id, name) SELECT id, name FROM users;"),
			hb("ON CONFLICT", "ON CONFLICT [(cols)] DO NOTHING 或 DO UPDATE SET ...，更新表达式里可用 EXCLUDED 引用待插入行。", "INSERT INTO users (id, name) VALUES (1, 'renamed')\nON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name\nRETURNING id, name;"),
			hb("UPDATE 与 DELETE", "支持 WHERE 与 RETURNING；不支持 UPDATE ... FROM、DELETE USING/LIMIT 与 FOR UPDATE/FOR SHARE 锁查询。", "UPDATE users SET name = 'b' WHERE id = 1 RETURNING id, name;\nDELETE FROM users WHERE id = 2;"),
			hbi("边界", "不在支持范围内的写法：", []string{
				"不支持 INSERT ... DEFAULT VALUES。",
				"VALUES 中不支持标量子查询；表达式不支持 EXISTS/ANY/ALL。",
				"多语句需分次执行；DDL 不参与事务。",
			}),
		},
	},
	"sql-misc": {
		Title: "其它特殊能力", Intro: "序列、索引、视图、元数据查询与维护命令。",
		Blocks: []web.HelpBlock{
			hb("序列", "CREATE SEQUENCE 支持 START WITH、INCREMENT BY、MINVALUE、MAXVALUE、CYCLE；nextval 可作默认值映射为自增。", "CREATE SEQUENCE account_id_seq START 1001;\nCREATE TABLE account (\n    id BIGINT PRIMARY KEY DEFAULT nextval('account_id_seq'),\n    name VARCHAR(64)\n);\nDROP SEQUENCE account_id_seq;"),
			hb("索引", "CREATE [UNIQUE] INDEX [IF NOT EXISTS] name ON table(col[, col...])；支持多列组合与最左前缀扫描，复合索引至少需要最左等值前缀。JSON 路径索引支持 $.a、$.a.b、$.a[0]、$.items[*]。", "CREATE INDEX idx_account_status ON account(status);\nCREATE UNIQUE INDEX idx_account_login ON account(login);\nCREATE INDEX idx_json_items ON user_setting ($.items[*]);\nDROP INDEX IF EXISTS idx_account_status;"),
			hb("视图", "CREATE [OR REPLACE] VIEW name AS <select>；DROP VIEW [IF EXISTS] name。视图 SQL 以 token 拼接，字符串字面量可能丢失原始写法。", "CREATE VIEW active_accounts AS SELECT id, name FROM account WHERE status = 'active';"),
			hb("metadata 虚拟 schema", "只读、查询时从 Catalog 生成，不写页、不写 WAL；包含 schemas / tables / columns / sequences / enums / indexes / views。", "SELECT table_schema, table_name, engine, comment\nFROM metadata.tables\nORDER BY table_schema, table_name;\n\nSELECT column_name, data_type, is_nullable, column_default\nFROM metadata.columns\nWHERE table_schema = 'main' AND table_name = 'account'\nORDER BY ordinal_position;"),
			hbi("维护命令", "常用本地维护语句；部分命令也提供对应的 CLI 子命令。", []string{
				"CHECKPOINT：刷新 state/header/master 并截断安全 WAL，不压缩删除空间。",
				"ANALYZE [table]：刷新统计；VACUUM [FULL] [NEMO|JSON|FIFO|ALL]：在线整理（FIFO 只允许离线）。",
				"COMMENT ON TABLE/COLUMN ... IS '...'：持久化注释并递增版本。",
				"ROTATE LOG TABLE name BEFORE 'YYYY-MM-DD' [IN LOG SPACE x]：复制更早的行到归档再剪掉源表。",
				"REMOUNT [SCHEMA] name | REMOUNT ALL：重新加载外部 SQLite 挂载。",
				"SHOW TABLES [FROM schema]、DESCRIBE table / DESC table：查看表清单与结构。",
			}),
		},
	},
	"tools": {
		Title: "命令行工具", Intro: "nemo 命令提供数据库排查、导入导出与本地维护能力。",
		Blocks: []web.HelpBlock{
			hb("构建", "仓库根目录执行 go build -o nemo ./cmd/nemo；Windows 产物为 nemo.exe。", "go build -o nemo ./cmd/nemo"),
			hbi("常用子命令", "交互 shell 之外的子命令：", []string{
				"nemo <db> [--create]：进入 SQL Shell，同一目录同时只能一个进程打开数据库。",
				"nemo -c \"SQL\" <db> / nemo -f script.sql <db>：执行 SQL 或脚本；不做隐式创建，库不存在直接报错。",
				"nemo dump <db> --ddl | --data --table T --format sql|csv：导出结构或数据；nemo load <db> --table T --csv file：按 CSV 导入。",
				"nemo archive <db> [-o out.nmz] / nemo extract file.nmz -o <dir> [--force]：整库归档与恢复。",
				"nemo info <db|file.nmz> / check <db> / checkpoint <db> / vacuum <db> / remount <db> [schema]。",
				"nemo web <db> [--bind 127.0.0.1] [--port 8888] [--readonly] [--prefix <prefix>] [--dev <dir>]：本地 Web 控制台。",
			}),
			hbi("数据库路径", "连接字符串与路径规则：", []string{
				"mydb 落到 <当前目录>/.nemo/mydb；./data/mydb 为显式目录路径。",
				"支持 file: 与 nss-nemo:// 前缀；nss-nemo://...?NemoPageSize=8192&JsonPageSize=2048 可带首次创建页大小选项。",
				"页大小选项只在对应文件首次创建时生效，之后以文件 header 为准。",
			}),
			hb("SQL Shell 元命令", "交互模式支持 .schemas、.use [schema]、.tables [prefix]、.enums [prefix]、.sequences [prefix]、.views [prefix]、.functions [prefix]、.mounts、.help、.version、.quit/.exit。", ".use region\n.tables\nSELECT * FROM region_a;"),
			hb("常用示例", "创建数据库并执行查询与导出。", "nemo --create ./data/mydb\nnemo -c \"SELECT 1\" ./data/mydb\nnemo dump ./data/mydb --ddl -o schema.sql\nnemo load ./data/mydb --table users --csv users.csv --header\nnemo archive ./data/mydb -o mydb.nmz"),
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
