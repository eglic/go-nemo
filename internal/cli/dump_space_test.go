// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDumpDDLKeepsCustomSpaces(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "src")
	if code := runCLIInput(ctx, []string{dbArg, "--create"}, ""); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	seed := `CREATE NEMO SPACE ns PAGE 4096;
CREATE TABLE nt (id INTEGER PRIMARY KEY) IN NEMO SPACE ns;
CREATE JSON SPACE js PAGE 2048;
CREATE JSON TABLE jt PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } IN JSON SPACE js;
CREATE FIFO SPACE fs PAGE 1024;
CREATE FIFO TABLE ft (id BIGINT) IN FIFO SPACE fs DELAY 0;`
	if code := runCLI(ctx, []string{"-c", seed, dbArg}); code != exitOK {
		t.Fatalf("seed = %d", code)
	}
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"dump", dbArg, "--ddl"}, &out); code != exitOK {
		t.Fatalf("dump = %d", code)
	}
	ddl := out.String()
	for _, want := range []string{"IN NEMO SPACE ns", "IN JSON SPACE js", "IN FIFO SPACE fs"} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("dump DDL missing %q: %s", want, ddl)
		}
	}

	restored := filepath.Join(dir, "dst")
	if code := runCLIInput(ctx, []string{restored, "--create"}, ""); code != exitOK {
		t.Fatalf("create restored = %d", code)
	}
	spaces := `CREATE NEMO SPACE ns PAGE 4096;
CREATE JSON SPACE js PAGE 2048;
CREATE FIFO SPACE fs PAGE 1024;`
	if code := runCLI(ctx, []string{"-c", spaces, restored}); code != exitOK {
		t.Fatalf("restored spaces = %d", code)
	}
	if code := runCLIInput(ctx, []string{restored}, ddl); code != exitOK {
		t.Fatalf("restore DDL = %d", code)
	}
	for _, q := range []string{
		"SELECT count(*) FROM nt",
		"SELECT count(*) FROM jt",
		"SELECT count(*) FROM ft",
	} {
		if code := runCLI(ctx, []string{"-c", q, restored}); code != exitOK {
			t.Fatalf("query %q = %d", q, code)
		}
	}
	if _, err := os.Stat(filepath.Join(restored, "ns.nm")); err != nil {
		t.Fatalf("restored nemo space missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(restored, "js.jb")); err != nil {
		t.Fatalf("restored json space missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(restored, "fs.mq")); err != nil {
		t.Fatalf("restored fifo space missing: %v", err)
	}
}
