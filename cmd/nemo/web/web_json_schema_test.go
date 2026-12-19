// SPDX-License-Identifier: MIT

package web_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
	"git.ziima.cn/eglic/nss-nemo/engine"
)

func TestJSONCollectionInNonMainSchema(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, sql := range []string{
		"CREATE SCHEMA ote",
		"ALTER SCHEMA ote ATTACH JSON SPACE main",
		"CREATE JSON TABLE ote.intent PROTOTYPE { intent_id: UUID REQUIRED PRIMARY KEY COMMENT 'Intent ID' } ALLOW EXTRA COMMENT 'Intent 表'",
		"INSERT INTO ote.intent (intent_id) VALUES ('550e8400-e29b-41d4-a716-446655440000')",
	} {
		if _, err := db.Exec(ctx, sql, nil); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	srv, err := web.New(web.Config{DB: db, Dir: dir, Bind: "127.0.0.1", Port: 0, Dev: filepath.Join("..", "..", "..", "web")})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, srv)

	body := get(t, h, "/ui/schemas/ote")
	if !strings.Contains(body, "intent") || !strings.Contains(body, "Intent 表") {
		t.Fatalf("ote schema page missing intent: %s", body)
	}
	body = get(t, h, "/ui/tables/ote.intent")
	if !strings.Contains(body, "ote.intent") || !strings.Contains(body, "Intent ID") {
		t.Fatalf("ote.intent table page = %s", body)
	}
	body = get(t, h, "/ui/data/ote/intent")
	if !strings.Contains(body, "550e8400-e29b-41d4-a716-446655440000") {
		t.Fatalf("ote.intent data page = %s", body)
	}
	body = get(t, h, "/ui/tables")
	if !strings.Contains(body, "ote.intent") {
		t.Fatal("all-tables page missing ote.intent")
	}
	body = get(t, h, "/ui/tables?schema=main")
	if strings.Contains(body, "ote.intent") {
		t.Fatalf("main filter wrongly lists ote.intent: %s", body)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ui/tables/ote.intent?schema=main", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("wrong schema table page = %d, want 404", rec.Code)
	}
}
