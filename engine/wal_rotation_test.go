// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			target := filepath.Join(dst, rel)
			return os.MkdirAll(target, 0o755)
		}
		// The lock file carries the live process PID; the copy must open fresh.
		if d.Name() == "lock" {
			return nil
		}
		target := filepath.Join(dst, rel)
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
}

func walFiles(t *testing.T, dir string) (int, int64) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "wal"))
	if err != nil {
		t.Fatal(err)
	}
	var count int
	var size int64
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".wal" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		count++
		size += info.Size()
	}
	return count, size
}

func TestCheckpointRotatesInactiveWAL(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INTEGER PRIMARY KEY, v VARCHAR(64))", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO t VALUES (?, ?)", []any{int64(i + 1), "value"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	count, size := walFiles(t, dir)
	if count != 1 || size > 64<<10 {
		t.Fatalf("WAL after checkpoint: %d files / %d bytes, want one empty segment", count, size)
	}
	if got := countRows(t, db, "SELECT id FROM t"); got != 300 {
		t.Fatalf("rows = %d", got)
	}
}

func TestWALReplayAfterCheckpointRotation(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INTEGER PRIMARY KEY, v VARCHAR(64))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (1, 'before')", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	// These rows live only in the rotated WAL until a crash/recovery.
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (2, 'after')", nil); err != nil {
		t.Fatal(err)
	}
	copyDir := t.TempDir()
	copyTree(t, dir, copyDir)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db2, err := Open(copyDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if got := countRows(t, db2, "SELECT id FROM t"); got != 2 {
		t.Fatalf("rows after replay = %d, want 2", got)
	}
	rs, err := db2.Query(ctx, "SELECT v FROM t WHERE id = 2", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].S != "after" {
		t.Fatalf("row 2 = %v (err %v)", rs.Rows, err)
	}
}

// activeNemoWAL returns the newest NEMO WAL segment (checkpoint rotation
// creates a fresh segment and drops the old ones).
func activeNemoWAL(t *testing.T, dir string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "wal", "N*.wal"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("no NEMO WAL segment: %v", err)
	}
	sort.Strings(matches)
	return matches[len(matches)-1]
}
