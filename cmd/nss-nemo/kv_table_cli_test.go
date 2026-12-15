package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKVTableCLI(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "db")
	if code := runCLIInput(ctx, []string{"--create", dbArg}, "CREATE KV TABLE kv (v TEXT, n INTEGER)"); code != exitOK {
		t.Fatalf("create kv = %d", code)
	}
	if code := runCLI(ctx, []string{"-c", "INSERT INTO kv (__key, v, n) VALUES ('k','x',1)", dbArg}); code != exitOK {
		t.Fatalf("insert = %d", code)
	}
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "SELECT __key, v, n FROM kv", dbArg}, &out); code != exitOK {
		t.Fatalf("select = %d", code)
	}
	if !strings.Contains(out.String(), "x") {
		t.Fatalf("select output = %q", out.String())
	}
	out.Reset()
	if code := runCLIWith(ctx, []string{"info", dbArg}, &out); code != exitOK {
		t.Fatalf("info = %d", code)
	}
	if !strings.Contains(out.String(), "main.kv:") || !strings.Contains(out.String(), "kv_tables:       1") {
		t.Fatalf("info = %s", out.String())
	}
	out.Reset()
	if code := runCLIWith(ctx, []string{"dump", dbArg, "--ddl"}, &out); code != exitOK {
		t.Fatalf("dump = %d", code)
	}
	if !strings.Contains(out.String(), "CREATE KV TABLE kv") {
		t.Fatalf("dump ddl = %s", out.String())
	}
	out.Reset()
	if code := runCLIWith(ctx, []string{"dump", dbArg, "--data", "--table", "kv"}, &out); code != exitOK {
		t.Fatalf("dump data = %d", code)
	}
	if !strings.Contains(out.String(), "INSERT INTO kv") {
		t.Fatalf("dump data = %s", out.String())
	}
	csvPath := filepath.Join(dir, "kv.csv")
	if err := os.WriteFile(csvPath, []byte("__key,v,n\nk2,y,2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runCLI(ctx, []string{"load", dbArg, "--table", "kv", "--csv", csvPath, "--header"}); code != exitOK {
		t.Fatalf("load kv = %d", code)
	}
	if code := runCLI(ctx, []string{"vacuum", dbArg, "--engine", "kv"}); code != exitOK {
		t.Fatalf("vacuum kv = %d", code)
	}
}
