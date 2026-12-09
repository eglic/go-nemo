// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func semDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func semExec(t *testing.T, db *DB, sql string) error {
	t.Helper()
	_, err := db.Exec(context.Background(), sql, nil)
	return err
}

func semMustExec(t *testing.T, db *DB, sql string) {
	t.Helper()
	if err := semExec(t, db, sql); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func semScalar(t *testing.T, db *DB, sql string) string {
	t.Helper()
	return p0Scalar(t, db, sql)
}

func semQuery(t *testing.T, db *DB, sql string) ResultSet {
	t.Helper()
	rs, err := db.Query(context.Background(), sql, nil)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return rs
}

func TestEmptyInputAggregates(t *testing.T) {
	db := semDB(t)
	semMustExec(t, db, "CREATE TABLE e (id INTEGER, v INTEGER)")
	for _, tc := range []struct{ sql, want string }{
		{"SELECT COUNT(*) FROM e", "0"},
		{"SELECT COUNT(v) FROM e", "0"},
		{"SELECT SUM(v) FROM e", "NULL"},
		{"SELECT AVG(v) FROM e", "NULL"},
		{"SELECT MIN(v) FROM e", "NULL"},
		{"SELECT MAX(v) FROM e", "NULL"},
		{"SELECT COUNT(*) FROM e WHERE false", "0"},
		{"SELECT COUNT(DISTINCT v) FROM e", "0"},
	} {
		if got := semScalar(t, db, tc.sql); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.sql, got, tc.want)
		}
	}
	semMustExec(t, db, "INSERT INTO e VALUES (1, 10), (2, 10), (3, 20)")
	if got := semScalar(t, db, "SELECT COUNT(*) FROM e"); got != "3" {
		t.Fatalf("COUNT(*) = %q, want 3", got)
	}
	if got := semScalar(t, db, "SELECT COUNT(DISTINCT v) FROM e"); got != "2" {
		t.Fatalf("COUNT(DISTINCT v) = %q, want 2", got)
	}
	if got := semScalar(t, db, "SELECT SUM(DISTINCT v) FROM e"); got != "30" {
		t.Fatalf("SUM(DISTINCT v) = %q, want 30", got)
	}
}

func TestNotNullConstraints(t *testing.T) {
	db := semDB(t)
	semMustExec(t, db, "CREATE TABLE n (id INTEGER PRIMARY KEY, req VARCHAR(1024) NOT NULL, opt VARCHAR(1024))")
	if err := semExec(t, db, "INSERT INTO n (id, opt) VALUES (1, 'x')"); err == nil || !strings.Contains(err.Error(), "NOT NULL") {
		t.Fatalf("missing NOT NULL column: err = %v", err)
	}
	semMustExec(t, db, "INSERT INTO n VALUES (1, 'ok', NULL)")
	if err := semExec(t, db, "UPDATE n SET req = NULL WHERE id = 1"); err == nil || !strings.Contains(err.Error(), "NOT NULL") {
		t.Fatalf("UPDATE to NULL: err = %v", err)
	}
	if got := semScalar(t, db, "SELECT req FROM n WHERE id = 1"); got != "ok" {
		t.Fatalf("row changed after rejected UPDATE: %q", got)
	}
	if got := semScalar(t, db, "SELECT COUNT(*) FROM n WHERE id = 2"); got != "0" {
		t.Fatalf("failed insert left a row behind: %q", got)
	}
}

func TestCheckAndForeignKeyConstraints(t *testing.T) {
	db := semDB(t)
	semMustExec(t, db, "CREATE TABLE parent (id INTEGER PRIMARY KEY)")
	semMustExec(t, db, "INSERT INTO parent VALUES (1)")
	semMustExec(t, db, "CREATE TABLE child (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parent(id), score INTEGER CHECK (score > 0))")
	if err := semExec(t, db, "INSERT INTO child VALUES (1, 1, -5)"); err == nil || !strings.Contains(err.Error(), "CHECK") {
		t.Fatalf("CHECK violation: err = %v", err)
	}
	if err := semExec(t, db, "INSERT INTO child VALUES (1, 99, 5)"); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("FK violation: err = %v", err)
	}
	semMustExec(t, db, "INSERT INTO child VALUES (1, 1, 5)")
	semMustExec(t, db, "INSERT INTO child VALUES (2, NULL, NULL)")
	if err := semExec(t, db, "UPDATE child SET parent_id = 99 WHERE id = 1"); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("FK violation on UPDATE: err = %v", err)
	}
	if got := semScalar(t, db, "SELECT COUNT(*) FROM child"); got != "2" {
		t.Fatalf("child rows = %q, want 2", got)
	}
}

func TestConstraintsSurviveReopen(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	semMustExec(t, db, "CREATE TABLE ck (v INTEGER CHECK (v > 0))")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := semExec(t, reopened, "INSERT INTO ck VALUES (-1)"); err == nil || !strings.Contains(err.Error(), "CHECK") {
		t.Fatalf("CHECK after reopen: err = %v", err)
	}
	semMustExec(t, reopened, "INSERT INTO ck VALUES (3)")
}

func TestILIKE(t *testing.T) {
	db := semDB(t)
	semMustExec(t, db, "CREATE TABLE s (name VARCHAR(1024))")
	semMustExec(t, db, "INSERT INTO s VALUES ('Alpha'), ('beta'), ('GAMMA')")
	if got := semScalar(t, db, "SELECT COUNT(*) FROM s WHERE name ILIKE 'a%'"); got != "1" {
		t.Fatalf("ILIKE count = %q, want 1", got)
	}
	if got := semScalar(t, db, "SELECT COUNT(*) FROM s WHERE name LIKE 'a%'"); got != "0" {
		t.Fatalf("LIKE count = %q, want 0", got)
	}
	if got := semScalar(t, db, "SELECT COUNT(*) FROM s WHERE name NOT ILIKE 'a%'"); got != "2" {
		t.Fatalf("NOT ILIKE count = %q, want 2", got)
	}
}

func TestAlterColumnType(t *testing.T) {
	db := semDB(t)
	semMustExec(t, db, "CREATE TABLE a (v INTEGER)")
	semMustExec(t, db, "INSERT INTO a VALUES (1), (2)")
	semMustExec(t, db, "ALTER TABLE a ALTER COLUMN v TYPE VARCHAR(8)")
	if got := semScalar(t, db, "SELECT v FROM a ORDER BY v LIMIT 1"); got != "1" {
		t.Fatalf("value after ALTER = %q, want 1", got)
	}
	rs := semQuery(t, db, "SELECT v FROM a ORDER BY v")
	if len(rs.Rows) != 2 || rs.Rows[0][0].Kind != TypeVarChar {
		t.Fatalf("value kind after ALTER = %+v, want VARCHAR", rs.Rows)
	}
	semMustExec(t, db, "INSERT INTO a VALUES ('abc')")
	if err := semExec(t, db, "ALTER TABLE a ALTER COLUMN v TYPE INTEGER"); err == nil {
		t.Fatal("ALTER to INTEGER should reject non-numeric text")
	}
	if got := semScalar(t, db, "SELECT COUNT(*) FROM a"); got != "3" {
		t.Fatalf("failed ALTER changed row count: %q", got)
	}
}

func TestExplainStatement(t *testing.T) {
	db := semDB(t)
	semMustExec(t, db, "CREATE TABLE x (id INTEGER, v VARCHAR(1024))")
	rs := semQuery(t, db, "EXPLAIN SELECT id FROM x WHERE id > 1 ORDER BY id")
	if len(rs.Columns) != 1 || rs.Columns[0] != "QUERY PLAN" {
		t.Fatalf("columns = %v", rs.Columns)
	}
	var plan []string
	for _, row := range rs.Rows {
		plan = append(plan, row[0].S)
	}
	joined := strings.Join(plan, ",")
	for _, want := range []string{"SCAN x", "FILTER", "SORT"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("plan %q missing %q", joined, want)
		}
	}
}

func TestCTESelect(t *testing.T) {
	db := semDB(t)
	semMustExec(t, db, "CREATE TABLE t (id INTEGER, v INTEGER)")
	semMustExec(t, db, "INSERT INTO t VALUES (1, 10), (2, 20), (3, 30)")
	if got := semScalar(t, db, "WITH big AS (SELECT id, v FROM t WHERE v > 10) SELECT COUNT(*) FROM big"); got != "2" {
		t.Fatalf("CTE count = %q, want 2", got)
	}
	if got := semScalar(t, db, "WITH a AS (SELECT id FROM t WHERE id < 3), b AS (SELECT id FROM a WHERE id > 1) SELECT id FROM b"); got != "2" {
		t.Fatalf("chained CTE = %q, want 2", got)
	}
	if got := semScalar(t, db, "WITH c(n) AS (SELECT v FROM t WHERE id = 2) SELECT n FROM c"); got != "20" {
		t.Fatalf("CTE column alias = %q, want 20", got)
	}
	if got := semScalar(t, db, "SELECT COUNT(*) FROM t"); got != "3" {
		t.Fatalf("CTE leaked into catalog: %q", got)
	}
}

func TestEmptyWALSegmentIsIgnored(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	walDir := filepath.Join(dir, "wal")
	if err := os.MkdirAll(walDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(walSegmentPath(walDir, 2), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("Open with empty WAL segment: %v", err)
	}
	defer reopened.Close()
}
