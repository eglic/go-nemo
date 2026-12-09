// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"testing"
)

// TestStatementSnapshotAcrossIndexProbe injects a concurrent commit after the
// FROM scan but before the index probe. Both must observe the snapshot taken
// at statement entry: a fresh timestamp in the probe would use row indices
// from a different row layout and return the wrong rows.
func TestStatementSnapshotAcrossIndexProbe(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER PRIMARY KEY, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'a'), (2, 'b'), (3, 'c')")
	p0Exec(t, db, "CREATE INDEX idx_t_id ON t(id)")

	committed := false
	db.readHook = func(name string) {
		if committed {
			return
		}
		committed = true
		// A second connection commits a value change while the first SELECT
		// is still building its FROM rows.
		w := beginTx(t, db)
		txExec(t, w, "UPDATE t SET v='X' WHERE id=1")
		if err := w.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { db.readHook = nil }()

	rs, err := db.Query(context.Background(), "SELECT id, v FROM t WHERE id = 1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rs.Rows))
	}
	if got := fmt.Sprintf("%s|%s", rs.Rows[0][0].String(), rs.Rows[0][1].String()); got != "1|a" {
		t.Fatalf("row = %q, want 1|a (statement snapshot must not see the mid-statement commit)", got)
	}

	// A new statement sees the committed value.
	db.readHook = nil
	if got := p0Scalar(t, db, "SELECT v FROM t WHERE id=1"); got != "X" {
		t.Fatalf("new statement = %q, want X", got)
	}
}

// TestStatementSnapshotAcrossJoin injects a commit between the left and right
// inputs of a JOIN. Both inputs must come from the same snapshot.
func TestStatementSnapshotAcrossJoin(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE a (id INTEGER, v VARCHAR(1024))")
	p0Exec(t, db, "CREATE TABLE b (id INTEGER, w VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO a VALUES (1, 'old')")
	p0Exec(t, db, "INSERT INTO b VALUES (1, 'right')")

	seen := map[string]bool{}
	db.readHook = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		if name == "a" {
			w := beginTx(t, db)
			txExec(t, w, "UPDATE a SET v='new' WHERE id=1")
			txExec(t, w, "UPDATE b SET w='changed' WHERE id=1")
			if err := w.Commit(); err != nil {
				t.Fatal(err)
			}
		}
	}
	defer func() { db.readHook = nil }()

	rs, err := db.Query(context.Background(), "SELECT a.v, b.w FROM a JOIN b ON a.id=b.id", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rs.Rows))
	}
	if got := fmt.Sprintf("%s|%s", rs.Rows[0][0].String(), rs.Rows[0][1].String()); got != "old|right" {
		t.Fatalf("join row = %q, want old|right (both inputs from one snapshot)", got)
	}
}

// TestVersionChainGCAfterDelete verifies deleted rows release their chains.
func TestVersionChainGCAfterDelete(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	for i := 1; i <= 100; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO t VALUES (%d, 'v%d')", i, i))
	}
	db.mu.RLock()
	store := db.tables["t"].versionStore()
	db.mu.RUnlock()
	if n := store.countChains(); n != 100 {
		t.Fatalf("chains after insert = %d, want 100", n)
	}

	p0Exec(t, db, "DELETE FROM t")
	if n := store.countChains(); n != 0 {
		t.Fatalf("chains after delete = %d, want 0", n)
	}
}

// TestVersionChainGCPreservesActiveSnapshot verifies a long reader keeps the
// versions it can still see, and they are collected once the reader ends.
func TestVersionChainGCPreservesActiveSnapshot(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'old')")

	db.mu.RLock()
	store := db.tables["t"].versionStore()
	db.mu.RUnlock()

	reader := beginTx(t, db)
	if got := txScalar(t, reader, "SELECT v FROM t WHERE id=1"); got != "old" {
		t.Fatalf("reader initial = %q, want old", got)
	}

	w := beginTx(t, db)
	txExec(t, w, "DELETE FROM t")
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	// The reader still needs the deleted version: its chain must survive.
	if n := store.countChains(); n != 1 {
		t.Fatalf("chains while reader active = %d, want 1", n)
	}
	if got := txScalar(t, reader, "SELECT v FROM t WHERE id=1"); got != "old" {
		t.Fatalf("reader after delete = %q, want old", got)
	}

	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	// A following commit advances GC past the ended snapshot.
	p0Exec(t, db, "INSERT INTO t VALUES (2, 'after')")
	if n := store.countChains(); n != 1 {
		t.Fatalf("chains after reader ended = %d, want 1 (only the new row)", n)
	}
}
