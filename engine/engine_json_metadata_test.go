// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestJSONEngineMetadata checks the lazy JSON engine wiring: metadata.tables
// lists JSON collections as engine=json, reopening rediscovers them, and a
// database that never used the engine does not create json.nm.
func TestJSONEngineMetadata(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 纯 NEMO 数据库：查询元数据不应创建 json.nm
	if _, err := db.Query(ctx, "SELECT table_name FROM metadata.tables", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "json.nm")); !os.IsNotExist(err) {
		t.Fatalf("metadata query created json.nm (err=%v)", err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE nemo_t (id INTEGER PRIMARY KEY)", nil); err != nil {
		t.Fatal(err)
	}
	eng, err := db.JSONEngine()
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.CreateCollection("audit", []byte(`{"k":1}`)); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT table_schema, table_name, engine FROM metadata.tables WHERE engine = 'json'", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].S != "main" || rs.Rows[0][1].S != "audit" || rs.Rows[0][2].S != "json" {
		t.Fatalf("json collections = %v", rs.Rows)
	}
	// NEMO 表仍在，engine 列区分两者
	rs, err = db.Query(ctx, "SELECT table_name, engine FROM metadata.tables WHERE table_name IN ('nemo_t','audit') ORDER BY table_name", nil)
	if err != nil || len(rs.Rows) != 2 || rs.Rows[0][1].S != "json" || rs.Rows[1][1].S != "nemo" {
		t.Fatalf("engine split = %v (err %v)", rs.Rows, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// 关闭后没有 J 段遗留在 wal/
	if segs, _ := filepath.Glob(filepath.Join(dir, "wal", "J*.wal")); len(segs) != 0 {
		t.Fatalf("J segments left after close: %v", segs)
	}

	// 重开：懒加载后仍能发现集合
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err = db.Query(ctx, "SELECT table_name FROM metadata.tables WHERE engine = 'json'", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].S != "audit" {
		t.Fatalf("json collections after reopen = %v (err %v)", rs.Rows, err)
	}
	eng, err = db.JSONEngine()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.GetDocument("audit", 1); err == nil {
		t.Fatal("unexpected document")
	}
}
