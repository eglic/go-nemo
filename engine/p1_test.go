// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
)

func p1DB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func p1Exec(t *testing.T, db *DB, sql string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), sql, nil); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func p1Query(t *testing.T, db *DB, sql string) ResultSet {
	t.Helper()
	rs, err := db.Query(context.Background(), sql, nil)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return rs
}

func p1IDs(t *testing.T, rs ResultSet) []int64 {
	t.Helper()
	ids := make([]int64, 0, len(rs.Rows))
	for _, row := range rs.Rows {
		if len(row) == 0 {
			t.Fatalf("row has no columns")
		}
		id, err := strconv.ParseInt(row[0].String(), 10, 64)
		if err != nil {
			t.Fatalf("row value %q is not an id: %v", row[0].String(), err)
		}
		ids = append(ids, id)
	}
	return ids
}

func p1AssertIDs(t *testing.T, got []int64, want ...int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ids = %v, want %v", got, want)
		}
	}
}

func TestP1ArithmeticMinus(t *testing.T) {
	db := p1DB(t)
	p1Exec(t, db, "CREATE TABLE t (id INTEGER)")
	p1Exec(t, db, "INSERT INTO t VALUES (1)")
	rs := p1Query(t, db, "SELECT 5-2 AS v FROM t")
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "3" {
		t.Fatalf("5-2 = %+v, want 3", rs.Rows)
	}
	rs = p1Query(t, db, "SELECT -2 AS v FROM t")
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "-2" {
		t.Fatalf("-2 = %+v, want -2", rs.Rows)
	}
}

func TestP1NotPredicatesAndIsBoolean(t *testing.T) {
	db := p1DB(t)
	p1Exec(t, db, "CREATE TABLE p1 (id INTEGER, name VARCHAR(1024), score DOUBLE, flag BOOL)")
	p1Exec(t, db, "INSERT INTO p1 VALUES (1, 'alpha', 1.5, TRUE)")
	p1Exec(t, db, "INSERT INTO p1 VALUES (2, 'beta', 3.5, FALSE)")
	p1Exec(t, db, "INSERT INTO p1 VALUES (3, NULL, NULL, NULL)")

	p1AssertIDs(t, p1IDs(t, p1Query(t, db, "SELECT id FROM p1 WHERE id NOT IN (1, 3)")), 2)
	p1AssertIDs(t, p1IDs(t, p1Query(t, db, "SELECT id FROM p1 WHERE name NOT LIKE 'a%'")), 2)
	p1AssertIDs(t, p1IDs(t, p1Query(t, db, "SELECT id FROM p1 WHERE score NOT BETWEEN 2 AND 4")), 1)
	p1AssertIDs(t, p1IDs(t, p1Query(t, db, "SELECT id FROM p1 WHERE flag IS TRUE")), 1)
	p1AssertIDs(t, p1IDs(t, p1Query(t, db, "SELECT id FROM p1 WHERE flag IS FALSE")), 2)
	p1AssertIDs(t, p1IDs(t, p1Query(t, db, "SELECT id FROM p1 WHERE flag IS NOT TRUE")), 2, 3)
	p1AssertIDs(t, p1IDs(t, p1Query(t, db, "SELECT id FROM p1 WHERE flag IS NOT FALSE")), 1, 3)
}

func TestP1NullComparison(t *testing.T) {
	db := p1DB(t)
	p1Exec(t, db, "CREATE TABLE p1 (id INTEGER, score DOUBLE)")
	p1Exec(t, db, "INSERT INTO p1 VALUES (1, 1.5)")
	p1Exec(t, db, "INSERT INTO p1 VALUES (2, NULL)")

	rs := p1Query(t, db, "SELECT score = NULL AS v FROM p1")
	if len(rs.Rows) == 0 || !rs.Rows[0][0].IsNull() {
		t.Fatalf("NULL comparison rows = %+v, want NULL", rs.Rows)
	}
	p1AssertIDs(t, p1IDs(t, p1Query(t, db, "SELECT id FROM p1 WHERE score = NULL")))
	p1AssertIDs(t, p1IDs(t, p1Query(t, db, "SELECT id FROM p1 WHERE score IS NULL")), 2)
	p1AssertIDs(t, p1IDs(t, p1Query(t, db, "SELECT id FROM p1 WHERE score IS NOT NULL")), 1)
}

func TestP1OrderByNonProjected(t *testing.T) {
	db := p1DB(t)
	p1Exec(t, db, "CREATE TABLE p1 (id INTEGER, name VARCHAR(1024), score DOUBLE)")
	p1Exec(t, db, "INSERT INTO p1 VALUES (1, 'alpha', 1.5)")
	p1Exec(t, db, "INSERT INTO p1 VALUES (2, 'beta', 3.5)")
	p1Exec(t, db, "INSERT INTO p1 VALUES (3, NULL, NULL)")

	rs := p1Query(t, db, "SELECT name FROM p1 ORDER BY score DESC")
	if len(rs.Rows) < 2 || rs.Rows[0][0].String() != "beta" || rs.Rows[1][0].String() != "alpha" {
		t.Fatalf("ORDER BY score DESC = %+v", rs.Rows)
	}
	rs = p1Query(t, db, "SELECT score * 2 AS doubled FROM p1 ORDER BY doubled DESC")
	if len(rs.Rows) < 2 || rs.Rows[0][0].String() != "7" {
		t.Fatalf("ORDER BY alias = %+v", rs.Rows)
	}
}

func TestP1BigIntPrecision(t *testing.T) {
	db := p1DB(t)
	rs := p1Query(t, db, "SELECT 9007199254740993 + 1 AS v")
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "9007199254740994" {
		t.Fatalf("bigint literal arithmetic = %+v", rs.Rows)
	}

	p1Exec(t, db, "CREATE TABLE big (v BIGINT)")
	p1Exec(t, db, "INSERT INTO big VALUES (9007199254740993)")
	rs = p1Query(t, db, "SELECT v + 1 AS v FROM big")
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "9007199254740994" {
		t.Fatalf("bigint column arithmetic = %+v", rs.Rows)
	}
	if _, err := db.Query(context.Background(), "SELECT 999999999999999999999", nil); err == nil {
		t.Fatal("out-of-range integer literal was accepted")
	}
}

func TestP1NumericArithmetic(t *testing.T) {
	db := p1DB(t)
	p1Exec(t, db, "CREATE TABLE nums (id INTEGER, v NUMERIC)")
	p1Exec(t, db, "INSERT INTO nums VALUES (1, 1.25)")

	rs := p1Query(t, db, "SELECT v AS v FROM nums")
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "1.25" {
		t.Fatalf("numeric value = %+v, want 1.25", rs.Rows)
	}
	rs = p1Query(t, db, "SELECT v + v AS v FROM nums")
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "2.50" {
		t.Fatalf("numeric addition = %+v, want 2.50", rs.Rows)
	}
	rs = p1Query(t, db, "SELECT v * 2 AS v FROM nums")
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "2.50" {
		t.Fatalf("numeric multiplication = %+v, want 2.50", rs.Rows)
	}
	p1AssertIDs(t, p1IDs(t, p1Query(t, db, "SELECT id FROM nums WHERE v = 1.25")), 1)
}
