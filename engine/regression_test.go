// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func mustExec(t *testing.T, db *DB, sql string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), sql, nil); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func mustQuery(t *testing.T, db *DB, sql string) ResultSet {
	t.Helper()
	rs, err := db.Query(context.Background(), sql, nil)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return rs
}

func TestRealCastViewProjectionAndCompositeLiterals(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	mustExec(t, db, "CREATE TABLE products (id INT, title VARCHAR(1024), price REAL, active BOOL)")
	mustExec(t, db, "INSERT INTO products VALUES (1, 'Phone', 800.0, true)")
	mustExec(t, db, "CREATE VIEW live_products AS SELECT id, title, price FROM products WHERE active = true")

	rs := mustQuery(t, db, "SELECT * FROM live_products WHERE price > 50")
	if len(rs.Rows) != 1 || len(rs.Columns) != 3 || len(rs.Rows[0]) != 3 {
		t.Fatalf("view projection mismatch: columns=%v rows=%v", rs.Columns, rs.Rows)
	}
	if rs.Rows[0][2].F != 800 {
		t.Fatalf("REAL value mismatch: %+v", rs.Rows[0][2])
	}

	rs = mustQuery(t, db, `SELECT array_length('[1, 2, 3, 4, 5]'), dict_get('{"x": 100}', 'x')`)
	if len(rs.Rows) != 1 || rs.Rows[0][0].I != 5 || valueNumber(rs.Rows[0][1]) != 100 {
		t.Fatalf("composite literal functions mismatch: %+v", rs.Rows)
	}
}

func TestSetOperationsAndSavepoints(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	mustExec(t, db, "CREATE TABLE a (item VARCHAR(1024))")
	mustExec(t, db, "CREATE TABLE b (item VARCHAR(1024))")
	mustExec(t, db, "INSERT INTO a VALUES ('x')")
	mustExec(t, db, "INSERT INTO b VALUES ('y')")
	if rs := mustQuery(t, db, "SELECT item FROM a UNION ALL SELECT item FROM b"); len(rs.Rows) != 2 {
		t.Fatalf("UNION ALL returned %d rows", len(rs.Rows))
	}

	mustExec(t, db, "CREATE TABLE accounts (id INT PRIMARY KEY, name VARCHAR(1024))")
	mustExec(t, db, "INSERT INTO accounts VALUES (1, 'Alice')")
	mustExec(t, db, "INSERT INTO accounts VALUES (2, 'Bob')")
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.Exec(context.Background(), "INSERT INTO accounts VALUES (3, 'Charlie')", nil); err != nil {
		t.Fatalf("insert Charlie: %v", err)
	}
	if err := tx.Savepoint("sp1"); err != nil {
		t.Fatalf("savepoint: %v", err)
	}
	if _, err := tx.Exec(context.Background(), "INSERT INTO accounts VALUES (4, 'David')", nil); err != nil {
		t.Fatalf("insert David: %v", err)
	}
	if err := tx.RollbackTo("sp1"); err != nil {
		t.Fatalf("rollback to savepoint: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if rs := mustQuery(t, db, "SELECT id FROM accounts"); len(rs.Rows) != 3 {
		t.Fatalf("savepoint rollback left %d rows", len(rs.Rows))
	}
}

func TestUpsertReturning(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	mustExec(t, db, "CREATE TABLE accounts (id INT PRIMARY KEY, email VARCHAR(1024), balance DOUBLE)")
	mustExec(t, db, "INSERT INTO accounts VALUES (10, 'alice@example.com', 500.0)")
	rs := mustQuery(t, db, "INSERT INTO accounts VALUES (10, 'alice@newdomain.com', 750.0) ON CONFLICT (id) DO UPDATE SET balance = EXCLUDED.balance, email = EXCLUDED.email RETURNING id, email, balance")
	if len(rs.Rows) != 1 || len(rs.Rows[0]) != 3 {
		t.Fatalf("upsert returning mismatch: %+v", rs.Rows)
	}
	if rs.Rows[0][0].I != 10 || rs.Rows[0][1].S != "alice@newdomain.com" || rs.Rows[0][2].F != 750 {
		t.Fatalf("upsert values mismatch: %+v", rs.Rows[0])
	}
}

func TestMultiRowInsert(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	mustExec(t, db, "CREATE TABLE m (id INTEGER, name VARCHAR(1024))")
	rs := mustQuery(t, db, "INSERT INTO m VALUES (1, 'a'), (2, 'b'), (3, 'c') RETURNING id, name")
	if len(rs.Rows) != 3 {
		t.Fatalf("multi-row RETURNING returned %d rows, want 3", len(rs.Rows))
	}
	for i, want := range []string{"a", "b", "c"} {
		if rs.Rows[i][0].I != int64(i+1) || rs.Rows[i][1].S != want {
			t.Fatalf("RETURNING row %d = %+v, want %d/%s", i, rs.Rows[i], i+1, want)
		}
	}

	rs = mustQuery(t, db, "SELECT id, name FROM m ORDER BY id")
	if len(rs.Rows) != 3 {
		t.Fatalf("persisted rows = %d, want 3", len(rs.Rows))
	}
	for i, want := range []string{"a", "b", "c"} {
		if rs.Rows[i][1].S != want {
			t.Fatalf("row %d name = %q, want %q", i, rs.Rows[i][1].S, want)
		}
	}
}

func TestLikeAnchoredWildcards(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	mustExec(t, db, "CREATE TABLE names (name VARCHAR(1024))")
	for _, name := range []string{"alpha", "beta", "gamma"} {
		mustExec(t, db, "INSERT INTO names VALUES ('"+name+"')")
	}

	for _, tc := range []struct {
		sql  string
		want string
	}{
		{"SELECT name FROM names WHERE name LIKE 'a%' ORDER BY name", "alpha"},
		{"SELECT name FROM names WHERE name LIKE '%e%' ORDER BY name", "beta"},
		{"SELECT name FROM names WHERE name LIKE 'a_pha'", "alpha"},
	} {
		rs := mustQuery(t, db, tc.sql)
		if len(rs.Rows) != 1 || rs.Rows[0][0].S != tc.want {
			t.Fatalf("%q = %+v, want %q", tc.sql, rs.Rows, tc.want)
		}
	}
}

func TestCorruptWALRejectedOnOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	seg := filepath.Join(dir, "wal", "N00000001.wal")
	if err := os.WriteFile(seg, make([]byte, 64), 0o644); err != nil {
		t.Fatalf("corrupt WAL: %v", err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("corrupt WAL segment was accepted")
	}
}
