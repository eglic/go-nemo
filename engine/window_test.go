// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"path/filepath"
	"testing"
)

func windowDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, sql := range []string{
		"CREATE TABLE w (id INTEGER, grp VARCHAR(1024), val INTEGER)",
		"INSERT INTO w VALUES (1, 'a', 10)",
		"INSERT INTO w VALUES (2, 'a', 20)",
		"INSERT INTO w VALUES (3, 'a', 20)",
		"INSERT INTO w VALUES (4, 'b', 5)",
		"INSERT INTO w VALUES (5, 'b', NULL)",
	} {
		if _, err := db.Exec(context.Background(), sql, nil); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	return db
}

func windowQuery(t *testing.T, db *DB, sql string) ResultSet {
	t.Helper()
	rs, err := db.Query(context.Background(), sql, nil)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return rs
}

func windowColumn(t *testing.T, rs ResultSet, col int) []string {
	t.Helper()
	out := make([]string, 0, len(rs.Rows))
	for _, row := range rs.Rows {
		if col >= len(row) {
			t.Fatalf("column %d missing in row %+v", col, row)
		}
		out = append(out, row[col].String())
	}
	return out
}

func assertStrings(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestWindowRankingFunctions(t *testing.T) {
	db := windowDB(t)
	rs := windowQuery(t, db, "SELECT id, ROW_NUMBER() OVER (PARTITION BY grp ORDER BY val DESC NULLS LAST) AS rn, RANK() OVER (PARTITION BY grp ORDER BY val DESC NULLS LAST) AS rk, DENSE_RANK() OVER (PARTITION BY grp ORDER BY val DESC NULLS LAST) AS dr FROM w ORDER BY id")
	assertStrings(t, windowColumn(t, rs, 1), []string{"3", "1", "2", "1", "2"})
	assertStrings(t, windowColumn(t, rs, 2), []string{"3", "1", "1", "1", "2"})
	assertStrings(t, windowColumn(t, rs, 3), []string{"2", "1", "1", "1", "2"})
}

func TestWindowAggregateFrame(t *testing.T) {
	db := windowDB(t)
	rs := windowQuery(t, db, "SELECT id, SUM(val) OVER (PARTITION BY grp ORDER BY id ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS running FROM w ORDER BY id")
	assertStrings(t, windowColumn(t, rs, 1), []string{"10", "30", "50", "5", "5"})
	rs = windowQuery(t, db, "SELECT id, COUNT(*) OVER (PARTITION BY grp) AS n FROM w ORDER BY id")
	assertStrings(t, windowColumn(t, rs, 1), []string{"3", "3", "3", "2", "2"})
}

func TestWindowValueFunctions(t *testing.T) {
	db := windowDB(t)
	rs := windowQuery(t, db, "SELECT id, LAG(val) OVER (PARTITION BY grp ORDER BY id) AS prev, LEAD(val, 1, -1) OVER (PARTITION BY grp ORDER BY id) AS next FROM w ORDER BY id")
	assertStrings(t, windowColumn(t, rs, 1), []string{"NULL", "10", "20", "NULL", "5"})
	assertStrings(t, windowColumn(t, rs, 2), []string{"20", "20", "-1", "NULL", "-1"})
	rs = windowQuery(t, db, "SELECT id, FIRST_VALUE(val) OVER (PARTITION BY grp ORDER BY id) AS first, LAST_VALUE(val) OVER (PARTITION BY grp ORDER BY id ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING) AS last FROM w ORDER BY id")
	assertStrings(t, windowColumn(t, rs, 1), []string{"10", "10", "10", "5", "5"})
	assertStrings(t, windowColumn(t, rs, 2), []string{"20", "20", "20", "NULL", "NULL"})
}

func TestWindowExpressionAndExternalOrder(t *testing.T) {
	db := windowDB(t)
	rs := windowQuery(t, db, "SELECT id, ROW_NUMBER() OVER (ORDER BY val DESC NULLS LAST) + 100 AS n FROM w ORDER BY n DESC")
	assertStrings(t, windowColumn(t, rs, 1), []string{"105", "104", "103", "102", "101"})
}
