// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFormatSpaceRebuildsFile(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE NEMO SPACE fmt PAGE 4096",
		"CREATE TABLE ft (id INTEGER PRIMARY KEY) IN NEMO SPACE fmt",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.Exec(ctx, "FORMAT NEMO SPACE fmt AS JSON PAGE 2048", nil); err == nil {
		t.Fatal("FORMAT of a non-empty space succeeded")
	}
	if _, err := db.Exec(ctx, "DROP TABLE ft", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "FORMAT NEMO SPACE fmt AS JSON PAGE 2048", nil); err != nil {
		t.Fatalf("FORMAT empty space: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "fmt.nm")); !os.IsNotExist(err) {
		t.Fatalf("old .nm file survived format: %v", err)
	}
	if st, err := os.Stat(filepath.Join(dir, "fmt.jb")); err != nil || st.Size() == 0 {
		t.Fatalf("new .jb file missing: %v", err)
	}
	if _, err := db.Exec(ctx, "CREATE JSON TABLE jt PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } IN JSON SPACE fmt", nil); err != nil {
		t.Fatalf("create json table in formatted space: %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO jt (id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if got := countRows(t, db2, "SELECT id FROM jt"); got != 1 {
		t.Fatalf("rows after reopen = %d", got)
	}
}

func TestFormatSpaceRejectsDefault(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, q := range []string{
		"CREATE NEMO SPACE defspace PAGE 4096",
		"CREATE SCHEMA ds INTO NEMO SPACE defspace",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.Exec(ctx, "FORMAT NEMO SPACE defspace AS NEMO PAGE 4096", nil); err == nil {
		t.Fatal("FORMAT of a schema default space succeeded")
	}
}

func TestCustomSpaceWritesWALImages(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, q := range []string{
		"CREATE NEMO SPACE wallog PAGE 4096",
		"CREATE TABLE wt (id INTEGER PRIMARY KEY) IN NEMO SPACE wallog",
		"INSERT INTO wt (id) VALUES (1), (2)",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	sp, ok := db.Spaces().Get("nemo", "wallog")
	if !ok {
		t.Fatal("space missing")
	}
	records, _, _, err := readWALRecordsFor(db.wal.dir, walPrefixNemo)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range records {
		if r.Type != walTypePageWrite {
			continue
		}
		img, err := parsePageImage(r)
		if err != nil {
			t.Fatal(err)
		}
		if img.SpaceID == sp.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("no page image tagged with custom space id %d", sp.ID)
	}
}

func TestAlterSpaceRejectsNonEmpty(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, q := range []string{
		"CREATE NEMO SPACE altpage PAGE 4096",
		"CREATE TABLE apt (id INTEGER PRIMARY KEY) IN NEMO SPACE altpage",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.Exec(ctx, "ALTER NEMO SPACE altpage PAGE 8192", nil); err == nil {
		t.Fatal("ALTER PAGE on a non-empty space succeeded")
	}
	if _, err := db.Exec(ctx, "DROP TABLE apt", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "ALTER NEMO SPACE altpage PAGE 8192", nil); err != nil {
		t.Fatalf("ALTER PAGE on empty space: %v", err)
	}
}
