// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestRecoveryAutoCheckpoint: after recovering a database with WAL content,
// Open must publish a fresh checkpoint so a subsequent clean reopen needs no
// redo and the master record advances.
func TestRecoveryAutoCheckpoint(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	ctx := context.Background()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for _, sql := range []string{
		"CREATE TABLE t (id INTEGER)",
		"INSERT INTO t VALUES (1)",
		"INSERT INTO t VALUES (2)",
	} {
		if _, err := db.exec(ctx, sql, nil, nil); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	// Inject a dirty state: a committed-but-not-checkpointed write followed by
	// a crash (close handles without Checkpoint).
	if _, err := db.exec(ctx, "INSERT INTO t VALUES (3)", nil, nil); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if err := db.wal.close(); err != nil {
		t.Fatal(err)
	}
	if err := db.pf.close(); err != nil {
		t.Fatal(err)
	}

	// Remove master so we can prove recovery recreates/advances it.
	masterPath := filepath.Join(dir, "master.nm")
	_ = os.Remove(masterPath)

	recovered, err := Open(dir)
	if err != nil {
		t.Fatalf("recover open: %v", err)
	}
	// Auto-checkpoint should have published a master record.
	recovered.mu.RLock()
	ckptLSN := recovered.pf.header.CheckpointLSN
	recovered.mu.RUnlock()
	if ckptLSN == 0 {
		t.Fatal("auto-checkpoint did not advance CheckpointLSN")
	}
	if _, err := os.Stat(masterPath); err != nil {
		t.Fatalf("auto-checkpoint did not publish master.nm: %v", err)
	}
	rs, err := recovered.query(ctx, "SELECT id FROM t ORDER BY id", nil, nil)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(rs.Rows) != 3 {
		t.Fatalf("rows=%d, want 3 (committed rows must survive checkpoint)", len(rs.Rows))
	}
	if err := recovered.Close(); err != nil {
		t.Fatal(err)
	}

	// A second clean reopen must still see the same committed data.
	again, err := Open(dir)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer func() { _ = again.Close() }()
	rs2, err := again.query(ctx, "SELECT id FROM t ORDER BY id", nil, nil)
	if err != nil {
		t.Fatalf("query2: %v", err)
	}
	if len(rs2.Rows) != 3 {
		t.Fatalf("rows after reopen=%d, want 3", len(rs2.Rows))
	}
}

// TestLoserWriteRolledBackBeforeCheckpoint: a transaction whose pages were
// flushed but whose commit record never reached the WAL must be rolled back by
// recovery, and the auto-checkpoint must not resurrect it.
func TestLoserWriteRolledBackBeforeCheckpoint(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	ctx := context.Background()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for _, sql := range []string{
		"CREATE TABLE t (id INTEGER)",
		"INSERT INTO t VALUES (1)",
	} {
		if _, err := db.exec(ctx, sql, nil, nil); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	// Simulate a transaction that wrote pages and WAL PageWrite records but
	// crashed before appending TxnCommit: use the internal tx plumbing.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO t VALUES (99)", nil); err != nil {
		t.Fatal(err)
	}
	// Publish the private view and flush pages, but do NOT append TxnCommit.
	tx.mu.Lock()
	views := tx.views
	tx.views = nil
	tx.done = true
	tx.mu.Unlock()
	if err := db.applyViews(views); err != nil {
		t.Fatal(err)
	}
	if err := db.flushInTxn(tx.id); err != nil {
		t.Fatal(err)
	}
	// Drop the transaction without commit/abort: emulate process death.
	if err := db.wal.close(); err != nil {
		t.Fatal(err)
	}
	if err := db.pf.close(); err != nil {
		t.Fatal(err)
	}

	recovered, err := Open(dir)
	if err != nil {
		t.Fatalf("recover open: %v", err)
	}
	defer func() { _ = recovered.Close() }()
	rs, err := recovered.query(ctx, "SELECT id FROM t ORDER BY id", nil, nil)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "1" {
		t.Fatalf("loser row survived recovery: %+v", rs.Rows)
	}
}
