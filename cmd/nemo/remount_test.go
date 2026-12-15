// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemountCommand(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "db")
	if code := runCLIInput(ctx, []string{dbArg, "--create"}, ""); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	ext, err := sql.Open("sqlite", filepath.Join(dbArg, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"CREATE TABLE t (id INTEGER)", "INSERT INTO t (id) VALUES (1)"} {
		if _, err := ext.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := ext.Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"remount", dbArg}, &out); code != exitOK {
		t.Fatalf("remount all = %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "remounted") {
		t.Fatalf("output = %q", out.String())
	}
	out.Reset()
	if code := runCLIWith(ctx, []string{"remount", dbArg, "app"}, &out); code != exitOK {
		t.Fatalf("remount app = %d: %s", code, out.String())
	}
}
