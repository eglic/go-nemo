// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/engine"
)

// 本文件是 Web Handler 实现：每个类型嵌入 httpd.Base，只实现允许的 HTTP 方法，
// 由 cmd/nemo/web.go 显式注册到 Site。
type IndexHandler struct {
	httpd.Base
	S *Server
}

func (h *IndexHandler) GET(c *httpd.Ctx) *result.Result {
	s := h.S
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

type SpacesHandler struct {
	httpd.Base
	S *Server
}

type EnumsHandler struct {
	httpd.Base
	S *Server
}

func (h *EnumsHandler) GET(c *httpd.Ctx) *result.Result {
	s := h.S
	cat, err := s.cfg.DB.Catalog(context.Background())
	if err != nil {
		return s.errorResult(c, http.StatusInternalServerError, err.Error())
	}
	data := s.pageData("枚举", "enums")
	data.Enums = cat.Enums
	return s.renderResult(c, "enums", data)
}

func (h *SpacesHandler) GET(c *httpd.Ctx) *result.Result {
	s := h.S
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

type DBHandler struct {
	httpd.Base
	S *Server
}

func (h *DBHandler) GET(c *httpd.Ctx) *result.Result {
	s := h.S
	r := c.Unwrap()
	schemaName := c.Params.Get("schema")
	if schemaName == "" {
		return s.errorResult(c, http.StatusNotFound, "缺少 schema")
	}
	schemas, _, err := s.schemas()
	if err != nil {
		return s.errorResult(c, http.StatusInternalServerError, err.Error())
	}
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
	tableName := c.Params.Get("table")
	if tableName == "" {
		data := s.pageData("模式 "+schemaName, "")
		data.Schemas = schemas
		data.Schema = schema
		return s.renderResult(c, "schema", data)
	}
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

type EventsHandler struct {
	httpd.Base
	S *Server
}

func (h *EventsHandler) GET(c *httpd.Ctx) *result.Result {
	s := h.S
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

type HelpHandler struct {
	httpd.Base
	S *Server
}

func (h *HelpHandler) GET(c *httpd.Ctx) *result.Result {
	s := h.S
	data := s.pageData("帮助", "help")
	data.Functions = engine.FunctionNames()
	return s.renderResult(c, "help", data)
}

type FolderHandler struct {
	httpd.Base
	S *Server
}

func (h *FolderHandler) GET(c *httpd.Ctx) *result.Result {
	s := h.S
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

type QueryHandler struct {
	httpd.Base
	S *Server
}

func (h *QueryHandler) GET(c *httpd.Ctx) *result.Result  { return h.S.queryPage(c, false) }
func (h *QueryHandler) POST(c *httpd.Ctx) *result.Result { return h.S.queryPage(c, true) }

func (s *Server) queryPage(c *httpd.Ctx, post bool) *result.Result {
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
	if post {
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
	} else {
		data.QuerySQL = r.URL.Query().Get("sql")
	}
	data.History = s.history.List()
	return s.renderResult(c, "query", data)
}

type APIQueryHandler struct {
	httpd.Base
	S *Server
}

func (h *APIQueryHandler) POST(c *httpd.Ctx) *result.Result {
	s := h.S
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

type HistoryPinHandler struct {
	httpd.Base
	S *Server
}

func (h *HistoryPinHandler) POST(c *httpd.Ctx) *result.Result {
	s := h.S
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

type HistoryDeleteHandler struct {
	httpd.Base
	S *Server
}

func (h *HistoryDeleteHandler) POST(c *httpd.Ctx) *result.Result {
	s := h.S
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

type PingHandler struct {
	httpd.Base
	S *Server
}

func (h *PingHandler) GET(c *httpd.Ctx) *result.Result {
	r := c.Unwrap()
	w := c.W
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "GET required"})
		return &result.Result{Code: result.PASS}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "time": time.Now().Format(time.RFC3339)})
	return &result.Result{Code: result.PASS}
}

type ShutdownHandler struct {
	httpd.Base
	S *Server
}

func (h *ShutdownHandler) POST(c *httpd.Ctx) *result.Result {
	s := h.S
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
