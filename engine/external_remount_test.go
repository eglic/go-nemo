// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestRemountExternalSQLite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.db")
	ext, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE TABLE t (id INTEGER, v TEXT)",
		"INSERT INTO t (id, v) VALUES (1, 'a')",
	} {
		if _, err := ext.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := ext.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if got := countRows(t, db, "SELECT id FROM app.t"); got != 1 {
		t.Fatalf("mounted rows = %d", got)
	}
	if _, err := db.Exec(ctx, "INSERT INTO app.t (id, v) VALUES (2, 'b')", nil); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("external insert error = %v", err)
	}

	ext, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO t (id, v) VALUES (2, 'b')",
		"ALTER TABLE t ADD COLUMN n INTEGER DEFAULT 0",
	} {
		if _, err := ext.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := ext.Close(); err != nil {
		t.Fatal(err)
	}

	if err := db.RemountExternal("app"); err != nil {
		t.Fatalf("remount: %v", err)
	}
	if got := countRows(t, db, "SELECT id FROM app.t"); got != 2 {
		t.Fatalf("rows after remount = %d", got)
	}
	if got := countRows(t, db, "SELECT n FROM app.t WHERE n = 0"); got != 2 {
		t.Fatalf("new column rows = %d", got)
	}
	if err := db.RemountExternal("missing"); err == nil {
		t.Fatal("remount of an unmounted schema succeeded")
	}
}
