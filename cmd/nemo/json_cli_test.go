// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedJSONCLI(t *testing.T, ctx context.Context, dbArg string) {
	t.Helper()
	sql := `CREATE JSON TABLE t PROTOTYPE {
		id: BIGINT REQUIRED PRIMARY KEY,
		name: VARCHAR(16),
		items: OBJECT ARRAY { sku: TEXT }
	} ALLOW EXTRA;
	INSERT INTO t(id, $) VALUES
	 (1, '{"id":1,"name":"a","items":[{"sku":"A"}]}'),
	 (2, '{"id":2,"name":"b"}');
	CREATE INDEX t_name ON t ($.name);`
	if code := runCLIInput(ctx, []string{"--create", dbArg}, sql); code != exitOK {
		t.Fatalf("seed json db = %d", code)
	}
}

// TestJSONDumpAndReload covers --ddl/--data round-trip for JSON collections.
func TestJSONDumpAndReload(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	seedJSONCLI(t, ctx, src)

	var ddl bytes.Buffer
	if code := runCLIWith(ctx, []string{"dump", src, "--ddl"}, &ddl); code != exitOK {
		t.Fatalf("dump ddl = %d", code)
	}
	for _, want := range []string{"CREATE JSON TABLE t PROTOTYPE", "VARCHAR(16)", "OBJECT ARRAY", "ALLOW EXTRA", "CREATE INDEX t_name ON t ($.name)"} {
		if !strings.Contains(ddl.String(), want) {
			t.Fatalf("ddl missing %q:\n%s", want, ddl.String())
		}
	}
	var data bytes.Buffer
	if code := runCLIWith(ctx, []string{"dump", src, "--data", "--table", "t", "--format", "sql"}, &data); code != exitOK {
		t.Fatalf("dump data = %d", code)
	}
	if !strings.Contains(data.String(), "INSERT INTO t ($) VALUES") || strings.Contains(data.String(), "BEGIN;") {
		t.Fatalf("json data dump:\n%s", data.String())
	}
	if !strings.Contains(data.String(), `"items":[{"sku":"A"}]`) {
		t.Fatalf("document missing from dump:\n%s", data.String())
	}

	target := filepath.Join(dir, "restored")
	if code := runCLIInput(ctx, []string{"--create", target}, ""); code != exitOK {
		t.Fatalf("create target = %d", code)
	}
	ddlFile := filepath.Join(dir, "ddl.sql")
	dataFile := filepath.Join(dir, "data.sql")
	if err := os.WriteFile(ddlFile, ddl.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataFile, data.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runCLI(ctx, []string{"-f", ddlFile, target}); code != exitOK {
		t.Fatalf("apply ddl = %d", code)
	}
	if code := runCLI(ctx, []string{"-f", dataFile, target}); code != exitOK {
		t.Fatalf("apply data = %d", code)
	}
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "SELECT id, name, $.items[0].sku FROM t ORDER BY id", target}, &out); code != exitOK {
		t.Fatalf("query restored = %d", code)
	}
	if !strings.Contains(out.String(), "A") || !strings.Contains(out.String(), "b") {
		t.Fatalf("restored rows:\n%s", out.String())
	}
}

// TestJSONArchiveIncludesDocs checks archive/extract keeps main.jb.
func TestJSONArchiveIncludesDocs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	seedJSONCLI(t, ctx, src)
	archive := filepath.Join(dir, "out.nmz")
	if code := runCLI(ctx, []string{"archive", src, "-o", archive}); code != exitOK {
		t.Fatalf("archive = %d", code)
	}
	var info bytes.Buffer
	if code := runCLIWith(ctx, []string{"info", archive}, &info); code != exitOK {
		t.Fatalf("info archive = %d", code)
	}
	if !strings.Contains(info.String(), "main.jb:") {
		t.Fatalf("archive info missing main.jb:\n%s", info.String())
	}
	target := filepath.Join(dir, "restored")
	if code := runCLI(ctx, []string{"extract", archive, "-o", target}); code != exitOK {
		t.Fatalf("extract = %d", code)
	}
	if _, err := os.Stat(filepath.Join(target, "main.jb")); err != nil {
		t.Fatalf("main.jb not extracted: %v", err)
	}
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "SELECT id, name FROM t ORDER BY id", target}, &out); code != exitOK {
		t.Fatalf("query extracted = %d", code)
	}
	if !strings.Contains(out.String(), "a") || !strings.Contains(out.String(), "b") {
		t.Fatalf("extracted rows:\n%s", out.String())
	}
}

// TestInfoAndVacuumSeeJSON checks info counters and vacuum compaction path.
func TestInfoAndVacuumSeeJSON(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "db")
	seedJSONCLI(t, ctx, dbArg)
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"info", dbArg}, &out); code != exitOK {
		t.Fatalf("info db = %d", code)
	}
	for _, want := range []string{"main.jb:", "json_tables:", "1"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("info missing %q:\n%s", want, out.String())
		}
	}
	if code := runCLI(ctx, []string{"vacuum", dbArg}); code != exitOK {
		t.Fatalf("vacuum = %d", code)
	}
}

// TestConnectionStringPageSizes covers nss-nemo://...?NemoPageSize=&JsonPageSize=
// and the read-only @@nemo_page_size / @@json_page_size variables.
func TestConnectionStringPageSizes(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "db")
	dsn := "nss-nemo://" + filepath.ToSlash(dir) + "?NemoPageSize=4096&JsonPageSize=2048"
	if code := runCLIInput(ctx, []string{dsn, "--create"}, ""); code != exitOK {
		t.Fatalf("create with DSN = %d", code)
	}
	if code := runCLI(ctx, []string{"-c", `CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA`, dir}); code != exitOK {
		t.Fatalf("create json table = %d", code)
	}
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "SELECT @@NEMO_PAGE_SIZE AS nemo, @@JSON_PAGE_SIZE AS json", dir}, &out); code != exitOK {
		t.Fatalf("query variables = %d", code)
	}
	for _, want := range []string{"4096", "2048"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("variables missing %q:\n%s", want, out.String())
		}
	}
	if code := runCLI(ctx, []string{"-c", "SELECT 1", "nss-nemo://" + filepath.ToSlash(dir) + "?Unknown=1"}); code == exitOK {
		t.Fatal("unknown connection option accepted")
	}
}
