// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogCLI(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "db")
	if code := runCLIInput(ctx, []string{dbArg, "--create"}, ""); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	if code := runCLI(ctx, []string{"-c", `CREATE LOG TABLE main.lg (id BIGINT, level VARCHAR(8));
INSERT INTO main.lg (id,level) VALUES (1,'error'),(2,'info');`, dbArg}); code != exitOK {
		t.Fatalf("seed = %d", code)
	}
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"info", dbArg}, &out); code != exitOK {
		t.Fatalf("info = %d", code)
	}
	if !strings.Contains(out.String(), "main.lg:") || !strings.Contains(out.String(), "log_tables:") {
		t.Fatalf("info = %s", out.String())
	}
	archive := filepath.Join(dir, "out.nmz")
	if code := runCLI(ctx, []string{"archive", dbArg, "-o", archive}); code != exitOK {
		t.Fatalf("archive = %d", code)
	}
	target := filepath.Join(dir, "restored")
	if code := runCLI(ctx, []string{"extract", archive, "-o", target}); code != exitOK {
		t.Fatalf("extract = %d", code)
	}
	out.Reset()
	if code := runCLIWith(ctx, []string{"-c", "SELECT count(*) FROM main.lg", target}, &out); code != exitOK {
		t.Fatalf("restored = %d", code)
	}
	if !strings.Contains(out.String(), "2") {
		t.Fatalf("restored count = %s", out.String())
	}
}
