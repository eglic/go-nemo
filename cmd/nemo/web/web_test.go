// SPDX-License-Identifier: MIT

package web_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"git.ziima.cn/eglic/nss-core/fence"
	httpd "git.ziima.cn/eglic/nss-core/httpd"
	corefilter "git.ziima.cn/eglic/nss-core/httpd/filter"
	"git.ziima.cn/eglic/nss-core/httpd/render"
	"git.ziima.cn/eglic/nss-core/httpd/server"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web/api"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web/ui"
	"git.ziima.cn/eglic/nss-nemo/engine"
)

func testHandler(t *testing.T, s *web.Server) http.Handler {
	t.Helper()
	embedFS := func(name string) fs.FS {
		if name == "web" {
			return s.WebFS()
		}
		return nil
	}
	wfs, err := fence.NewFromHost(s.Dir(), fence.MOUNT_READ_ONLY)
	if err != nil {
		t.Fatal(err)
	}
	wfs.SetEmbedFSResolver(embedFS)
	if err := wfs.MountReadonly("/assets", "embed+web://assets"); err != nil {
		t.Fatal(err)
	}
	coreSrv := server.NewServer(server.WithPrefix(s.Prefix()))
	st := coreSrv.DefaultSite()
	st.SetDocRoot(wfs)

	html, ok := st.GetRender("html").(*render.HTMLRender)
	if !ok {
		t.Fatal("html 渲染器不可用")
	}
	tpl := html.GetDefaultEngine()
	tpl.SetEmbedFSResolver(wfs.GetEmbedFSResolver())
	if err := tpl.SetTemplateRoot("embed+web:/"); err != nil {
		t.Fatal(err)
	}
	tpl.SetFileExtension("html")
	tpl.SetFileHashComputer(render.HashFilePathStat)
	tpl.SetShared("head", "menu", "foot", "ui/help/side", "ui/help/blocks")
	jsonRender := st.GetRender("json")
	if jsonRender == nil {
		t.Fatal("json 渲染器不可用")
	}
	st.AddRender("select", &render.SelectRender{HTML: html, JSON: jsonRender, Default: "html"})
	st.SetRenderer(st.GetRender("select"))

	st.AddFilterLast(corefilter.NewFirewallFilter())
	st.AddFilterLast(web.APIScopedFilter{Inner: corefilter.ReqIDFilter{}})
	st.AddFilterLast(web.APIScopedFilter{Inner: corefilter.TokenFilter{}})
	st.AddFilterLast(web.DocRootGuard{})

	for path, endpoint := range map[string]httpd.Endpoint{
		"/":                           ui.NewIndex(s),
		"/ui/space":                   ui.NewSpacePage(s),
		"/ui/types/enum":              ui.NewEnumPage(s),
		"/ui/schemas":                 ui.NewSchemasPage(s),
		"/ui/schemas/{name}":          ui.NewSchemaDetail(s),
		"/ui/tables/{schema}/{table}": ui.NewTableDetail(s),
		"/ui/files":                   ui.NewFilesPage(s),
		"/ui/query":                   ui.NewQueryPage(s),
		"/ui/data/{schema}/{table}":   ui.NewDataPage(s),
		"/ui/help":                    ui.NewHelpPage(s),
		"/ui/help/{topic}":            ui.NewHelpPage(s),
		"/api/ping":                   api.NewPing(s),
		"/api/shutdown":               api.NewShutdown(s),
		"/api/query":                  api.NewQuery(s),
		"/api/op/space/create":        api.NewSpaceCreate(s),
		"/api/op/schema/create":       api.NewSchemaCreate(s),
		"/api/op/table/create":        api.NewTableCreate(s),
		"/api/op/enum/create":         api.NewEnumCreate(s),
		"/api/op/column/add":          api.NewColumnAdd(s),
		"/api/op/column/drop":         api.NewColumnDrop(s),
		"/api/op/column/rename":       api.NewColumnRename(s),
		"/api/op/table/ddl":           api.NewTableDDL(s),
		"/api/op/sequences":           api.NewSequences(s),
	} {
		st.AddNativeHandler(path, endpoint)
	}
	return coreSrv.Handler()
}

func testServer(t *testing.T) (*web.Server, func()) {
	t.Helper()
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INTEGER PRIMARY KEY, v VARCHAR(1024))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (1, 'a'), (2, 'b')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `CREATE TYPE mood AS ENUM (
		CASE 'happy' COMMENT '开心',
		CASE 'sad' COMMENT '悲伤'
	) UPPER COMMENT '心情'`, nil); err != nil {
		t.Fatal(err)
	}
	srv, err := web.New(web.Config{DB: db, Dir: dir, Bind: "127.0.0.1", Port: 0, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	return srv, func() { _ = db.Close() }
}

type envelope struct {
	Code string         `json:"code"`
	Text string         `json:"text"`
	Data map[string]any `json:"data"`
}

func get(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Body.String()
}

func getCode(t *testing.T, h http.Handler, path string, want int) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != want {
		t.Fatalf("GET %s = %d, want %d: %s", path, rec.Code, want, rec.Body.String())
	}
	return rec.Body.String()
}

func postJSON(t *testing.T, h http.Handler, path, body string) envelope {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s = %d: %s", path, rec.Code, rec.Body.String())
	}
	var got envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("POST %s JSON: %v: %s", path, err, rec.Body.String())
	}
	return got
}

func assertOK(t *testing.T, path string, got envelope) {
	t.Helper()
	if got.Code != "OK" {
		t.Fatalf("POST %s = %+v", path, got)
	}
}

func getEnvelope(t *testing.T, h http.Handler, path string) envelope {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
	}
	var got envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("GET %s JSON: %v: %s", path, err, rec.Body.String())
	}
	return got
}

func TestPingEnvelope(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	h := testHandler(t, srv)
	got := getEnvelope(t, h, "/api/ping")
	if got.Code != "OK" || got.Data["ok"] != true {
		t.Fatalf("GET /api/ping = %+v", got)
	}
}

func hasAll(t *testing.T, path, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Fatalf("%s missing %q", path, want)
		}
	}
}

func TestPagesAndOldRoutes(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	h := testHandler(t, srv)

	for _, path := range []string{
		"/", "/ui/space", "/ui/types/enum", "/ui/schemas", "/ui/schemas/main",
		"/ui/tables/main/t", "/ui/query", "/ui/data/main/t",
		"/ui/files", "/ui/help", "/ui/help/functions", "/ui/help/variables",
	} {
		getCode(t, h, path, http.StatusOK)
	}
	for _, path := range []string{
		"/query", "/spaces", "/types", "/vars", "/folder", "/events", "/help",
		"/db/main", "/db/main/t", "/enums",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("old route %s = %d, want 404", path, rec.Code)
		}
	}

	hasAll(t, "/ui/space", get(t, h, "/ui/space"), "表空间", "main.nm", "log")
	hasAll(t, "/ui/types/enum", get(t, h, "/ui/types/enum"), "mood", "UPPER", "心情", "happy", "开心", "nss-drawer")
	hasAll(t, "/ui/schemas/main", get(t, h, "/ui/schemas/main"), "模式 main", "数据表", "t")
	if strings.Contains(get(t, h, "/ui/schemas/main"), "枚举类型") {
		t.Fatal("schema detail still renders global ENUM block")
	}
	hasAll(t, "/ui/help/variables", get(t, h, "/ui/help/variables"), "@@nemo_cache_size", "用途")
	hasAll(t, "/ui/help/functions", get(t, h, "/ui/help/functions"), "函数清单", "<table")
	hasAll(t, "/ui/files", get(t, h, "/ui/files"), "文件清单", "main.nm")
}

func TestHelpGuideAndTopics(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	h := testHandler(t, srv)

	home := get(t, h, "/ui/help")
	hasAll(t, "/ui/help", home,
		"新手引导", "nemo 是什么", "第 1 步", "第 2 步", "第 3 步", "第 4 步",
		"CREATE TABLE hello", "/ui/help/language", "/ui/help/engines",
	)
	topics := map[string]string{
		"types":      "1024 码点",
		"config":     "页大小只在首次创建对应文件时生效",
		"engines":    "CREATE JSON TABLE",
		"functions":  "函数清单",
		"variables":  "@@nemo_cache_size",
		"language":   "DDL",
		"sql-select": "窗口函数",
		"sql-space":  "CREATE NEMO SPACE",
		"sql-schema": "REMOUNT",
		"sql-table":  "ALTER TABLE",
		"sql-type":   "类型 TYPE（ENUM）",
		"sql-data":   "ON CONFLICT",
		"sql-misc":   "metadata.tables",
		"tools":      "nemo archive",
	}
	for topic, want := range topics {
		path := "/ui/help/" + topic
		body := getCode(t, h, path, http.StatusOK)
		hasAll(t, path, body, want)
	}
}

func TestQueryAPIEnvelope(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	h := testHandler(t, srv)

	got := postJSON(t, h, "/api/query", `{"sql":"SELECT * FROM t ORDER BY id","schema":"main"}`)
	assertOK(t, "/api/query", got)
	rows, ok := got.Data["rows"].([]any)
	if !ok || len(rows) != 2 {
		t.Fatalf("query rows = %#v", got.Data["rows"])
	}
	cols, ok := got.Data["columns"].([]any)
	if !ok || len(cols) == 0 || cols[0] != "id" {
		t.Fatalf("query columns = %#v", got.Data["columns"])
	}
	hasAll(t, "/ui/query", get(t, h, "/ui/query"), "SELECT * FROM t ORDER BY id")

	bad := postJSON(t, h, "/api/query", `{"sql":"SELECT 1"}`)
	if bad.Code != "OK" {
		t.Fatalf("query without content type = %+v", bad)
	}
}

func TestQueryAPIRejectsNonJSONContentType(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	h := testHandler(t, srv)
	req := httptest.NewRequest(http.MethodPost, "/api/query", strings.NewReader("sql=SELECT+1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var got envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Code != "PARAM" || !strings.Contains(got.Text, "application/json") {
		t.Fatalf("content-type guard = %+v", got)
	}
}

func TestOpEndpoints(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	h := testHandler(t, srv)

	cases := []struct{ path, body string }{
		{"/api/op/space/create", `{"engine":"nemo","name":"cs","page":4096,"comment":"test space"}`},
		{"/api/op/schema/create", `{"name":"ote","engine":"nemo","space":"cs"}`},
		{"/api/op/table/create", `{"name":"demo","schema":"ote","engine":"nemo","columns":[{"name":"id","type":"INTEGER","primary_key":true,"nullable":false},{"name":"note","type":"VARCHAR","length":64,"nullable":true}]}`},
		{"/api/op/enum/create", `{"name":"mood2","values":["happy","sad"],"case_mode":"UPPER","comment":"心情"}`},
		{"/api/op/column/add", `{"table":"ote.demo","column":"extra","type":"VARCHAR","length":32,"nullable":true}`},
		{"/api/op/column/rename", `{"table":"ote.demo","column":"extra","new_name":"label"}`},
	}
	for _, tc := range cases {
		assertOK(t, tc.path, postJSON(t, h, tc.path, tc.body))
	}
	ddl := postJSON(t, h, "/api/op/table/ddl", `{"table":"ote.demo"}`)
	assertOK(t, "/api/op/table/ddl", ddl)
	if sql, ok := ddl.Data["sql"].(string); !ok || !strings.Contains(sql, "CREATE TABLE") {
		t.Fatalf("ddl = %#v", ddl.Data["sql"])
	}
	seq := postJSON(t, h, "/api/op/sequences", `{}`)
	assertOK(t, "/api/op/sequences", seq)
	if _, ok := seq.Data["sequences"].([]any); !ok {
		t.Fatalf("sequences = %#v", seq.Data["sequences"])
	}
	assertOK(t, "/api/op/column/drop", postJSON(t, h, "/api/op/column/drop", `{"table":"ote.demo","column":"label"}`))
}

func TestReadOnlyWeb(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE c (id INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := engine.OpenWithOptions(dir, engine.OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	srv, err := web.New(web.Config{DB: ro, Dir: dir, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, srv)
	getCode(t, h, "/ui/tables/main/c", http.StatusOK)
	assertOK(t, "/api/query", postJSON(t, h, "/api/query", `{"sql":"SELECT * FROM c"}`))
	write := postJSON(t, h, "/api/query", `{"sql":"INSERT INTO c VALUES (1)"}`)
	if write.Code == "OK" || !strings.Contains(write.Text, "只读") {
		t.Fatalf("read-only query = %+v", write)
	}
	ddl := postJSON(t, h, "/api/op/space/create", `{"engine":"nemo","name":"ro_space"}`)
	if ddl.Code != "DENY" {
		t.Fatalf("read-only ddl = %+v", ddl)
	}
}

func TestJSONAndFIFOAndLogPages(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, sql := range []string{
		`CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY, name: VARCHAR(16) } ALLOW EXTRA`,
		`INSERT INTO c(id, name) VALUES (1, 'a')`,
		`CREATE FIFO TABLE q (id BIGINT, name VARCHAR(20))`,
		`INSERT INTO q (id,name) VALUES (1,'a')`,
		`CREATE LOG TABLE demo_log (id BIGINT, level VARCHAR(8), message VARCHAR(64))`,
		`INSERT INTO demo_log (id, level, message) VALUES (1, 'info', 'hello')`,
	} {
		if _, err := db.Exec(ctx, sql, nil); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	srv, err := web.New(web.Config{DB: db, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, srv)
	getCode(t, h, "/ui/tables", http.StatusNotFound)
	hasAll(t, "/ui/tables/main/c", get(t, h, "/ui/tables/main/c"), "JSON", "c")
	hasAll(t, "/ui/data/main/c", get(t, h, "/ui/data/main/c"), "a")
	hasAll(t, "/ui/data/main/q", get(t, h, "/ui/data/main/q"), "FIFO", "a")
	hasAll(t, "/ui/tables/main/demo_log", get(t, h, "/ui/tables/main/demo_log"), "log", "demo_log")
	got := postJSON(t, h, "/api/query", `{"sql":"SELECT id, name FROM c ORDER BY id"}`)
	assertOK(t, "/api/query", got)
}

func TestTableDataPagination(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	var insert strings.Builder
	insert.WriteString("INSERT INTO c(id) VALUES ")
	for i := 1; i <= 250; i++ {
		if i > 1 {
			insert.WriteString(",")
		}
		insert.WriteString("(" + strconv.Itoa(i) + ")")
	}
	if _, err := db.Exec(ctx, insert.String(), nil); err != nil {
		t.Fatal(err)
	}
	srv, err := web.New(web.Config{DB: db, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	summary := &web.TableSummary{Name: "c", FullName: "c", Engine: "json"}
	rows, total, err := srv.TablePageRows(ctx, summary, 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if total != 250 || len(rows) != 100 || rows[0][0] != "101" {
		t.Fatalf("page = %d rows, total %d, first %v", len(rows), total, rows[0])
	}
	h := testHandler(t, srv)
	hasAll(t, "/ui/data/main/c?offset=100", get(t, h, "/ui/data/main/c?offset=100"), "下一页", "250")
}

func TestDocRootGuardAndAssets(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	h := testHandler(t, srv)
	for _, path := range []string{"/data.nm", "/master.nm", "/nemo.cnf"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("docroot file %s = %d, want 404", path, rec.Code)
		}
	}
	for _, path := range []string{"/assets/app.js", "/assets/ui-admin.js", "/assets/nss-ui.js"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("asset %s = %d, %d bytes", path, rec.Code, rec.Body.Len())
		}
	}
}

func TestMethodContracts(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	h := testHandler(t, srv)
	cases := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/api/ping", http.StatusOK},
		{http.MethodPost, "/api/ping", http.StatusBadRequest},
		{http.MethodGet, "/api/query", http.StatusBadRequest},
		{http.MethodGet, "/api/op/space/create", http.StatusBadRequest},
		{http.MethodPost, "/", http.StatusBadRequest},
		{http.MethodGet, "/ui/query", http.StatusOK},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}

func TestPrefixServing(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv, err := web.New(web.Config{DB: db, Dir: dir, Prefix: "/nss"})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, srv)
	getCode(t, h, "/nss/api/ping", http.StatusOK)
	getCode(t, h, "/nss/ui/space", http.StatusOK)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/ping", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/api/ping without prefix = %d, want 404", rec.Code)
	}
}

func TestEmbeddedWebSource(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv, err := web.New(web.Config{DB: db, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, srv)
	getCode(t, h, "/", http.StatusOK)
	getCode(t, h, "/ui/help", http.StatusOK)
	getCode(t, h, "/assets/ui-admin.js", http.StatusOK)
}
