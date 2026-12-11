// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

func TestSingleColumnPrimaryKeyIndex(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE pk (id INTEGER PRIMARY KEY, v INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	name := hiddenUniqueIndexName("pk", "id")
	d := db
	d.mu.RLock()
	idx := d.indexes[name]
	d.mu.RUnlock()
	if idx == nil || !idx.Unique || idx.Column != "id" {
		t.Fatalf("pk index = %+v", idx)
	}
	for i := 0; i < 300; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO pk (id, v) VALUES (?, ?)", []any{int64(i), int64(i * 2)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, "INSERT INTO pk (id, v) VALUES (1, 9)", nil); err == nil {
		t.Fatal("duplicate primary key accepted")
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	d.mu.RLock()
	root := d.indexes[name].RootPage
	d.mu.RUnlock()
	if !validPageID(root) {
		t.Fatalf("pk index root not published after checkpoint: %d", root)
	}
	rs, err := db.Query(ctx, "SELECT v FROM pk WHERE id = 150", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 300 {
		t.Fatalf("pk lookup = %+v (err %v)", rs.Rows, err)
	}
}

func TestCompositePrimaryKeyIndex(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE cpk (a INTEGER, b INTEGER, v INTEGER, PRIMARY KEY (a, b))", nil); err != nil {
		t.Fatal(err)
	}
	db.mu.RLock()
	var idx *IndexMeta
	for _, candidate := range db.indexes {
		if candidate.Table == "cpk" {
			idx = candidate
		}
	}
	db.mu.RUnlock()
	if idx == nil || !sameColumns(idx.columns(), []string{"a", "b"}) {
		t.Fatalf("composite pk index = %+v", idx)
	}
	for i := 0; i < 200; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO cpk VALUES (?, ?, ?)", []any{int64(i), int64(i % 10), int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, "INSERT INTO cpk VALUES (1, 1, 9)", nil); err == nil {
		t.Fatal("duplicate composite primary key accepted")
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	check := func(a, b, want int64) {
		t.Helper()
		rs, err := db.Query(ctx, "SELECT v FROM cpk WHERE a = ? AND b = ?", []any{a, b})
		if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != want {
			t.Fatalf("lookup (%d,%d) = %+v (err %v)", a, b, rs.Rows, err)
		}
	}
	check(1, 1, 1)
	check(150, 0, 150)
	// Cache-maintained updates/deletes must move/remove the composite key.
	if _, err := db.Exec(ctx, "UPDATE cpk SET b = 99 WHERE a = 1 AND b = 1", nil); err != nil {
		t.Fatal(err)
	}
	if rs, err := db.Query(ctx, "SELECT v FROM cpk WHERE a = 1 AND b = 1", nil); err != nil || len(rs.Rows) != 0 {
		t.Fatalf("stale composite key rows = %v (err %v)", rs.Rows, err)
	}
	check(1, 99, 1)
	if _, err := db.Exec(ctx, "DELETE FROM cpk WHERE a = 150 AND b = 0", nil); err != nil {
		t.Fatal(err)
	}
	if rs, err := db.Query(ctx, "SELECT v FROM cpk WHERE a = 150 AND b = 0", nil); err != nil || len(rs.Rows) != 0 {
		t.Fatalf("deleted composite key rows = %v (err %v)", rs.Rows, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check(1, 99, 1)
}

func TestJSONPrototypeKeyAutoUniqueIndex(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE JSON TABLE jk PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY, v: BIGINT }", nil); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO jk (id, v) VALUES (1, 10)",
		"INSERT INTO jk (id, v) VALUES (2, 20)",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.Exec(ctx, "INSERT INTO jk (id, v) VALUES (1, 30)", nil); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("duplicate JSON key error = %v", err)
	}
	rs, err := db.Query(ctx, "SELECT v FROM jk WHERE id = 2", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 20 {
		t.Fatalf("json key lookup = %+v (err %v)", rs.Rows, err)
	}
	// The auto index is hidden from dumps.
	for _, idx := range db.jsonCollectionsIfAny()[0].Indexes {
		if strings.HasPrefix(idx.Name, hiddenJSONKeyIndexPrefix) {
			return
		}
	}
	t.Fatal("JSON prototype key index missing")
}
