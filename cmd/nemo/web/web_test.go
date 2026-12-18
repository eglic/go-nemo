// SPDX-License-Identifier: MIT

package web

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
	"git.ziima.cn/eglic/nss-core/httpd/render"
	"git.ziima.cn/eglic/nss-core/httpd/server"
	"git.ziima.cn/eglic/nss-nemo/engine"
)

func testHandler(t *testing.T, s *Server) http.Handler {
	t.Helper()
	embedFS := func(name string) fs.FS {
		if name == "web" {
			return s.WebFS()
		}
		return nil
	}
	wfs := fence.NewEmpty()
	wfs.SetEmbedFSResolver(embedFS)
	if err := wfs.MountReadonly("/db", s.cfg.Dir); err != nil {
		t.Fatal(err)
	}
	if err := wfs.MountReadonly("/assets", "embed+web://assets"); err != nil {
		t.Fatal(err)
	}
	sv := server.NewServer(server.WithPrefix(s.Prefix()))
	st := sv.DefaultSite()
	st.SetDocRoot(wfs)
	st.AddIndexFile("index.html")
	rd, ok := st.GetRender("html").(*render.HTMLRender)
	if !ok {
		t.Fatal("html 渲染器不可用")
	}
	tpl := rd.GetDefaultEngine()
	tpl.SetEmbedFSResolver(wfs.GetEmbedFSResolver())
	if err := tpl.SetTemplateRoot("embed+web:/"); err != nil {
		t.Fatal(err)
	}
	tpl.SetFileExtension("html")
	tpl.SetFileHashComputer(render.HashFilePathStat)
	tpl.SetShared("head", "menu", "foot")
	for path, h := range map[string]httpd.Endpoint{
		"/":                   &IndexHandler{S: s},
		"/query":              &QueryHandler{S: s},
		"/events":             &EventsHandler{S: s},
		"/folder":             &FolderHandler{S: s},
		"/help":               &HelpHandler{S: s},
		"/spaces":             &SpacesHandler{S: s},
		"/enums":              &EnumsHandler{S: s},
		"/db":                 &DBHandler{S: s},
		"/api/query":          &APIQueryHandler{S: s},
		"/api/history/pin":    &HistoryPinHandler{S: s},
		"/api/history/delete": &HistoryDeleteHandler{S: s},
		"/api/ping":           &PingHandler{S: s},
		"/api/shutdown":       &ShutdownHandler{S: s},
	} {
		st.AddNativeHandler(path, h)
	}
	st.AddNativeHandler("/db/{schema}", &DBHandler{S: s})
	st.AddNativeHandler("/db/{schema}/{table}", &DBHandler{S: s})
	return sv.Handler()
}

func testServer(t *testing.T) (*Server, func()) {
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
	srv, err := New(Config{DB: db, Dir: dir, Bind: "127.0.0.1", Port: 0, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	return srv, func() { _ = db.Close() }
}

func TestPagesAndAPIQuery(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	h := testHandler(t, srv)
	for _, path := range []string{"/", "/spaces", "/enums", "/db/main", "/db/main/t", "/query", "/events", "/folder", "/folder?path=wal", "/help"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	sreq := httptest.NewRequest(http.MethodGet, "/spaces", nil)
	srec := httptest.NewRecorder()
	h.ServeHTTP(srec, sreq)
	for _, want := range []string{"空间", "nemo", "main.nm", "log"} {
		if !strings.Contains(srec.Body.String(), want) {
			t.Fatalf("spaces page missing %q", want)
		}
	}
	ereq := httptest.NewRequest(http.MethodGet, "/enums", nil)
	erec := httptest.NewRecorder()
	h.ServeHTTP(erec, ereq)
	for _, want := range []string{"mood", "UPPER", "心情", "happy", "开心"} {
		if !strings.Contains(erec.Body.String(), want) {
			t.Fatalf("enums page missing %q", want)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/query", strings.NewReader(`{"sql":"SELECT * FROM t ORDER BY id","schema":"main"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("api query = %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		OK      bool       `json:"ok"`
		Columns []string   `json:"columns"`
		Rows    [][]string `json:"rows"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.OK || len(got.Rows) != 2 || got.Columns[0] != "id" {
		t.Fatalf("api result = %+v", got)
	}
	// The query above is recorded; /query must render the notebook without a
	// template error (ShortSQL preview).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/query", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SELECT * FROM t") {
		t.Fatalf("query page = %d: %s", rec.Code, rec.Body.String())
	}
	// Schema page shows default/used spaces; index shows page-cache globals.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main", nil))
	for _, want := range []string{"空间", "nemo", "main"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("schema page missing %q", want)
		}
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, want := range []string{"@@nemo_cache_size", "@@json_cache_size", "@@fifo_cache_size"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("index missing %q", want)
		}
	}
}

func TestHistoryOrderingPinDelete(t *testing.T) {
	h, err := newHistory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Record("SELECT 2", "main"); err != nil {
		t.Fatal(err)
	}
	if err := h.Record("SELECT 1", "main"); err != nil {
		t.Fatal(err)
	}
	if err := h.Record("SELECT 1", "main"); err != nil {
		t.Fatal(err)
	}
	list := h.List()
	if len(list) != 2 || list[0].SQL != "SELECT 1" || list[0].N != 2 {
		t.Fatalf("ordering = %+v", list)
	}
	id := list[0].ID
	if err := h.Pin(id, true); err != nil {
		t.Fatal(err)
	}
	if err := h.Delete(id); err == nil {
		t.Fatal("deleted pinned entry")
	}
	if err := h.Pin(id, false); err != nil {
		t.Fatal(err)
	}
	if err := h.Delete(id); err != nil {
		t.Fatal(err)
	}
	if len(h.List()) != 1 {
		t.Fatalf("delete result = %+v", h.List())
	}
}

func TestHistoryCDATAAndPersist(t *testing.T) {
	dir := t.TempDir()
	h, err := newHistory(dir)
	if err != nil {
		t.Fatal(err)
	}
	sql := "SELECT ']]>' AS marker"
	if err := h.Record(sql, "main"); err != nil {
		t.Fatal(err)
	}
	re, err := newHistory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := re.List(); len(got) != 1 || got[0].SQL != sql {
		t.Fatalf("persisted history = %+v", got)
	}
}

func TestPrefixNormalization(t *testing.T) {
	p, err := normalizePrefix("nss/")
	if err != nil || p != "/nss" {
		t.Fatalf("prefix = %q, %v", p, err)
	}
}

func TestPrefixServing(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	srv.cfg.Prefix = "/nss"
	h := testHandler(t, srv)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nss/api/ping", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/nss/api/ping = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/ping", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/api/ping without prefix = %d, want 404", rec.Code)
	}
}

func TestPingAndFolderTraversal(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	h := testHandler(t, srv)
	req := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("ping = %d: %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/folder?path=..", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("folder traversal = %d, want 400", rec.Code)
	}
}

func TestHandlersFollowEndpointMethods(t *testing.T) {
	srv, done := testServer(t)
	defer done()
	h := testHandler(t, srv)
	cases := []struct {
		method, target string
		want           int
	}{
		{http.MethodGet, "/api/ping", http.StatusOK},
		{http.MethodPost, "/api/ping", http.StatusBadRequest},
		{http.MethodGet, "/api/query", http.StatusBadRequest},
		{http.MethodPost, "/", http.StatusBadRequest},
		{http.MethodGet, "/query", http.StatusOK},
		{http.MethodPost, "/query", http.StatusOK},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.target, nil))
		if rec.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.target, rec.Code, tc.want)
		}
	}
}

func TestEmbeddedWebSource(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv, err := New(Config{DB: db, Dir: dir, Bind: "127.0.0.1", Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	testHandler(t, srv).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("embedded home = %d: %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/assets/img/favicon.png", nil)
	rec = httptest.NewRecorder()
	testHandler(t, srv).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
		t.Fatalf("embedded favicon = %d, %d bytes", rec.Code, rec.Body.Len())
	}
}

func TestDevMaterializesFiles(t *testing.T) {
	dev := filepath.Join(t.TempDir(), "web-dev")
	fsys, err := resolveWebSource(dev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(fsys, "head.html"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(fsys, "assets/img/favicon.png"); err != nil {
		t.Fatal(err)
	}
}

// TestJSONCollectionPages checks JSON collections appear in the schema page,
// their table page renders documents, and the query API returns them.
func TestJSONCollectionPages(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE {
		id: BIGINT REQUIRED PRIMARY KEY,
		name: VARCHAR(16),
		items: OBJECT ARRAY { sku: TEXT }
	} ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c(id, $) VALUES
		(1, '{"id":1,"name":"a","items":[{"sku":"A"}]}'),
		(2, '{"id":2,"name":"b"}')`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `CREATE INDEX c_name ON c ($.name)`, nil); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{DB: db, Dir: dir, Bind: "127.0.0.1", Port: 0, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, srv)

	req := httptest.NewRequest(http.MethodGet, "/db/main", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("schema page = %d: %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"c", "JSON"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("schema page missing %q", want)
		}
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main/c", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("table page = %d: %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"每行是一个 JSON 文档", "JSON 引擎", "sku", "items", "路径索引", "c_name", "$.name"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("table page missing %q", want)
		}
	}

	req = httptest.NewRequest(http.MethodPost, "/api/query", strings.NewReader(`{"sql":"SELECT id, $ FROM c ORDER BY id","schema":"main"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("api query = %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		OK   bool       `json:"ok"`
		Rows [][]string `json:"rows"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.OK || len(got.Rows) != 2 || !strings.Contains(got.Rows[0][1], `"name":"a"`) {
		t.Fatalf("api rows = %+v", got.Rows)
	}
}

// TestJSONReadOnlyWeb checks the read-only console can browse JSON collections
// and still rejects writes.
func TestJSONReadOnlyWeb(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY, name: VARCHAR(16) } ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c(id, $) VALUES (1, '{"id":1,"name":"a"}')`, nil); err != nil {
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
	srv, err := New(Config{DB: ro, Dir: dir, Bind: "127.0.0.1", Port: 0, ReadOnly: true, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, srv)

	req := httptest.NewRequest(http.MethodGet, "/db/main", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "c") {
		t.Fatalf("readonly schema page = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main/c", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "name") {
		t.Fatalf("readonly table page = %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/query", strings.NewReader(`{"sql":"SELECT id FROM c","schema":"main"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("readonly query = %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/query", strings.NewReader(`{"sql":"INSERT INTO c(id) VALUES (2)","schema":"main"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "只读") {
		t.Fatalf("readonly write response: %s", rec.Body.String())
	}
}

// TestJSONTablePagePagination checks JSON collection pages are fetched with
// LIMIT/OFFSET instead of materialising the whole collection.
func TestJSONTablePagePagination(t *testing.T) {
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
		insert.WriteString("(")
		insert.WriteString(strconv.Itoa(i))
		insert.WriteString(")")
	}
	if _, err := db.Exec(ctx, insert.String(), nil); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{DB: db, Dir: dir, Bind: "127.0.0.1", Port: 0, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		t.Fatal(err)
	}
	summary := tableSummary{Name: "c", FullName: "c", Engine: "json"}
	rows, total, err := srv.tablePageRows(ctx, &summary, 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if total != 250 || len(rows) != 100 {
		t.Fatalf("page = %d rows, total %d", len(rows), total)
	}
	if rows[0][0] != "101" {
		t.Fatalf("page starts at %q, want 101", rows[0][0])
	}
	h := testHandler(t, srv)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main/c?offset=200", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("page http = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "下一页") && !strings.Contains(rec.Body.String(), "共 250 行") {
		t.Fatalf("pager/total missing from page")
	}
}

// TestFIFOCollectionPages checks FIFO queues appear in the schema page and
// their table page renders queued rows read-only.
func TestFIFOCollectionPages(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE FIFO TABLE q (id BIGINT, name VARCHAR(20))`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO q (id,name) VALUES (1,'a'),(2,'b')`, nil); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{DB: db, Dir: dir, Bind: "127.0.0.1", Port: 0, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, srv)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "FIFO") || !strings.Contains(rec.Body.String(), "q") {
		t.Fatalf("schema page = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main/q", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "FIFO") || !strings.Contains(rec.Body.String(), "容量") {
		t.Fatalf("fifo table page = %d: %s", rec.Code, rec.Body.String())
	}
}

// TestFIFOReadOnlyWeb checks read-only Web lists and renders FIFO queues.
func TestFIFOReadOnlyWeb(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE FIFO TABLE q (id BIGINT)`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO q (id) VALUES (1)`, nil); err != nil {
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
	srv, err := New(Config{DB: ro, Dir: dir, Bind: "127.0.0.1", Port: 0, ReadOnly: true, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, srv)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "FIFO") {
		t.Fatalf("readonly schema = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main/q", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "FIFO") {
		t.Fatalf("readonly fifo table = %d", rec.Code)
	}
}

func TestLogTablePage(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG TABLE demo_log (id BIGINT, level VARCHAR(8), message VARCHAR(64))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO demo_log (id, level, message) VALUES (1, 'info', 'hello')", nil); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{DB: db, Dir: dir, Bind: "127.0.0.1", Port: 0, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, srv)
	for _, path := range []string{"/db/main", "/db/main/demo_log"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d: %s", path, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "demo_log") {
			t.Fatalf("%s missing LOG table", path)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main/demo_log", nil))
	if !strings.Contains(rec.Body.String(), "hello") {
		t.Fatalf("LOG page missing row: %s", rec.Body.String())
	}
}

func TestSchemaPageListsDefaultAndOtherSpaces(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE NEMO SPACE ns PAGE 4096", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE c (id INTEGER) IN NEMO SPACE ns", nil); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{DB: db, Dir: dir, Bind: "127.0.0.1", Port: 0, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	testHandler(t, srv).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("schema page = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"空间", "ns", "其它"} {
		if !strings.Contains(body, want) {
			t.Fatalf("schema page missing %q", want)
		}
	}
}

func TestTablePageShowsColumnDetails(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE cols (id BIGINT PRIMARY KEY AUTOINCREMENT, code VARCHAR(16) UNIQUE NOT NULL DEFAULT 'x', n INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{DB: db, Dir: dir, Bind: "127.0.0.1", Port: 0, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	testHandler(t, srv).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main/cols", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("table page = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"VARCHAR(16)", "长度", "默认", "自增", "唯一", "x"} {
		if !strings.Contains(body, want) {
			t.Fatalf("table page missing %q", want)
		}
	}
}

func TestKVTablePages(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE KV TABLE kv (v TEXT, n INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO kv (__key, v, n) VALUES ('k','x',1)", nil); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{DB: db, Dir: dir, Bind: "127.0.0.1", Port: 0, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, srv)
	for _, path := range []string{"/db/main", "/db/main/kv", "/spaces"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	body := func() string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/db/main/kv", nil))
		return rec.Body.String()
	}()
	if !strings.Contains(body, "__key") || !strings.Contains(body, "x") {
		t.Fatalf("kv table page = %s", body)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/query", strings.NewReader(`{"sql":"SELECT __key, v FROM kv","schema":"main"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"x"`) {
		t.Fatalf("kv query = %d: %s", rec.Code, rec.Body.String())
	}
}
