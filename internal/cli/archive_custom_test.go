// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestArchiveCustomLogSpace(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "db")
	if code := runCLIInput(ctx, []string{dbArg, "--create"}, ""); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	day := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	sql := `CREATE LOG SPACE archive PAGE 8192;
CREATE LOG TABLE lc (id BIGINT);
INSERT INTO lc (id) VALUES (1),(2);
ROTATE LOG TABLE lc BEFORE '` + day + `' IN LOG SPACE archive;`
	if code := runCLI(ctx, []string{"-c", sql, dbArg}); code != exitOK {
		t.Fatalf("seed = %d", code)
	}
	if _, err := os.Stat(filepath.Join(dbArg, "archive.lg")); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "out.nmz")
	if code := runCLI(ctx, []string{"archive", dbArg, "-o", archive}); code != exitOK {
		t.Fatalf("archive = %d", code)
	}
	target := filepath.Join(dir, "restored")
	if code := runCLI(ctx, []string{"extract", archive, "-o", target}); code != exitOK {
		t.Fatalf("extract = %d", code)
	}
	if _, err := os.Stat(filepath.Join(target, "archive.lg")); err != nil {
		t.Fatalf("archive.lg missing after extract: %v", err)
	}
	code := runCLI(ctx, []string{"-c", "SELECT count(*) FROM lc", target})
	if code != exitOK {
		t.Fatalf("restored query = %d", code)
	}
}
