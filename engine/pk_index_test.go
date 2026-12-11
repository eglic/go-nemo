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

func TestCompositePrimaryKeyStaysValidationOnly(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(context.Background(), "CREATE TABLE cpk (a INTEGER, b INTEGER, PRIMARY KEY (a, b))", nil); err != nil {
		t.Fatal(err)
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	for name, idx := range db.indexes {
		if idx.Table == "cpk" {
			t.Fatalf("composite pk got index %q", name)
		}
	}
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
