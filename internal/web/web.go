// SPDX-License-Identifier: MIT

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	httpdrender "git.ziima.cn/eglic/nss-core/httpd/render"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/engine"
	webassets "git.ziima.cn/eglic/nss-nemo/web"
)

type Config struct {
	DB       *engine.DB
	Dir      string
	Bind     string
	Port     int
	Prefix   string
	ReadOnly bool
	Dev      string
	Stdout   func(string, ...any)
	Shutdown func()
}

type Server struct {
	cfg      Config
	webFS    fs.FS
	rd       httpd.Render
	history  *History
	shutdown sync.Once
}

type schemaView struct {
	Name      string
	External  bool
	Tables    []tableSummary
	Enums     []engine.EnumInfo
	Sequences []engine.SequenceInfo
	Spaces    []spaceUseView
}

// spaceUseView is one engine/space pair relevant to a schema: a configured
// default and/or a space that already holds tables.
type spaceUseView struct {
	Engine  string
	Space   string
	Default bool
	Tables  int
}

type tableSummary struct {
	Name        string
	FullName    string
	Columns     []engine.ColumnInfo
	External    bool
	Engine      string
	Space       string
	Comment     string
	JSONIndexes []engine.JSONIndexInfo
}

type tableView struct {
	tableSummary
	Rows             [][]string
	Total            int
	Offset           int
	Prev             int
	Next             int
	HasPrev, HasNext bool
}

type queryResult struct {
	Columns  []string
	Rows     [][]string
	Affected int64
}

type folderView struct {
	Name, Path, Ext, Size, ModTime, Icon string
	Dir                                  bool
}

type pageData struct {
	Title, Prefix, Active, DBPath, Version string
	Product                                string
	ContentVersion                         uint64
	Schemas                                []schemaView
	TableCount                             int
	Schema                                 *schemaView
	Table                                  *tableView
	QuerySQL, QuerySchema, QueryError      string
	Result                                 *queryResult
	History                                []HistoryEntry
	EventLimits                            []int
	EventLimit                             int
	Events                                 []string
	ErrorLogPath                           string
	Folder                                 []folderView
	FolderPath, ParentPath                 string
	ReadOnly                               bool
	Message                                string
	Globals                                []engine.SystemVariable
	Functions                              []string
	Spaces                                 []spaceView
	Archives                               []archiveView
}

// archiveView is one master log_archives record on the space page.
type archiveView struct {
	Source  string
	Archive string
	Space   string
	File    string
	Cutoff  string
}

type spaceView struct {
	Engine   string
	Name     string
	File     string
	PageSize int
	State    string
	Schemas  []string
	Tables   int
	Size     string
	External bool
}

// humanBytes renders a byte count for the space table.
// quoteSQLName quotes an identifier (table or column) for generated SQL.
func quoteSQLName(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < 3 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func New(cfg Config) (*Server, error) {
	prefix, err := normalizePrefix(cfg.Prefix)
	if err != nil {
		return nil, err
	}
	cfg.Prefix = prefix
	webFS, err := resolveWebSource(cfg.Dev)
	if err != nil {
		return nil, err
	}
	rd := &httpdrender.HTMLRender{
		FS:     webFS,
		Shared: []string{"head.html", "menu.html", "foot.html"},
	}
	h, err := newHistory(cfg.Dir)
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, webFS: webFS, rd: rd, history: h}, nil
}

func (s *Server) URL() string {
	host := s.cfg.Bind
	if host == "0.0.0.0" || host == "::" || host == "" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%d%s", host, s.cfg.Port, s.cfg.Prefix)
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	add := func(pattern string, fn func(*httpd.Ctx) *result.Result) {
		node := httpd.Terminal(fn)
		mux.Handle(pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = httpd.Serve(node, w, r, httpd.Options{}, s.rd)
		}))
	}
	add("/", s.handleIndex)
	add("/query", s.handleQuery)
	add("/events", s.handleEvents)
	add("/folder", s.handleFolder)
	add("/help", s.handleHelp)
	add("/spaces", s.handleSpaces)
	add("/db/", s.handleDB)
	add("/api/query", s.handleAPIQuery)
	add("/api/history/pin", s.handleHistoryPin)
	add("/api/history/delete", s.handleHistoryDelete)
	add("/api/ping", s.handlePing)
	add("/api/shutdown", s.handleShutdown)
	assets, err := fs.Sub(s.webFS, "assets")
	if err != nil {
		panic(err)
	}
	mux.Handle("/assets/", http.StripPrefix("/assets/", http.FileServer(http.FS(assets))))
	if s.cfg.Prefix == "" {
		return mux
	}
	return http.StripPrefix(s.cfg.Prefix, mux)
}

func (s *Server) pageData(title, active string) pageData {
	data := pageData{
		Title: title, Prefix: s.cfg.Prefix, Active: active, Product: engine.ProductName,
		DBPath: s.cfg.Dir, Version: engine.EngineVersion(),
		ContentVersion: s.cfg.DB.ContentVersion(), ReadOnly: s.cfg.ReadOnly,
	}
	return data
}

func (s *Server) schemas() ([]schemaView, int, error) {
	cat, err := s.cfg.DB.Catalog(context.Background())
	if err != nil {
		return nil, 0, err
	}
	external := make(map[string]bool, len(cat.ExternalSchemas))
	for _, name := range cat.ExternalSchemas {
		external[name] = true
	}
	byName := make(map[string]*schemaView, len(cat.Schemas))
	for _, name := range cat.Schemas {
		byName[name] = &schemaView{Name: name, External: external[name]}
	}
	for _, t := range cat.Tables {
		schema := "main"
		if i := strings.IndexByte(t.Name, '.'); i > 0 {
			schema = t.Name[:i]
		}
		v := byName[schema]
		if v == nil {
			v = &schemaView{Name: schema}
			byName[schema] = v
		}
		base := t.Name
		if i := strings.IndexByte(base, '.'); i > 0 {
			base = base[i+1:]
		}
		space := t.Space
		if space == "" {
			space = schema
		}
		v.Tables = append(v.Tables, tableSummary{Name: base, FullName: t.Name, Columns: t.Columns, External: t.External, Engine: "nemo", Space: space, Comment: t.Comment})
	}
	// JSON 集合都属于 main schema；原型字段作为列展示，`$` 是完整文档。
	jsonCols, err := s.cfg.DB.JSONCollections()
	if err != nil {
		return nil, 0, err
	}
	for _, c := range jsonCols {
		v := byName["main"]
		if v == nil {
			v = &schemaView{Name: "main"}
			byName["main"] = v
		}
		cols := make([]engine.ColumnInfo, 0, len(c.Def.Fields)+1)
		for _, f := range c.Def.Fields {
			cols = append(cols, jsonFieldColumn(f))
		}
		cols = append(cols, engine.ColumnInfo{Name: "$", Type: "JSONB", Nullable: true})
		v.Tables = append(v.Tables, tableSummary{Name: c.Name, FullName: c.Name, Columns: cols, Engine: "json", Space: c.Space, JSONIndexes: c.Indexes})
	}
	// FIFO 队列也属于 main schema。
	fifoQueues, err := s.cfg.DB.FIFOQueues()
	if err != nil {
		return nil, 0, err
	}
	for _, q := range fifoQueues {
		v := byName["main"]
		if v == nil {
			v = &schemaView{Name: "main"}
			byName["main"] = v
		}
		comment := fmt.Sprintf("FIFO 容量 %d 条，delay %d 秒，lease %d 秒，retry %d，%s",
			q.Capacity, q.DelaySeconds, q.LeaseSeconds, q.Retry, q.FailAction)
		v.Tables = append(v.Tables, tableSummary{Name: q.Name, FullName: q.Name, Columns: q.Columns, Engine: "fifo", Space: q.Space, Comment: comment})
	}
	// LOG 表（含归档表）同样挂在 main schema 下。
	logTables, err := s.cfg.DB.LogTables()
	if err != nil {
		return nil, 0, err
	}
	for _, l := range logTables {
		schema, base := "main", l.Name
		if i := strings.IndexByte(l.Name, '.'); i > 0 {
			schema, base = l.Name[:i], l.Name[i+1:]
		}
		v := byName[schema]
		if v == nil {
			v = &schemaView{Name: schema}
			byName[schema] = v
		}
		comment := fmt.Sprintf("LOG 表：%d 行 / %d 段，SEGMENT %d 行", l.Rows, l.Segments, l.SegmentRows)
		v.Tables = append(v.Tables, tableSummary{Name: base, FullName: l.Name, Columns: logColumnInfos(l.Columns), Engine: "log", Space: "main", Comment: comment})
	}
	// KV tables share main.kv but are separate modeled tables.
	for _, d := range s.cfg.DB.KVTableDefs() {
		v := byName[d.Schema]
		if v == nil {
			v = &schemaView{Name: d.Schema}
			byName[d.Schema] = v
		}
		cols := make([]engine.ColumnInfo, 0, len(d.Columns)+3)
		cols = append(cols, engine.ColumnInfo{Name: "__key", Type: "TEXT", Nullable: false})
		cols = append(cols, engine.ColumnInfo{Name: "__val", Type: "DICT", Nullable: true})
		cols = append(cols, engine.ColumnInfo{Name: "__ttl", Type: "TIMESTAMP", Nullable: true})
		for _, c := range d.Columns {
			cols = append(cols, engine.ColumnInfo{Name: c.Name, Type: c.Type.Name(), Nullable: c.Nullable, Length: c.Length})
		}
		name := d.Name
		if d.Schema != "main" {
			name = d.Schema + "." + d.Name
		}
		v.Tables = append(v.Tables, tableSummary{Name: d.Name, FullName: name, Columns: cols, Engine: "kv", Space: "main", Comment: "KV table"})
	}
	out := make([]schemaView, 0, len(byName))
	for _, v := range byName {
		out = append(out, *v)
	}
	defaults := make(map[string]map[string]string)
	for _, ms := range s.cfg.DB.MasterSchemas() {
		defaults[ms.Name] = ms.Defaults
	}
	for i := range out {
		out[i].Spaces = schemaSpaces(out[i], defaults[out[i].Name])
		sortSchemas(&out[i])
		if out[i].Name == "main" {
			out[i].Enums = cat.Enums
			out[i].Sequences = cat.Sequences
		}
	}
	sortSchemaList(out)
	return out, len(cat.Tables) + len(jsonCols) + len(fifoQueues) + len(logTables) + len(s.cfg.DB.KVTableDefs()), nil
}

func (s *Server) handleIndex(c *httpd.Ctx) *result.Result {
	r := c.Unwrap()
	if r.URL.Path != "/" {
		return s.errorResult(c, http.StatusNotFound, "页面不存在")
	}
	schemas, tableCount, err := s.schemas()
	if err != nil {
		return s.errorResult(c, http.StatusInternalServerError, err.Error())
	}
	data := s.pageData("首页", "home")
	data.Schemas = schemas
	data.TableCount = tableCount
	data.Globals = s.cfg.DB.SystemVariables()
	return s.renderResult(c, "index", data)
}

func (s *Server) handleSpaces(c *httpd.Ctx) *result.Result {
	spaces := s.cfg.DB.MasterSpaces()
	schemas := s.cfg.DB.MasterSchemas()
	tables := s.cfg.DB.MasterTables()
	external := s.cfg.DB.ExternalSpaces()
	data := s.pageData("空间", "spaces")
	data.Spaces = make([]spaceView, 0, len(spaces)+len(external))
	for _, sp := range spaces {
		v := spaceView{Engine: sp.Engine, Name: sp.Name, File: sp.File, PageSize: sp.PageSize, State: sp.State}
		for _, sc := range schemas {
			if sc.Defaults[sp.Engine] == sp.Name {
				v.Schemas = append(v.Schemas, sc.Name)
			}
		}
		for _, t := range tables {
			if t.Engine == sp.Engine && t.Space == sp.Name {
				v.Tables++
			}
		}
		v.Size = humanBytes(s.cfg.DB.SpaceFileSize(sp.Engine, sp.Name))
		data.Spaces = append(data.Spaces, v)
	}
	// External SQLite spaces are transient; they are listed after the registry.
	for _, sp := range external {
		v := spaceView{Engine: sp.Engine, Name: sp.Name, File: sp.File, PageSize: sp.PageSize, State: sp.State, Schemas: []string{sp.Name}, Size: "read-only", External: true}
		data.Spaces = append(data.Spaces, v)
	}
	if defs := s.cfg.DB.KVTableDefs(); len(defs) > 0 {
		size := "0 B"
		if fi, err := os.Stat(filepath.Join(s.cfg.DB.Path(), "main.kv")); err == nil {
			size = humanBytes(fi.Size())
		}
		data.Spaces = append(data.Spaces, spaceView{Engine: "kv", Name: "main", File: "main.kv", State: "active", Tables: len(defs), Size: size})
	}
	for _, a := range s.cfg.DB.LogArchives("") {
		cutoff := "-"
		if a.Cutoff > 0 {
			cutoff = time.Unix(0, a.Cutoff).Format("2006-01-02 15:04")
		}
		data.Archives = append(data.Archives, archiveView{Source: a.Source, Archive: a.Archive, Space: a.Space, File: a.File, Cutoff: cutoff})
	}
	return s.renderResult(c, "spaces", data)
}

func (s *Server) handleDB(c *httpd.Ctx) *result.Result {
	r := c.Unwrap()
	rest := strings.TrimPrefix(r.URL.Path, "/db/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		return s.errorResult(c, http.StatusNotFound, "缺少 schema")
	}
	schemas, _, err := s.schemas()
	if err != nil {
		return s.errorResult(c, http.StatusInternalServerError, err.Error())
	}
	schemaName := parts[0]
	var schema *schemaView
	for i := range schemas {
		if schemas[i].Name == schemaName {
			schema = &schemas[i]
			break
		}
	}
	if schema == nil {
		return s.errorResult(c, http.StatusNotFound, "schema 不存在: "+schemaName)
	}
	if len(parts) == 1 {
		data := s.pageData("模式 "+schemaName, "")
		data.Schemas = schemas
		data.Schema = schema
		return s.renderResult(c, "schema", data)
	}
	tableName := parts[1]
	lookupName := tableName
	if schemaName != "main" {
		lookupName = schemaName + "." + tableName
	}
	var summary *tableSummary
	for i := range schema.Tables {
		if schema.Tables[i].FullName == lookupName || (schemaName == "main" && schema.Tables[i].Name == lookupName) {
			summary = &schema.Tables[i]
			break
		}
	}
	if summary == nil {
		return s.errorResult(c, http.StatusNotFound, "表不存在: "+lookupName)
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	const pageSize = 100
	rows, total, err := s.tablePageRows(context.Background(), summary, offset, pageSize)
	if err != nil {
		return s.errorResult(c, http.StatusInternalServerError, err.Error())
	}
	if offset > total {
		offset = total
	}
	end := offset + pageSize
	if end > total {
		end = total
	}
	tv := &tableView{tableSummary: *summary, Total: total, Offset: offset}
	tv.Rows = rows
	tv.HasPrev = offset > 0
	tv.Prev = offset - pageSize
	if tv.Prev < 0 {
		tv.Prev = 0
	}
	if end < total {
		tv.HasNext = true
		tv.Next = end
	}
	data := s.pageData(lookupName, "")
	data.Schemas = schemas
	data.Schema = schema
	data.Table = tv
	return s.renderResult(c, "table", data)
}

// tablePageRows fetches one page of rows. JSON collections use SQL
// LIMIT/OFFSET so a large collection is never materialised in full; NEMO tables
// stay on the in-memory scanner.
func (s *Server) tablePageRows(ctx context.Context, t *tableSummary, offset, limit int) ([][]string, int, error) {
	if t.Engine == "kv" {
		for _, def := range s.cfg.DB.KVTableDefs() {
			name := def.Name
			if def.Schema != "main" {
				name = def.Schema + "." + def.Name
			}
			if name != t.FullName {
				continue
			}
			st, err := s.cfg.DB.KVTableStore()
			if err != nil {
				return nil, 0, err
			}
			rows, err := st.Scan(def, "", 0)
			if err != nil {
				return nil, 0, err
			}
			total := len(rows)
			if offset > total {
				offset = total
			}
			end := offset + limit
			if end > total {
				end = total
			}
			out := make([][]string, 0, end-offset)
			for _, row := range rows[offset:end] {
				vals := make([]string, 0, len(row.Values)+3)
				vals = append(vals, row.Key)
				val := engine.Value{Kind: engine.TypeDict, Extra: map[string]engine.Value{}}
				for i, c := range def.Columns {
					val.Extra.(map[string]engine.Value)[c.Name] = row.Values[i]
				}
				vals = append(vals, val.String())
				if row.ExpireAt == 0 {
					vals = append(vals, "NULL")
				} else {
					vals = append(vals, time.Unix(0, row.ExpireAt).Format("2006-01-02 15:04:05"))
				}
				for _, v := range row.Values {
					if v.IsNull() {
						vals = append(vals, "NULL")
					} else {
						vals = append(vals, s.cfg.DB.DisplayString(v))
					}
				}
				out = append(out, vals)
			}
			return out, total, nil
		}
		return nil, 0, fmt.Errorf("KV table %q not found", t.FullName)
	}
	if t.Engine == "log" {
		cols := make([]string, len(t.Columns))
		for i, c := range t.Columns {
			cols[i] = quoteSQLName(c.Name)
		}
		sel := strings.Join(cols, ", ")
		rs, err := s.cfg.DB.Query(ctx, fmt.Sprintf("SELECT %s FROM %s ORDER BY __seq LIMIT %d OFFSET %d", sel, quoteSQLName(t.FullName), limit, offset), nil)
		if err != nil {
			return nil, 0, err
		}
		rows := make([][]string, 0, len(rs.Rows))
		for _, row := range rs.Rows {
			cells := make([]string, len(row))
			for i, v := range row {
				if v.IsNull() {
					cells[i] = "NULL"
				} else {
					cells[i] = s.cfg.DB.DisplayString(v)
				}
			}
			rows = append(rows, cells)
		}
		countRS, err := s.cfg.DB.Query(ctx, "SELECT count(*) FROM "+quoteSQLName(t.FullName), nil)
		if err != nil {
			return nil, 0, err
		}
		var total int
		if len(countRS.Rows) > 0 && len(countRS.Rows[0]) > 0 {
			total = int(countRS.Rows[0][0].I)
		}
		return rows, total, nil
	}
	if t.Engine == "json" {
		sc, total, err := s.cfg.DB.JSONTablePage(ctx, t.FullName, offset, limit)
		if err != nil {
			return nil, 0, err
		}
		defer sc.Close()
		rows := make([][]string, 0, limit)
		for {
			row, err := sc.Next()
			if err != nil {
				break
			}
			cells := make([]string, len(row))
			for i, v := range row {
				if v.IsNull() {
					cells[i] = "NULL"
				} else {
					cells[i] = s.cfg.DB.DisplayString(v)
				}
			}
			rows = append(rows, cells)
		}
		return rows, total, nil
	}
	sc, err := s.cfg.DB.Scan(ctx, t.FullName)
	if err != nil {
		return nil, 0, err
	}
	defer sc.Close()
	var all [][]string
	for {
		row, err := sc.Next()
		if err != nil {
			break
		}
		cells := make([]string, len(row))
		for i, v := range row {
			if v.IsNull() {
				cells[i] = "NULL"
			} else {
				cells[i] = s.cfg.DB.DisplayString(v)
			}
		}
		all = append(all, cells)
	}
	total := len(all)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return all[offset:end], total, nil
}

func (s *Server) handleQuery(c *httpd.Ctx) *result.Result {
	r := c.Unwrap()
	data := s.pageData("查询", "query")
	schemas, _, err := s.schemas()
	if err != nil {
		return s.errorResult(c, http.StatusInternalServerError, err.Error())
	}
	data.Schemas = schemas
	data.QuerySchema = "main"
	if len(schemas) > 0 {
		data.QuerySchema = schemas[0].Name
	}
	if r.Method == http.MethodGet {
		data.QuerySQL = r.URL.Query().Get("sql")
	}
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		data.QuerySQL = strings.TrimSpace(r.FormValue("sql"))
		if v := r.FormValue("schema"); v != "" {
			data.QuerySchema = v
		}
		if data.QuerySQL != "" {
			res, err := s.execute(data.QuerySQL, data.QuerySchema)
			if err != nil {
				data.QueryError = err.Error()
			} else {
				data.Result = res
			}
		}
	}
	data.History = s.history.List()
	return s.renderResult(c, "query", data)
}

func (s *Server) handleEvents(c *httpd.Ctx) *result.Result {
	r := c.Unwrap()
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	switch limit {
	case 20, 50, 100, 200:
	default:
		limit = 50
	}
	data := s.pageData("日志", "events")
	data.EventLimits = []int{20, 50, 100, 200}
	data.EventLimit = limit
	data.ErrorLogPath = filepath.Join(s.cfg.Dir, "error.log")
	data.Events = tailLines(data.ErrorLogPath, limit)
	return s.renderResult(c, "events", data)
}

func (s *Server) handleHelp(c *httpd.Ctx) *result.Result {
	data := s.pageData("帮助", "help")
	data.Functions = engine.FunctionNames()
	return s.renderResult(c, "help", data)
}

func (s *Server) handleFolder(c *httpd.Ctx) *result.Result {
	r := c.Unwrap()
	rel, err := cleanFolderPath(r.URL.Query().Get("path"))
	if err != nil {
		return s.errorResult(c, http.StatusBadRequest, err.Error())
	}
	full := filepath.Join(s.cfg.Dir, filepath.FromSlash(rel))
	if st, err := os.Stat(full); err != nil || !st.IsDir() {
		return s.errorResult(c, http.StatusNotFound, "目录不存在")
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		return s.errorResult(c, http.StatusInternalServerError, err.Error())
	}
	data := s.pageData("文件", "folder")
	data.FolderPath = rel
	if rel != "" {
		parent := path.Dir(rel)
		if parent == "." {
			parent = ""
		}
		data.ParentPath = parent
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		entryPath := e.Name()
		if rel != "" {
			entryPath = rel + "/" + e.Name()
		}
		item := folderView{Name: e.Name(), Path: entryPath, Dir: e.IsDir(), ModTime: info.ModTime().Format("2006-01-02 15:04")}
		if e.IsDir() {
			item.Icon = "fa-folder"
			item.Size = "-"
		} else {
			item.Ext = filepath.Ext(e.Name())
			item.Icon = fileIcon(e.Name())
			item.Size = humanSize(info.Size())
		}
		data.Folder = append(data.Folder, item)
	}
	return s.renderResult(c, "folder", data)
}

func cleanFolderPath(raw string) (string, error) {
	raw = strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if raw == "" || raw == "." || raw == "/" {
		return "", nil
	}
	for _, part := range strings.Split(strings.Trim(raw, "/"), "/") {
		if part == ".." {
			return "", errors.New("非法目录路径")
		}
	}
	rel := strings.TrimPrefix(path.Clean("/"+raw), "/")
	if rel == "." {
		return "", nil
	}
	return rel, nil
}

func fileIcon(name string) string {
	switch {
	case name == "data.nm", name == "master.nm":
		return "fa-hard-drive"
	case name == "lock":
		return "fa-lock"
	case name == "error.log":
		return "fa-triangle-exclamation"
	case name == "history.xml":
		return "fa-clock-rotate-left"
	case strings.HasSuffix(name, ".db"):
		return "fa-database"
	case strings.HasSuffix(name, ".wal"):
		return "fa-file-lines"
	default:
		return "fa-file"
	}
}

func (s *Server) handleAPIQuery(c *httpd.Ctx) *result.Result {
	r := c.Unwrap()
	w := c.W
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
		return &result.Result{Code: result.PASS}
	}
	var req struct {
		SQL    string `json:"sql"`
		Schema string `json:"schema"`
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return &result.Result{Code: result.PASS}
		}
	} else {
		_ = r.ParseForm()
		req.SQL, req.Schema = r.FormValue("sql"), r.FormValue("schema")
	}
	if req.Schema == "" {
		req.Schema = "main"
	}
	res, err := s.execute(req.SQL, req.Schema)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return &result.Result{Code: result.PASS}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "columns": res.Columns, "rows": res.Rows, "affected": res.Affected})
	return &result.Result{Code: result.PASS}
}

func (s *Server) handleHistoryPin(c *httpd.Ctx) *result.Result {
	r := c.Unwrap()
	w := c.W
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return &result.Result{Code: result.PASS}
	}
	_ = r.ParseForm()
	top := r.FormValue("top") == "1"
	if err := s.history.Pin(r.FormValue("id"), top); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return &result.Result{Code: result.PASS}
	}
	http.Redirect(w, r, s.cfg.Prefix+"/query", http.StatusSeeOther)
	return &result.Result{Code: result.PASS}
}

func (s *Server) handleHistoryDelete(c *httpd.Ctx) *result.Result {
	r := c.Unwrap()
	w := c.W
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return &result.Result{Code: result.PASS}
	}
	_ = r.ParseForm()
	if err := s.history.Delete(r.FormValue("id")); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return &result.Result{Code: result.PASS}
	}
	http.Redirect(w, r, s.cfg.Prefix+"/query", http.StatusSeeOther)
	return &result.Result{Code: result.PASS}
}

func (s *Server) handlePing(c *httpd.Ctx) *result.Result {
	r := c.Unwrap()
	w := c.W
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "GET required"})
		return &result.Result{Code: result.PASS}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "time": time.Now().Format(time.RFC3339)})
	return &result.Result{Code: result.PASS}
}

func (s *Server) handleShutdown(c *httpd.Ctx) *result.Result {
	r := c.Unwrap()
	w := c.W
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
		return &result.Result{Code: result.PASS}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	s.shutdown.Do(func() {
		if s.cfg.Shutdown != nil {
			go func() {
				time.Sleep(50 * time.Millisecond)
				s.cfg.Shutdown()
			}()
		}
	})
	return &result.Result{Code: result.PASS}
}

func (s *Server) execute(sqlText, schema string) (*queryResult, error) {
	ctx := engine.WithSource(context.Background(), "web")
	sqlText = strings.TrimSpace(sqlText)
	if sqlText == "" {
		return nil, errors.New("SQL 不能为空")
	}
	if s.cfg.ReadOnly && !isReadOnlySQL(sqlText) {
		return nil, errors.New("只读模式不允许写操作")
	}
	if isQuerySQL(sqlText) {
		rs, err := s.cfg.DB.Query(ctx, sqlText, nil)
		if err != nil {
			return nil, err
		}
		out := &queryResult{Columns: rs.Columns}
		for _, row := range rs.Rows {
			cells := make([]string, len(row))
			for i, v := range row {
				if v.IsNull() {
					cells[i] = "NULL"
				} else {
					cells[i] = s.cfg.DB.DisplayString(v)
				}
			}
			out.Rows = append(out.Rows, cells)
		}
		_ = s.history.Record(sqlText, schema)
		return out, nil
	}
	res, err := s.cfg.DB.Exec(ctx, sqlText, nil)
	if err != nil {
		return nil, err
	}
	_ = s.history.Record(sqlText, schema)
	return &queryResult{Affected: res.RowsAffected}, nil
}

func isQuerySQL(s string) bool {
	q := strings.ToUpper(strings.TrimSpace(s))
	return strings.HasPrefix(q, "SELECT") || strings.HasPrefix(q, "WITH") || strings.HasPrefix(q, "EXPLAIN") || strings.Contains(q, " RETURNING")
}

func isReadOnlySQL(s string) bool {
	q := strings.ToUpper(strings.TrimSpace(s))
	return strings.HasPrefix(q, "SELECT") || strings.HasPrefix(q, "WITH") || strings.HasPrefix(q, "EXPLAIN")
}

func (s *Server) renderResult(c *httpd.Ctx, name string, data pageData) *result.Result {
	c.View = name + ".html"
	return &result.Result{Code: result.OK, Data: pageDataMap(data)}
}

func (s *Server) errorResult(c *httpd.Ctx, code int, msg string) *result.Result {
	data := s.pageData("错误", "")
	data.Message = msg
	res := &result.Result{Code: result.OK, Data: pageDataMap(data)}
	cap := &captureResponse{header: make(http.Header)}
	if err := s.rd.Run(cap, &httpd.RenderContext{View: "error.html"}, res); err != nil {
		c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
		c.W.WriteHeader(code)
		_, _ = c.W.Write([]byte(msg))
		return &result.Result{Code: result.PASS}
	}
	c.W.Header().Set("Content-Type", "text/html; charset=utf-8")
	c.W.WriteHeader(code)
	_, _ = c.W.Write(cap.buf.Bytes())
	return &result.Result{Code: result.PASS}
}

type captureResponse struct {
	header http.Header
	buf    bytes.Buffer
}

func (c *captureResponse) Header() http.Header         { return c.header }
func (c *captureResponse) Write(p []byte) (int, error) { return c.buf.Write(p) }
func (c *captureResponse) WriteHeader(int)             {}

func pageDataMap(d pageData) map[string]any {
	m := make(map[string]any)
	v := reflect.ValueOf(d)
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		m[t.Field(i).Name] = v.Field(i).Interface()
	}
	return m
}

func resolveWebSource(dev string) (fs.FS, error) {
	if dev == "" {
		return webassets.FS, nil
	}
	abs, err := filepath.Abs(dev)
	if err != nil {
		return nil, err
	}
	if err := materializeDev(abs); err != nil {
		return nil, err
	}
	return os.DirFS(abs), nil
}

// materializeDev expands the embedded tree into path without overwriting
// files that already exist, so edits survive a restart.
func materializeDev(path string) error {
	return fs.WalkDir(webassets.FS, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(path, filepath.FromSlash(name))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if _, err := os.Stat(target); err == nil {
			return nil
		}
		b, err := fs.ReadFile(webassets.FS, name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}

func normalizePrefix(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return "", nil
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	if strings.Contains(p, "//") || strings.Contains(p, "..") {
		return "", fmt.Errorf("invalid prefix %q", p)
	}
	return p, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < 3 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func tailLines(path string, limit int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	const maxRead = 1 << 20
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	start := info.Size() - maxRead
	if start < 0 {
		start = 0
	}
	_, _ = f.Seek(start, 0)
	buf := make([]byte, maxRead)
	n, _ := f.Read(buf)
	lines := strings.Split(strings.TrimRight(string(buf[:n]), "\n"), "\n")
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines
}

// jsonFieldColumn projects a prototype field for the table page.
func jsonFieldColumn(f engine.JSONFieldDef) engine.ColumnInfo {
	typ := f.Spec
	if typ == "" {
		if f.ObjectArray || len(f.Children) > 0 {
			typ = "JSONB"
		} else {
			typ = f.Type.Name()
			if f.Type == engine.TypeEnum && f.EnumName != "" {
				typ = f.EnumName
			}
		}
	}
	return engine.ColumnInfo{Name: f.Name, Type: typ, Nullable: !f.Required, PrimaryKey: f.Key}
}

// logColumnInfos converts LOG column metadata to the generic table view.
func logColumnInfos(cols []engine.Column) []engine.ColumnInfo {
	out := make([]engine.ColumnInfo, len(cols))
	for i, c := range cols {
		info := engine.ColumnInfo{
			Name: c.Name, Type: c.Type.String(), Nullable: c.Nullable,
			PrimaryKey: c.PrimaryKey, Unique: c.Unique,
			AutoIncrement: c.AutoIncrement, HasDefault: c.HasDefault,
			Length: c.Length, Comment: c.Comment, EnumName: c.EnumName,
			CaseMode: c.CaseMode,
		}
		if c.HasDefault {
			info.Default = c.Default.String()
		}
		out[i] = info
	}
	return out
}

// schemaSpaces combines configured engine defaults with the spaces actually
// used by the schema's tables. Defaults without tables are still listed.
func schemaSpaces(v schemaView, defaults map[string]string) []spaceUseView {
	type key struct{ engine, space string }
	counts := map[key]int{}
	for _, t := range v.Tables {
		engine := t.Engine
		if t.External {
			engine = "sqlite"
		}
		space := t.Space
		if space == "" {
			space = v.Name
		}
		counts[key{engine, space}]++
	}
	seen := map[key]bool{}
	var out []spaceUseView
	for engine, space := range defaults {
		if space == "" {
			continue
		}
		k := key{engine, space}
		seen[k] = true
		out = append(out, spaceUseView{Engine: engine, Space: space, Default: true, Tables: counts[k]})
	}
	for k, n := range counts {
		if seen[k] || n == 0 {
			continue
		}
		out = append(out, spaceUseView{Engine: k.engine, Space: k.space, Tables: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Engine != out[j].Engine {
			return out[i].Engine < out[j].Engine
		}
		return out[i].Space < out[j].Space
	})
	return out
}
