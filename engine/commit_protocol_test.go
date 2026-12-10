// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// persistUncommittedForTest writes a private write set to pages and WAL under
// txID without appending a commit record. It reproduces the physical state of
// a process that died between page writes and commit.
func persistUncommittedForTest(db *DB, views map[string]*Table, txID uint64) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	deltas, err := db.computeDeltasLocked(views, 0, false)
	if err != nil {
		return err
	}
	overrides := make(map[string]*Table, len(deltas))
	for name, ds := range deltas {
		if len(ds) > 0 {
			if shared := db.tables[name]; shared != nil {
				overrides[name] = applyDeltasToTable(shared, ds)
			}
		}
	}
	old := db.walTxn
	db.walTxn = txID
	err = db.persistPagesWith(overrides)
	db.walTxn = old
	return err
}

func rawClose(t *testing.T, db *DB) {
	t.Helper()
	if err := db.wal.close(); err != nil {
		t.Fatal(err)
	}
	if err := db.nemo.pf.close(); err != nil {
		t.Fatal(err)
	}
	// Simulate process death: the OS would drop the lock handle.
	if db.lock != nil {
		_ = db.lock.release()
		db.lock = nil
	}
}

func queryIDs(t *testing.T, db *DB) string {
	t.Helper()
	rs, err := db.Query(context.Background(), "SELECT id FROM t ORDER BY id", nil)
	if err != nil {
		t.Fatal(err)
	}
	out := ""
	for _, row := range rs.Rows {
		if out != "" {
			out += ","
		}
		out += fmt.Sprint(row[0].I)
	}
	return out
}

func TestUncommittedOverlayNotPersistedByLaterCommit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{"CREATE TABLE t (id INTEGER)", "INSERT INTO t VALUES (1)"} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO t VALUES (99)", nil); err != nil {
		t.Fatal(err)
	}
	tx.mu.Lock()
	views := tx.views
	tx.views = nil
	tx.done = true
	tx.mu.Unlock()
	if err := persistUncommittedForTest(db, views, tx.id); err != nil {
		t.Fatal(err)
	}
	db.active.remove(tx.id)

	// A later committed transaction must not pull the loser's row into the
	// NST1 state or the page chain it writes.
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (2)", nil); err != nil {
		t.Fatal(err)
	}

	cleanDir := filepath.Join(t.TempDir(), "clean")
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "main.nm"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cleanDir, "main.nm"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	// The registry lives in master.ms; copying only the data file would drop
	// the logical table definitions.
	registry, err := os.ReadFile(filepath.Join(dir, "master.ms"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cleanDir, "master.ms"), registry, 0o644); err != nil {
		t.Fatal(err)
	}
	clean, err := Open(cleanDir)
	if err != nil {
		t.Fatal(err)
	}
	defer clean.Close()
	if got := queryIDs(t, clean); got != "1,2" {
		t.Fatalf("data file rows = %q, want 1,2", got)
	}
	rawClose(t, db)
}

func TestCheckpointRejectsActiveTransaction(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO t VALUES (7)", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Checkpoint(); err == nil {
		t.Fatal("checkpoint with an active transaction must be rejected")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatalf("checkpoint after commit: %v", err)
	}
	if got := queryIDs(t, db); got != "7" {
		t.Fatalf("rows = %q, want 7", got)
	}
}

func TestCloseRejectsActiveTransaction(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO t VALUES (8)", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err == nil {
		t.Fatal("close with an active transaction must be rejected")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close after commit: %v", err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := queryIDs(t, reopened); got != "8" {
		t.Fatalf("rows = %q, want 8", got)
	}
}

func TestTruncateClearsMVCCState(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, q := range []string{
		"CREATE TABLE t (id INTEGER, v VARCHAR(1024))",
		"INSERT INTO t VALUES (1, 'a')",
		"INSERT INTO t VALUES (2, 'b')",
		"TRUNCATE TABLE t",
		"INSERT INTO t VALUES (3, 'c')",
		"UPDATE t SET v = 'd' WHERE id = 3",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	rs, err := db.Query(ctx, "SELECT id, v FROM t", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].I != 3 || rs.Rows[0][1].S != "d" {
		t.Fatalf("rows = %+v, want one updated row", rs.Rows)
	}
	db.mu.RLock()
	tbl := db.tables["t"]
	tbl.mu.RLock()
	chains := len(tbl.versionStore().chains)
	tbl.mu.RUnlock()
	db.mu.RUnlock()
	if chains != 1 {
		t.Fatalf("version chains = %d, want 1", chains)
	}
}

func TestTruncateRejectedWithActiveTransaction(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(ctx, "INSERT INTO t VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "TRUNCATE TABLE t", nil); err == nil {
		t.Fatal("TRUNCATE with an active transaction must be rejected")
	}
}
