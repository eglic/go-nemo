// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestJSONTableInCustomSpace(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE JSON SPACE js PAGE 2048",
		"CREATE JSON TABLE jt PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY, v: VARCHAR(20) } IN JSON SPACE js",
		"INSERT INTO jt (id, v) VALUES (1, 'a'), (2, 'b')",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	ref, ok := db.ResolveTable("main", "jt")
	if !ok || ref.Space != "js" {
		t.Fatalf("resolve jt = %+v ok=%v", ref, ok)
	}
	if got := countRows(t, db, "SELECT id FROM jt ORDER BY id"); got != 2 {
		t.Fatalf("rows = %d", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "js.jb")); err != nil {
		t.Fatalf("custom JSON file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "main.jb")); !os.IsNotExist(err) {
		t.Fatalf("default json file should stay untouched: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, db2, "SELECT id FROM jt ORDER BY id"); got != 2 {
		t.Fatalf("rows after reopen = %d", got)
	}
	if _, err := db2.Exec(ctx, "DROP TABLE jt", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db2.Exec(ctx, "DROP JSON SPACE js", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "js.jb")); !os.IsNotExist(err) {
		t.Fatalf("space file survived drop: %v", err)
	}
	if err := db2.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestFIFOTableInCustomSpace(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE FIFO SPACE fs PAGE 1024",
		"CREATE FIFO TABLE fq (id BIGINT, name VARCHAR(20)) IN FIFO SPACE fs DELAY 0",
		"INSERT INTO fq (id, name) VALUES (1, 'a'), (2, 'b')",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	ref, ok := db.ResolveTable("main", "fq")
	if !ok || ref.Space != "fs" {
		t.Fatalf("resolve fq = %+v ok=%v", ref, ok)
	}
	if got := countRows(t, db, "SELECT id FROM fq"); got != 2 {
		t.Fatalf("queue rows = %d", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "fs.mq")); err != nil {
		t.Fatalf("custom FIFO file missing: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := db2.Query(ctx, "FIFO POP fq LIMIT 1", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 1 {
		t.Fatalf("pop after reopen = %v (err %v)", rs, err)
	}
	if got := countRows(t, db2, "SELECT id FROM fq"); got != 1 {
		t.Fatalf("queue rows after pop = %d", got)
	}
	if _, err := db2.Exec(ctx, "DROP FIFO TABLE fq", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db2.Exec(ctx, "DROP FIFO SPACE fs", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "fs.mq")); !os.IsNotExist(err) {
		t.Fatalf("space file survived drop: %v", err)
	}
	if err := db2.Close(); err != nil {
		t.Fatal(err)
	}
}
