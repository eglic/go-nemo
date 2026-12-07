// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"path/filepath"
	"testing"
)

func seDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func seQuery(t *testing.T, db *DB, sql string) ResultSet {
	t.Helper()
	rs, err := db.Query(context.Background(), sql, nil)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return rs
}

func seExec(t *testing.T, db *DB, sql string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), sql, nil); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func seScalar(t *testing.T, rs ResultSet) string {
	t.Helper()
	if len(rs.Rows) == 0 || len(rs.Rows[0]) == 0 {
		t.Fatalf("no rows")
	}
	return rs.Rows[0][0].String()
}

// TestDerivedTableNextValOnce: a nextval() in a derived table projection must
// be evaluated exactly once per produced row, not once more by the outer
// projection-column discovery pass.
func TestDerivedTableNextValOnce(t *testing.T) {
	db := seDB(t)
	seExec(t, db, "CREATE SEQUENCE s")
	rs := seQuery(t, db, "SELECT n FROM (SELECT nextval('s') AS n) t")
	t.Logf("derived rows=%+v", rs.Rows)
	if got := seScalar(t, rs); got != "1" {
		t.Fatalf("derived nextval = %q, want 1", got)
	}
	cur := seQuery(t, db, "SELECT currval('s')")
	if got := seScalar(t, cur); got != "1" {
		t.Fatalf("currval after derived = %q, want 1", got)
	}
}

// TestViewNextValOnce: same guarantee through a named view.
func TestViewNextValOnce(t *testing.T) {
	db := seDB(t)
	seExec(t, db, "CREATE SEQUENCE s")
	seExec(t, db, "CREATE VIEW v AS SELECT nextval('s') AS n")
	rs := seQuery(t, db, "SELECT n FROM v")
	t.Logf("view rows=%+v", rs.Rows)
	if got := seScalar(t, rs); got != "1" {
		t.Fatalf("view nextval = %q, want 1", got)
	}
	cur := seQuery(t, db, "SELECT currval('s')")
	if got := seScalar(t, cur); got != "1" {
		t.Fatalf("currval after view = %q, want 1", got)
	}
}

// TestViewStarNextValOnce: SELECT * through a view must also expand without
// re-executing the view definition (which would double-invoke nextval).
func TestViewStarNextValOnce(t *testing.T) {
	db := seDB(t)
	seExec(t, db, "CREATE SEQUENCE s")
	seExec(t, db, "CREATE VIEW v AS SELECT nextval('s') AS n, 'x' AS tag")
	rs := seQuery(t, db, "SELECT * FROM v")
	t.Logf("view star rows=%+v", rs.Rows)
	if len(rs.Rows) != 1 || len(rs.Rows[0]) != 2 || rs.Rows[0][0].String() != "1" {
		t.Fatalf("view star = %+v, want [1, x]", rs.Rows)
	}
	cur := seQuery(t, db, "SELECT currval('s')")
	if got := seScalar(t, cur); got != "1" {
		t.Fatalf("currval after view star = %q, want 1", got)
	}
}

// TestDerivedTableMultiRowNextVal: a derived table producing several rows must
// advance the sequence once per row, not once per row times the number of
// projection passes.
func TestDerivedTableMultiRowNextVal(t *testing.T) {
	db := seDB(t)
	seExec(t, db, "CREATE SEQUENCE s")
	seExec(t, db, "CREATE TABLE base (id INTEGER)")
	seExec(t, db, "INSERT INTO base VALUES (1)")
	seExec(t, db, "INSERT INTO base VALUES (2)")
	seExec(t, db, "INSERT INTO base VALUES (3)")
	rs := seQuery(t, db, "SELECT n FROM (SELECT nextval('s') AS n FROM base) t")
	t.Logf("derived multi rows=%+v", rs.Rows)
	if len(rs.Rows) != 3 {
		t.Fatalf("derived multi row count = %d, want 3", len(rs.Rows))
	}
	for i, r := range rs.Rows {
		want := string(rune('1' + i))
		if r[0].String() != want {
			t.Fatalf("derived multi row %d = %q, want %q", i, r[0].String(), want)
		}
	}
	cur := seQuery(t, db, "SELECT currval('s')")
	if got := seScalar(t, cur); got != "3" {
		t.Fatalf("currval after derived multi = %q, want 3", got)
	}
}
