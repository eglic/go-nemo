// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedReadOnlyJSONDB(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY, name: VARCHAR(16) } ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c(id, $) VALUES (1, '{"id":1,"name":"a"}'), (2, '{"id":2,"name":"b"}')`, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestJSONReadOnlyOpen checks json.nm is readable without write access and
// that writes are rejected.
func TestJSONReadOnlyOpen(t *testing.T) {
	dir := seedReadOnlyJSONDB(t)
	db, err := OpenWithOptions(dir, OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	rs, err := db.Query(ctx, "SELECT id, name FROM c ORDER BY id", nil)
	if err != nil || len(rs.Rows) != 2 || rs.Rows[0][1].S != "a" {
		t.Fatalf("read-only query = %v (err %v)", rs.Rows, err)
	}
	cols, err := db.JSONCollections()
	if err != nil || len(cols) != 1 || cols[0].Name != "c" {
		t.Fatalf("JSONCollections = %v (err %v)", cols, err)
	}
	eng, err := db.JSONEngine()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.GetDocument("c", 1); err != nil {
		t.Fatalf("get in read-only: %v", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c(id) VALUES (3)`, nil); err == nil {
		t.Fatal("write succeeded in read-only mode")
	}
}

// TestJSONReadOnlyRequiresRecovery: a database with pending J WAL cannot be
// opened read-only until a writable open recovers it.
func TestJSONReadOnlyRequiresRecovery(t *testing.T) {
	dir := seedReadOnlyJSONDB(t)
	walDir := filepath.Join(dir, "wal")
	if err := os.MkdirAll(walDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wm, err := newWALManager(walDir, walPrefixJSON)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wm.appendBatched(walTypeTxnBegin, 99, nil); err != nil {
		t.Fatal(err)
	}
	if err := wm.flushPending(); err != nil {
		t.Fatal(err)
	}
	if err := wm.close(); err != nil {
		t.Fatal(err)
	}

	db, err := OpenWithOptions(dir, OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	_, qerr := db.Query(context.Background(), "SELECT id FROM c", nil)
	_ = db.Close()
	if qerr == nil || !strings.Contains(qerr.Error(), "writable") {
		t.Fatalf("read-only with dirty WAL err = %v", qerr)
	}

	// 可写打开一次完成恢复并清理段
	rw, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rw.JSONEngine(); err != nil {
		t.Fatal(err)
	}
	if err := rw.Close(); err != nil {
		t.Fatal(err)
	}

	ro, err := OpenWithOptions(dir, OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	rs, err := ro.Query(context.Background(), "SELECT id FROM c ORDER BY id", nil)
	if err != nil || len(rs.Rows) != 2 {
		t.Fatalf("read-only after recovery = %v (err %v)", rs.Rows, err)
	}
}
