// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestWALSegmentsUseEnginePrefix pins the per-engine WAL filename convention:
// NEMO segments are N00000001.wal, and segments belonging to other engines
// (J/K prefixes) are ignored by the NEMO recovery scan.
func TestWALSegmentsUseEnginePrefix(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p0Exec(t, db, "CREATE TABLE w (id INTEGER PRIMARY KEY)")
	p0Exec(t, db, "INSERT INTO w (id) VALUES (1)")
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	walDir := filepath.Join(dir, "wal")
	if _, err := os.Stat(filepath.Join(walDir, "N00000001.wal")); err != nil {
		t.Fatalf("expected N-prefixed segment: %v", err)
	}
	if _, err := os.Stat(filepath.Join(walDir, "00000001.wal")); err == nil {
		t.Fatal("legacy unprefixed segment name still written")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// 其它引擎的段不能被 NEMO 恢复路径读取，也不能让打开失败。
	foreign := filepath.Join(walDir, "J00000002.wal")
	if err := os.WriteFile(foreign, []byte("not a nemo wal"), 0o644); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatalf("open with foreign WAL segment: %v", err)
	}
	defer db.Close()
	rs, err := db.Query(context.Background(), "SELECT count(*) FROM w", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rows[0][0].I != 1 {
		t.Fatalf("count after reopen = %d, want 1", rs.Rows[0][0].I)
	}
}
