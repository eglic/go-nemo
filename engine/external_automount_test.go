// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func makeSQLiteDB(t *testing.T, dir, name string) {
	t.Helper()
	path := filepath.Join(dir, name)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE t (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
}

func TestAutoMountSQLiteLimit(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.db", "b.db", "c.db"} {
		makeSQLiteDB(t, dir, name)
	}
	db, err := OpenWithOptions(dir, OpenOptions{AutoMountSQLite: 2, AutoMountSQLiteSet: true, NoLock: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(db.ExternalSpaces()); got != 2 {
		t.Fatalf("mounted = %d, want 2", got)
	}
	rs, err := db.Query(context.Background(), "SELECT @@auto_mount_sqlite", nil)
	if err != nil || rs.Rows[0][0].I != 2 {
		t.Fatalf("global = %+v (err %v)", rs.Rows, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	re, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	if got := len(re.ExternalSpaces()); got != 2 {
		t.Fatalf("reopen mounted = %d, want 2", got)
	}
}

func TestAutoMountSQLiteZero(t *testing.T) {
	dir := t.TempDir()
	// invalid external name would fail if mounting were enabled
	if err := os.WriteFile(filepath.Join(dir, "select.db"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := OpenWithOptions(dir, OpenOptions{AutoMountSQLite: 0, AutoMountSQLiteSet: true, NoLock: true})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := len(db.ExternalSpaces()); got != 0 {
		t.Fatalf("mounted = %d, want 0", got)
	}
}

func TestAutoMountSQLiteConfigZero(t *testing.T) {
	dir := t.TempDir()
	makeSQLiteDB(t, dir, "a.db")
	makeSQLiteDB(t, dir, "b.db")
	if err := os.WriteFile(filepath.Join(dir, "nemo.cnf"), []byte("nemo {\n    auto_mount_sqlite : 0\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := len(db.ExternalSpaces()); got != 0 {
		t.Fatalf("mounted = %d, want 0", got)
	}
	rs, err := db.Query(context.Background(), "SELECT @@auto_mount_sqlite", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 0 {
		t.Fatalf("global = %+v (err %v)", rs.Rows, err)
	}
}
