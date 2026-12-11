// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"path/filepath"
	"testing"
)

func indexDB(t *testing.T, dir string) *DB {
	t.Helper()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, sql := range []string{
		"CREATE TABLE ix (id INTEGER PRIMARY KEY, email VARCHAR(1024) UNIQUE, score INTEGER)",
		"INSERT INTO ix VALUES (1, 'a@x', 10)",
		"INSERT INTO ix VALUES (2, 'b@x', 20)",
		"INSERT INTO ix VALUES (3, NULL, 30)",
	} {
		if _, err := db.Exec(context.Background(), sql, nil); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	return db
}

func indexExec(t *testing.T, db *DB, sql string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), sql, nil); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func indexQuery(t *testing.T, db *DB, sql string) ResultSet {
	t.Helper()
	rs, err := db.Query(context.Background(), sql, nil)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return rs
}

func indexMustFail(t *testing.T, db *DB, sql string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), sql, nil); err == nil {
		t.Fatalf("statement unexpectedly succeeded: %s", sql)
	}
}

func TestIndexEqualityLookup(t *testing.T) {
	db := indexDB(t, filepath.Join(t.TempDir(), "db"))
	indexExec(t, db, "CREATE INDEX ix_score ON ix(score)")
	rs := indexQuery(t, db, "SELECT id FROM ix WHERE score = 20")
	assertStrings(t, windowColumn(t, rs, 0), []string{"2"})
	rs = indexQuery(t, db, "SELECT id FROM ix WHERE email = 'a@x'")
	assertStrings(t, windowColumn(t, rs, 0), []string{"1"})

	// White-box check: the equality predicate was recognised as an index probe.
	probe, probeTable := db.indexCandidates(&xselect{
		From:  []xtable{{Name: "ix"}},
		Where: &binaryExpr{Op: "=", L: &colExpr{Name: "score"}, R: &litExpr{V: IntValue(20)}},
	}, nil, nil, &evalEnv{db: db})
	if probeTable != "ix" {
		t.Fatalf("probe table = %q", probeTable)
	}
	if probe == nil || len(probe) != 1 {
		t.Fatalf("index candidates = %v, want exactly one row", probe)
	}
}

func TestUniqueConstraintsOnInsertAndUpdate(t *testing.T) {
	db := indexDB(t, filepath.Join(t.TempDir(), "db"))
	indexMustFail(t, db, "INSERT INTO ix VALUES (4, 'a@x', 40)")
	indexMustFail(t, db, "INSERT INTO ix VALUES (2, 'z@x', 40)")
	indexMustFail(t, db, "UPDATE ix SET email = 'b@x' WHERE id = 1")
	indexMustFail(t, db, "UPDATE ix SET id = 2 WHERE id = 1")
	indexExec(t, db, "INSERT INTO ix VALUES (4, NULL, 40)")
	indexExec(t, db, "INSERT INTO ix VALUES (5, NULL, 50)")
	rs := indexQuery(t, db, "SELECT id FROM ix WHERE score >= 40 ORDER BY id")
	assertStrings(t, windowColumn(t, rs, 0), []string{"4", "5"})
}

func TestUniqueIndexCreationAndPersistence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db := indexDB(t, dir)
	indexExec(t, db, "CREATE UNIQUE INDEX ix_score_uq ON ix(score)")
	indexMustFail(t, db, "CREATE UNIQUE INDEX ix_score_uq ON ix(score)")
	indexExec(t, db, "CREATE TABLE dup (v INTEGER)")
	indexExec(t, db, "INSERT INTO dup VALUES (1)")
	indexExec(t, db, "INSERT INTO dup VALUES (1)")
	indexMustFail(t, db, "CREATE UNIQUE INDEX dup_uq ON dup(v)")
	indexMustFail(t, db, "INSERT INTO ix VALUES (9, 'c@x', 20)")
	rs := indexQuery(t, db, "SELECT id FROM ix WHERE score = 30")
	assertStrings(t, windowColumn(t, rs, 0), []string{"3"})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	rs = indexQuery(t, reopened, "SELECT id FROM ix WHERE score = 30")
	assertStrings(t, windowColumn(t, rs, 0), []string{"3"})
	indexMustFail(t, reopened, "INSERT INTO ix VALUES (9, 'c@x', 20)")
}

func TestUniqueUpdateRollback(t *testing.T) {
	db := indexDB(t, filepath.Join(t.TempDir(), "db"))
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), "UPDATE ix SET email = 'b@x' WHERE id = 1", nil); err == nil {
		t.Fatal("duplicate UPDATE unexpectedly succeeded")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	rs := indexQuery(t, db, "SELECT email FROM ix WHERE id = 1")
	assertStrings(t, windowColumn(t, rs, 0), []string{"a@x"})
}

func TestIndexCacheMaintainedAcrossCommits(t *testing.T) {
	db := indexDB(t, filepath.Join(t.TempDir(), "db"))
	indexExec(t, db, "CREATE INDEX ix_score ON ix(score)")
	indexExec(t, db, "INSERT INTO ix (id, score, email) VALUES (10, 100, 'z@x')")
	// Warm the cache once, then keep committing: the cache must stay valid
	// without an O(N) rebuild, including after update/delete.
	if rs := indexQuery(t, db, "SELECT id FROM ix WHERE score = 100"); len(rs.Rows) != 1 {
		t.Fatalf("warm lookup rows = %v", rs.Rows)
	}
	indexExec(t, db, "INSERT INTO ix (id, score, email) VALUES (11, 200, 'y@x')")
	if rs := indexQuery(t, db, "SELECT id FROM ix WHERE score = 200"); len(rs.Rows) != 1 {
		t.Fatalf("inserted lookup rows = %v", rs.Rows)
	}
	indexExec(t, db, "UPDATE ix SET score = 201 WHERE id = 11")
	if rs := indexQuery(t, db, "SELECT id FROM ix WHERE score = 200"); len(rs.Rows) != 0 {
		t.Fatalf("stale index key returned %v", rs.Rows)
	}
	if rs := indexQuery(t, db, "SELECT id FROM ix WHERE score = 201"); len(rs.Rows) != 1 {
		t.Fatalf("updated lookup rows = %v", rs.Rows)
	}
	indexExec(t, db, "DELETE FROM ix WHERE id = 10")
	if rs := indexQuery(t, db, "SELECT id FROM ix WHERE score = 100"); len(rs.Rows) != 0 {
		t.Fatalf("deleted row still indexed: %v", rs.Rows)
	}
}

func TestEngineFileProbeCache(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	// A NEMO query caches "no json/fifo/log file"; creating those engines
	// afterwards must invalidate/mark the probe.
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INTEGER, v INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (1, 2)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE JSON TABLE j PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY }", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO j (id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE FIFO TABLE q (id INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE LOG TABLE lg (id BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO lg (id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT count(*) FROM lg", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("log query = %v (err %v)", rs.Rows, err)
	}
}
