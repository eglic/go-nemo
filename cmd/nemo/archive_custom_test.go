// SPDX-License-Identifier: MIT

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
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

func TestArchiveNemoCustomSpaceRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "db")
	if code := runCLIInput(ctx, []string{dbArg, "--create"}, ""); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	sql := `CREATE NEMO SPACE ts2 PAGE 4096;
CREATE TABLE ts_t (id INTEGER PRIMARY KEY, v VARCHAR(40)) IN NEMO SPACE ts2;
INSERT INTO ts_t (id, v) VALUES (1, 'a'), (2, 'b');`
	if code := runCLI(ctx, []string{"-c", sql, dbArg}); code != exitOK {
		t.Fatalf("seed = %d", code)
	}
	// A file that merely shares an engine extension must not be archived.
	if err := os.WriteFile(filepath.Join(dbArg, "stray.nm"), []byte("not a space"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "out.nmz")
	if code := runCLI(ctx, []string{"archive", dbArg, "-o", archive}); code != exitOK {
		t.Fatalf("archive = %d", code)
	}
	zr, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	_ = zr.Close()
	if !names["ts2.nm"] {
		t.Fatalf("custom space file missing from archive: %v", names)
	}
	if names["stray.nm"] {
		t.Fatalf("unregistered stray.nm was archived: %v", names)
	}

	target := filepath.Join(dir, "restored")
	if code := runCLI(ctx, []string{"extract", archive, "-o", target}); code != exitOK {
		t.Fatalf("extract = %d", code)
	}
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "SELECT id, v FROM ts_t ORDER BY id", target}, &out); code != exitOK {
		t.Fatalf("query restored = %d", code)
	}
	if !strings.Contains(out.String(), "a") || !strings.Contains(out.String(), "b") {
		t.Fatalf("restored rows missing: %s", out.String())
	}
}
