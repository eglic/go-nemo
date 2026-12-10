// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestNoJSONSidecars(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE p (id INTEGER PRIMARY KEY, v VARCHAR(1024) UNIQUE, n INTEGER CHECK (n > 0))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE INDEX idx_p_v ON p(v)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO p (id, v, n) VALUES (1, 'a', 2)", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			if e.Name() != "wal" {
				t.Fatalf("unexpected directory %q", e.Name())
			}
			continue
		}
		switch filepath.Ext(e.Name()) {
		case ".json":
			t.Fatalf("sidecar %q should be merged into main.nm", e.Name())
		}
	}
}
