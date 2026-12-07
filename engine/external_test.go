// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func makeRegionSQLite(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "region.db")
	ext, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ext.Exec("CREATE TABLE region_a (id INTEGER PRIMARY KEY, name TEXT, score REAL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := ext.Exec("INSERT INTO region_a VALUES (1, 'north', 1.5), (2, 'south', 2.5)"); err != nil {
		t.Fatal(err)
	}
	if err := ext.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExternalSQLiteSchema(t *testing.T) {
	dir := t.TempDir()
	makeRegionSQLite(t, dir)
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	rs, err := db.Query(ctx, "SELECT id, name, score FROM region.region_a WHERE id = 2", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "2" || rs.Rows[0][1].String() != "south" {
		t.Fatalf("external query = %+v", rs.Rows)
	}
	if _, err := db.Exec(ctx, "INSERT INTO region.region_a VALUES (3, 'x', 0)", nil); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("external insert error = %v, want ErrReadOnly", err)
	}
	if _, err := db.Exec(ctx, "DROP TABLE region.region_a", nil); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("external drop error = %v, want ErrReadOnly", err)
	}
	cat, err := db.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, table := range cat.Tables {
		if table.Name == "region.region_a" && table.External {
			found = true
		}
	}
	if !found {
		t.Fatalf("external table missing from catalog: %+v", cat.Tables)
	}
}

func TestExternalSQLiteRemovedOnReopen(t *testing.T) {
	dir := t.TempDir()
	makeRegionSQLite(t, dir)
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "region.db")); err != nil {
		t.Fatal(err)
	}
	re, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	if _, err := re.Query(context.Background(), "SELECT * FROM region.region_a", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed external table error = %v", err)
	}
}

func TestExternalSQLiteNameRules(t *testing.T) {
	for _, name := range []string{"select.db", "main.db", ".hidden.db", "bad-name.db", "volume.db"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(dir); err == nil {
			t.Fatalf("Open accepted invalid external file %q", name)
		}
	}
}

func TestExternalSQLiteSchemaConflict(t *testing.T) {
	dir := t.TempDir()
	makeRegionSQLite(t, dir)
	db, err := OpenWithOptions(dir, OpenOptions{NoLock: true})
	if err != nil {
		t.Fatal(err)
	}
	// The test DB already has region attached; closing persists only nemo state.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// Create a real region schema in state by reopening without the file.
	if err := os.Remove(filepath.Join(dir, "region.db")); err != nil {
		t.Fatal(err)
	}
	re, err := OpenWithOptions(dir, OpenOptions{NoLock: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := re.Exec(context.Background(), "CREATE SCHEMA region", nil); err != nil {
		t.Fatal(err)
	}
	if err := re.Close(); err != nil {
		t.Fatal(err)
	}
	// Put the external file back; attach must reject the schema collision.
	makeRegionSQLite(t, dir)
	if _, err := OpenWithOptions(dir, OpenOptions{NoLock: true}); err == nil {
		t.Fatal("Open accepted an external schema that conflicts with state")
	}
}

func TestExternalSQLitePushdown(t *testing.T) {
	dir := t.TempDir()
	makeRegionSQLite(t, dir)
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	rs, err := db.Query(ctx, "SELECT id, name FROM region.region_a WHERE id = ? ORDER BY id LIMIT 1", []any{int64(2)})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][1].String() != "south" {
		t.Fatalf("pushdown result = %+v", rs.Rows)
	}
	tbl := db.tables["region.region_a"]
	if tbl == nil || tbl.externalLoaded {
		t.Fatalf("pushdown materialized table: %+v", tbl)
	}
	rs, err = db.Query(ctx, "SELECT name FROM region.region_a WHERE id > 0 ORDER BY id DESC", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 2 || rs.Rows[0][0].String() != "south" {
		t.Fatalf("pushdown order = %+v", rs.Rows)
	}
}
