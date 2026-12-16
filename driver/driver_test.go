// SPDX-License-Identifier: MIT

package nssnemo

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"git.ziima.cn/eglic/nss-nemo/nemo"
)

func TestDatabaseSQLDriver(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "db")
	t.Cleanup(func() { _ = nemo.Shutdown(dsn) })
	db, err := sql.Open("nss-nemo", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if err := db.Ping(); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if _, err := db.Exec("CREATE TABLE t (id INT, name VARCHAR(1024), score DOUBLE, ok BOOL)"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := db.Exec("INSERT INTO t VALUES (?, ?, ?, ?)", 1, "alice", 9.5, true); err != nil {
		t.Fatalf("insert: %v", err)
	}

	var id int64
	var name string
	var score float64
	var ok bool
	if err := db.QueryRow("SELECT id, name, score, ok FROM t WHERE id = ?", 1).Scan(&id, &name, &score, &ok); err != nil {
		t.Fatalf("query row: %v", err)
	}
	if id != 1 || name != "alice" || score != 9.5 || !ok {
		t.Fatalf("unexpected row: id=%d name=%q score=%v ok=%v", id, name, score, ok)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.Exec("INSERT INTO t VALUES (?, ?, ?, ?)", 2, "bob", 1.0, false); err != nil {
		t.Fatalf("tx insert: %v", err)
	}
	if n := countRows(t, db); n != 1 {
		t.Fatalf("uncommitted row visible outside tx: %d", n)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if n := countRows(t, db); n != 1 {
		t.Fatalf("rolled back row visible: %d", n)
	}

	if _, err := db.Exec("INSERT INTO t (name, id) VALUES (?, ?)", "carol", 3); err != nil {
		t.Fatalf("named insert: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := sql.Open("nss-nemo", dsn)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if n := countRows(t, reopened); n != 2 {
		t.Fatalf("persistence mismatch after reopen: %d", n)
	}
}

func TestDriverTypesAndLastInsertID(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "db")
	t.Cleanup(func() { _ = nemo.Shutdown(dsn) })
	db, err := sql.Open("nss-nemo", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE typed (id INTEGER AUTOINCREMENT PRIMARY KEY, amount NUMERIC(10,2), ts TIMESTAMP)"); err != nil {
		t.Fatal(err)
	}
	res, err := db.Exec("INSERT INTO typed (amount, ts) VALUES (?, ?)", "123.45", "2026-01-02 03:04:05")
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil || id != 1 {
		t.Fatalf("LastInsertId = %d, %v; want 1", id, err)
	}
	var amount string
	var ts time.Time
	if err := db.QueryRow("SELECT amount, ts FROM typed WHERE id = 1").Scan(&amount, &ts); err != nil {
		t.Fatal(err)
	}
	if amount != "123.45" {
		t.Fatalf("NUMERIC = %q, want 123.45", amount)
	}
	if ts.Format("2006-01-02 15:04:05") != "2026-01-02 03:04:05" {
		t.Fatalf("TIMESTAMP = %v", ts)
	}
	rows, err := db.Query("SELECT id, amount, ts FROM typed")
	if err != nil {
		t.Fatal(err)
	}
	types, err := rows.ColumnTypes()
	if err != nil {
		t.Fatal(err)
	}
	if len(types) != 3 || types[0].DatabaseTypeName() != "INTEGER" {
		t.Fatalf("column types = %v", types)
	}
	rows.Close()
}

func countRows(t *testing.T, db *sql.DB) int {
	t.Helper()
	rows, err := db.Query("SELECT id FROM t")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return n
}
