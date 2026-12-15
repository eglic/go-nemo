// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestDumpDDLAndDataCoversLogTables(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "src")
	if code := runCLIInput(ctx, []string{dbArg, "--create"}, ""); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	seed := `CREATE LOG TABLE demo_log (id BIGINT, level VARCHAR(8), message VARCHAR(64)) SEGMENT 128;
INSERT INTO demo_log (id, level, message) VALUES (1, 'info', 'hello'), (2, 'error', 'boom');`
	if code := runCLI(ctx, []string{"-c", seed, dbArg}); code != exitOK {
		t.Fatalf("seed = %d", code)
	}
	var ddl bytes.Buffer
	if code := runCLIWith(ctx, []string{"dump", dbArg, "--ddl"}, &ddl); code != exitOK {
		t.Fatalf("dump ddl = %d", code)
	}
	if !strings.Contains(ddl.String(), "CREATE LOG TABLE demo_log") || !strings.Contains(ddl.String(), "SEGMENT 128") {
		t.Fatalf("LOG DDL missing: %s", ddl.String())
	}
	var sql bytes.Buffer
	if code := runCLIWith(ctx, []string{"dump", dbArg, "--data", "--table", "demo_log", "--format", "sql"}, &sql); code != exitOK {
		t.Fatalf("dump data = %d", code)
	}
	if !strings.Contains(sql.String(), "INSERT INTO demo_log") || !strings.Contains(sql.String(), "'hello'") {
		t.Fatalf("LOG data dump missing rows: %s", sql.String())
	}
	var csvOut bytes.Buffer
	if code := runCLIWith(ctx, []string{"dump", dbArg, "--data", "--table", "demo_log", "--format", "csv", "--header"}, &csvOut); code != exitOK {
		t.Fatalf("dump csv = %d", code)
	}
	if !strings.Contains(csvOut.String(), "id,level,message") || !strings.Contains(csvOut.String(), "2,error,boom") {
		t.Fatalf("LOG CSV missing rows: %s", csvOut.String())
	}
}
