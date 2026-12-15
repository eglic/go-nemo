// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

func TestCheckCommandCleanAndBroken(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "db")
	if code := runCLIInput(ctx, []string{dbArg, "--create"}, ""); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"check", dbArg}, &out); code != exitOK {
		t.Fatalf("check clean = %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "OK") {
		t.Fatalf("check output = %q", out.String())
	}

	// Break one archive record by dropping the archive table behind master.
	db, err := engine.Open(dbArg)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE LOG SPACE chk PAGE 8192",
		"CREATE LOG TABLE chk_t (id BIGINT)",
		"INSERT INTO chk_t (id) VALUES (1)",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	day := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if _, err := db.Exec(ctx, "ROTATE LOG TABLE chk_t BEFORE '"+day+"' IN LOG SPACE chk", nil); err != nil {
		t.Fatal(err)
	}
	archives := db.LogArchives("chk_t")
	if len(archives) != 1 {
		t.Fatalf("archives = %+v", archives)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dbArg, archives[0].File)); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := runCLIWith(ctx, []string{"check", dbArg}, &out); code != exitError {
		t.Fatalf("check broken = %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "missing") {
		t.Fatalf("check output = %q", out.String())
	}
}
