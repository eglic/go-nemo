// SPDX-License-Identifier: MIT

// Package web is the nemo local Web console. It is split into three layers:
//
//   - this package: Config/Server, shared view types and engine-backed helpers;
//   - web/api:  /api/op/* mutation endpoints and supporting data endpoints;
//   - web/ui:   / and /ui/* page endpoints.
//
// Every endpoint is an httpd.Endpoint embedded on httpd.Base and returns a
// result.Result; rendering is always performed by the Site renderer selected
// through Result.Meta.MVC.Render (html for pages, json for API).
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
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
	Shutdown func()
}

type Server struct {
	cfg      Config
	webFS    fs.FS
	history  *History
	shutdown sync.Once
}

// ---- Server accessors used by the api/ui subpackages ----

func (s *Server) DB() *engine.DB    { return s.cfg.DB }
func (s *Server) Dir() string       { return s.cfg.Dir }
func (s *Server) IsReadOnly() bool  { return s.cfg.ReadOnly }
func (s *Server) History() *History { return s.history }

// Prefix returns the normalized URL prefix.
func (s *Server) Prefix() string { return s.cfg.Prefix }

// RequestShutdown triggers the graceful shutdown hook exactly once.
func (s *Server) RequestShutdown() {
	s.shutdown.Do(func() {
		if s.cfg.Shutdown != nil {
			s.cfg.Shutdown()
		}
	})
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
	h, err := newHistory(cfg.Dir)
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, webFS: webFS, history: h}, nil
}

func (s *Server) URL() string {
	host := s.cfg.Bind
	if host == "0.0.0.0" || host == "::" || host == "" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%d%s", host, s.cfg.Port, s.cfg.Prefix)
}

// WebFS returns the template/static filesystem (embed or --dev directory).
func (s *Server) WebFS() fs.FS { return s.webFS }

// ---- Page data ----

// HelpBlock is one titled section on a /ui/help/* page.
type HelpBlock struct {
	Title    string
	Body     string
	Items    []string
	Code     string
	Link     string
	LinkText string
}

type pageData struct {
	Title, Prefix, Active, DBPath, Version string
	Product                                string
	ContentVersion                         uint64
	Schemas                                []schemaView
	TableCount                             int
	Schema                                 *schemaView
	Table                                  *tableView
	Tables                                 []tableSummary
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
	TableWritable                          bool
	SchemaWritable                         bool
	Message                                string
	Globals                                []engine.SystemVariable
	Functions                              []string
	Spaces                                 []spaceView
	Enums                                  []engine.EnumInfo
	Sequences                              []engine.SequenceInfo
	Archives                               []archiveView
	HelpTitle                              string
	HelpIntro                              string
	HelpBlocks                             []HelpBlock
	TableScript                            string
	EngineFilter                           string
	SchemaFilter                           string
}

// PageData creates the shared page data with common fields populated.
func (s *Server) PageData(title, active string) pageData {
	return pageData{
		Title: title, Prefix: s.cfg.Prefix, Active: active, Product: engine.ProductName,
		DBPath: s.cfg.Dir, Version: engine.EngineVersion(),
		ContentVersion: s.cfg.DB.ContentVersion(), ReadOnly: s.cfg.ReadOnly,
		TableWritable: true, SchemaWritable: true,
	}
}

// helper aliases kept unexported for the ui subpackage via exported wrappers below.
type (
	SchemaView   = schemaView
	SpaceUseView = spaceUseView
	TableSummary = tableSummary
	TableView    = tableView
	QueryResult  = queryResult
	FolderView   = folderView
	SpaceView    = spaceView
	ArchiveView  = archiveView
)

// ---- Rendering helpers (Site renderer is always responsible for output) ----

// RenderPage sets the view name and returns a Result for the HTML renderer.
func (s *Server) RenderPage(c *httpd.Ctx, name string, data pageData) *result.Result {
	c.View = name
	return result.NewWithData(PageDataMap(data))
}

// ErrorPage returns an HTML error Result with an explicit HTTP status.
func (s *Server) ErrorPage(_ *httpd.Ctx, code int, msg string) *result.Result {
	res := result.Errorf(result.ERROR, "%s", msg)
	res.SetMetaOf(result.ResultMeta{Http: result.ResultMetaOfHttp{Status: code}})
	return res
}

// JSONResult wraps data in a result envelope rendered by the Site JSON renderer.
func JSONResult(data map[string]any) *result.Result {
	res := result.NewWithData(data)
	res.SetMetaOf(result.ResultMeta{MVC: result.ResultMetaOfMVC{Render: "json"}})
	return res
}

// JSONError wraps an error in a result envelope rendered by the Site JSON renderer.
func JSONError(code result.Code, text string) *result.Result {
	res := result.Errorf(code, "%s", text)
	res.SetMetaOf(result.ResultMeta{MVC: result.ResultMetaOfMVC{Render: "json"}})
	return res
}

// PageDataMap exposes all pageData fields as template data.
func PageDataMap(d any) map[string]any {
	m := make(map[string]any)
	v := reflect.ValueOf(d)
	if v.Kind() != reflect.Struct {
		return m
	}
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		m[t.Field(i).Name] = v.Field(i).Interface()
	}
	return m
}

// ---- Shared helpers used by api/ui subpackages ----

func QuoteSQLName(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func HumanBytes(n int64) string {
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

func CleanFolderPath(raw string) (string, error) {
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

func FileIcon(name string) string {
	switch {
	case name == "data.nm", name == "master.nm":
		return "fa-hard-drive"
	case name == "lock":
		return "fa-lock"
	case name == "error.log":
		return "fa-triangle-exclamation"
	case name == "history.json":
		return "fa-clock-rotate-left"
	case strings.HasSuffix(name, ".db"):
		return "fa-database"
	case strings.HasSuffix(name, ".wal"):
		return "fa-file-lines"
	default:
		return "fa-file"
	}
}

func TailLines(filePath string, limit int) []string {
	f, err := os.Open(filePath)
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

func IsQuerySQL(s string) bool {
	q := strings.ToUpper(strings.TrimSpace(stripSQLLiterals(s)))
	if startsWithKeyword(q, "SELECT") || startsWithKeyword(q, "WITH") || startsWithKeyword(q, "EXPLAIN") {
		return true
	}
	return containsKeyword(q, "RETURNING")
}

func IsReadOnlySQL(s string) bool {
	q := strings.ToUpper(strings.TrimSpace(stripSQLLiterals(s)))
	return startsWithKeyword(q, "SELECT") || startsWithKeyword(q, "WITH") || startsWithKeyword(q, "EXPLAIN")
}

// stripSQLLiterals blanks comments and quoted text so keyword detection is not
// misled by words that appear inside string literals or identifiers. It keeps
// replacement characters out of the output by writing spaces instead.
func stripSQLLiterals(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '-' && i+1 < len(s) && s[i+1] == '-' {
			for i < len(s) && s[i] != '\n' {
				b.WriteByte(' ')
				i++
			}
			if i < len(s) {
				b.WriteByte('\n')
			}
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			b.WriteString("  ")
			i += 2
			for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
				b.WriteByte(' ')
				i++
			}
			if i+1 < len(s) {
				b.WriteString("  ")
				i++
			}
			continue
		}
		if c == '$' {
			if tag := dollarTagAt(s, i); tag != "" {
				b.WriteString(strings.Repeat(" ", len(tag)))
				if end := strings.Index(s[i+len(tag):], tag); end >= 0 {
					i += len(tag) + end + len(tag) - 1
				} else {
					i = len(s) - 1
				}
				continue
			}
		}
		quote := byte(0)
		switch c {
		case '\'', '"', '`':
			quote = c
		}
		if quote != 0 {
			b.WriteByte(' ')
			for i++; i < len(s); i++ {
				b.WriteByte(' ')
				if s[i] != quote {
					continue
				}
				if i+1 < len(s) && s[i+1] == quote {
					b.WriteByte(' ')
					i++
					continue
				}
				break
			}
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func dollarTagAt(s string, i int) string {
	if i >= len(s) || s[i] != '$' {
		return ""
	}
	j := i + 1
	for j < len(s) && (isASCIIAlnum(s[j]) || s[j] == '_') {
		j++
	}
	if j >= len(s) || s[j] != '$' {
		return ""
	}
	return s[i : j+1]
}

func isASCIIAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

func startsWithKeyword(q, kw string) bool {
	if len(q) < len(kw) || !strings.EqualFold(q[:len(kw)], kw) {
		return false
	}
	return len(q) == len(kw) || !isKeywordChar(q[len(kw)])
}

func containsKeyword(q, kw string) bool {
	for i := 0; i+len(kw) <= len(q); i++ {
		if !strings.EqualFold(q[i:i+len(kw)], kw) {
			continue
		}
		if i > 0 && isKeywordChar(q[i-1]) {
			continue
		}
		if i+len(kw) < len(q) && isKeywordChar(q[i+len(kw)]) {
			continue
		}
		return true
	}
	return false
}

func isKeywordChar(c byte) bool { return isASCIIAlnum(c) || c == '_' }

// Execute runs one SQL statement through the engine, recording it in history.
func (s *Server) Execute(sqlText, schema string) (*queryResult, error) {
	ctx := engine.WithSource(context.Background(), "web")
	sqlText = strings.TrimSpace(sqlText)
	if sqlText == "" {
		return nil, errors.New("SQL 不能为空")
	}
	if s.cfg.ReadOnly && !IsReadOnlySQL(sqlText) {
		return nil, errors.New("只读模式不允许写操作")
	}
	if IsQuerySQL(sqlText) {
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

// ---- Web source resolution ----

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

// materializeDev expands the embedded tree into path without overwriting files
// that already exist, so edits survive a restart.
func materializeDev(p string) error {
	return fs.WalkDir(webassets.FS, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(p, filepath.FromSlash(name))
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

// ---- JSON request body decode (Content-Type: application/json) ----

// DecodeJSONBody parses the request body as a JSON object. The Site has already
// called Ctx.Parse() before the endpoint runs, so Ctx.Data is populated.
func DecodeJSONBody(c *httpd.Ctx) (map[string]any, *result.Result) {
	if ct := c.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		return nil, JSONError(result.PARAM, "Content-Type must be application/json")
	}
	// AddNativeHandler stores httpd.Endpoint directly; Site does not parse the
	// body on that path. Parse is idempotent and safe when a wrapper already did.
	if err := c.Parse(); err != nil {
		return nil, JSONError(result.PARAM, err.Error())
	}
	v, ok := c.Data.JSON()
	if !ok {
		return nil, JSONError(result.PARAM, "request body must be a JSON object")
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, JSONError(result.PARAM, "request body must be a JSON object")
	}
	return m, nil
}

// JSONString extracts a required string field from a JSON object.
func JSONString(m map[string]any, key string) (string, bool) {
	v, ok := m[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return strings.TrimSpace(s), ok && s != ""
}

// JSONStringSlice extracts an optional array-of-strings field.
func JSONStringSlice(m map[string]any, key string) []string {
	v, ok := m[key]
	if !ok {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

// JSONInt extracts an optional integer field (JSON numbers decode as float64).
func JSONInt(m map[string]any, key string, def int) int {
	v, ok := m[key]
	if !ok {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return def
}
