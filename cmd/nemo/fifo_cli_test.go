// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestFIFOCLIAndArchive(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "fifo-db")
	dsn := "nss-nemo://" + filepath.ToSlash(dbArg) + "?FifoPageSize=2048"
	if code := runCLIInput(ctx, []string{dsn, "--create"}, `CREATE FIFO TABLE q (id BIGINT, name VARCHAR(20)) DELAY 0;
INSERT INTO q (id,name) VALUES (1,'a'),(2,'b');`); code != exitOK {
		t.Fatalf("create FIFO seed = %d", code)
	}
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "FIFO PEEK q LIMIT 1", dbArg}, &out); code != exitOK {
		t.Fatalf("peek = %d", code)
	}
	if !strings.Contains(out.String(), "a") {
		t.Fatalf("peek output = %s", out.String())
	}
	archive := filepath.Join(dir, "out.nmz")
	if code := runCLI(ctx, []string{"archive", dbArg, "-o", archive}); code != exitOK {
		t.Fatalf("archive = %d", code)
	}
	var info bytes.Buffer
	if code := runCLIWith(ctx, []string{"info", archive}, &info); code != exitOK {
		t.Fatalf("archive info = %d", code)
	}
	if !strings.Contains(info.String(), "main.mq:") {
		t.Fatalf("archive info missing main.mq: %s", info.String())
	}
	target := filepath.Join(dir, "restored")
	if code := runCLI(ctx, []string{"extract", archive, "-o", target}); code != exitOK {
		t.Fatalf("extract = %d", code)
	}
	var popped bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "FIFO POP q LIMIT 1", target}, &popped); code != exitOK {
		t.Fatalf("restored pop = %d", code)
	}
	if !strings.Contains(popped.String(), "a") {
		t.Fatalf("restored pop output = %s", popped.String())
	}
	var vars bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "SELECT @@fifo_page_size", target}, &vars); code != exitOK {
		t.Fatalf("vars = %d", code)
	}
	if !strings.Contains(vars.String(), "2048") {
		t.Fatalf("fifo page size = %s", vars.String())
	}

	// dump --ddl/--data → 新库回灌，FIFO 顺序保持
	ddlPath := filepath.Join(dir, "fifo-ddl.sql")
	dataPath := filepath.Join(dir, "fifo-data.sql")
	if code := runCLI(ctx, []string{"dump", dbArg, "--ddl", "-o", ddlPath}); code != exitOK {
		t.Fatalf("dump ddl = %d", code)
	}
	if code := runCLI(ctx, []string{"dump", dbArg, "--data", "--table", "q", "-o", dataPath}); code != exitOK {
		t.Fatalf("dump data = %d", code)
	}
	restored2 := filepath.Join(dir, "restored2")
	if code := runCLIInput(ctx, []string{"--create", restored2}, ""); code != exitOK {
		t.Fatalf("create restored2 = %d", code)
	}
	if code := runCLI(ctx, []string{"-f", ddlPath, restored2}); code != exitOK {
		t.Fatalf("replay ddl = %d", code)
	}
	if code := runCLI(ctx, []string{"-f", dataPath, restored2}); code != exitOK {
		t.Fatalf("replay data = %d", code)
	}
	var first bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "FIFO POP q LIMIT 1", restored2}, &first); code != exitOK {
		t.Fatalf("replayed pop = %d", code)
	}
	if !strings.Contains(first.String(), "a") {
		t.Fatalf("replayed order = %s", first.String())
	}
}
