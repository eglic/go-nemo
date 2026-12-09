// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func rangeIndexDB(t *testing.T, indexed bool) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(context.Background(), "CREATE TABLE r (id INTEGER, score INTEGER, name VARCHAR(1024))", nil); err != nil {
		t.Fatal(err)
	}
	rows := []string{
		"INSERT INTO r VALUES (1, 10, 'alpha')",
		"INSERT INTO r VALUES (2, 20, 'bravo')",
		"INSERT INTO r VALUES (3, 30, 'charlie')",
		"INSERT INTO r VALUES (4, 40, 'delta')",
		"INSERT INTO r VALUES (5, NULL, NULL)",
	}
	for _, sql := range rows {
		if _, err := db.Exec(context.Background(), sql, nil); err != nil {
			t.Fatal(err)
		}
	}
	if indexed {
		for _, sql := range []string{"CREATE INDEX r_score ON r(score)", "CREATE INDEX r_name ON r(name)"} {
			if _, err := db.Exec(context.Background(), sql, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	return db
}

func rangeIDs(t *testing.T, rs ResultSet) []string {
	t.Helper()
	out := make([]string, 0, len(rs.Rows))
	for _, r := range rs.Rows {
		out = append(out, r[0].String())
	}
	return out
}

// TestRangeIndexMatchesFullScan: range predicates using an index must return
// exactly the same rows as the same predicate without an index.
func TestRangeIndexMatchesFullScan(t *testing.T) {
	queries := []string{
		"SELECT id FROM r WHERE score > 20",
		"SELECT id FROM r WHERE score >= 20",
		"SELECT id FROM r WHERE score < 30",
		"SELECT id FROM r WHERE score <= 30",
		"SELECT id FROM r WHERE score BETWEEN 20 AND 40",
		"SELECT id FROM r WHERE 20 < score",
		"SELECT id FROM r WHERE 40 >= score",
		"SELECT id FROM r WHERE name > 'bravo'",
		"SELECT id FROM r WHERE name BETWEEN 'alpha' AND 'charlie'",
	}
	for _, q := range queries {
		idx := rangeIndexDB(t, true)
		plain := rangeIndexDB(t, false)
		got := rangeIDs(t, indexQuery(t, idx, q))
		want := rangeIDs(t, indexQuery(t, plain, q))
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("query %q: indexed=%v fullscan=%v", q, got, want)
		}
		if len(got) == 0 {
			t.Errorf("query %q returned no rows (index probe may be over-filtering)", q)
		}
	}
}

// TestRangeIndexProbeRecognised: confirm the probe actually fires for range
// operators, so the previous test exercises the index path rather than a
// silent full scan.
func TestRangeIndexProbeRecognised(t *testing.T) {
	db := rangeIndexDB(t, true)
	for _, tc := range []struct {
		sql string
		op  string
	}{
		{"SELECT * FROM r WHERE score > 20", ">"},
		{"SELECT * FROM r WHERE score <= 30", "<="},
		{"SELECT * FROM r WHERE score BETWEEN 20 AND 40", "BETWEEN"},
	} {
		st, err := parseX(tc.sql)
		if err != nil {
			t.Fatal(err)
		}
		sel := st.(*xselect)
		p := db.probeIndex(sel, nil, nil, &evalEnv{db: db})
		if p == nil || p.op != tc.op {
			t.Errorf("%q: probe=%+v, want op %q", tc.sql, p, tc.op)
		}
	}
}

// TestRangeIndexEmptyResult: a range matching no rows must be handled (empty
// candidate set) without errors.
func TestRangeIndexEmptyResult(t *testing.T) {
	db := rangeIndexDB(t, true)
	rs := indexQuery(t, db, "SELECT id FROM r WHERE score > 100")
	if len(rs.Rows) != 0 {
		t.Fatalf("score>100 = %v, want empty", rangeIDs(t, rs))
	}
}
