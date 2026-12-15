// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestVacuumEngines(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "db")
	if code := runCLIInput(ctx, []string{dbArg, "--create"}, ""); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	if code := runCLI(ctx, []string{"-c", `CREATE TABLE t (id INT);
CREATE JSON TABLE j PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA;
INSERT INTO j(id) VALUES (1),(2),(3);
CREATE FIFO TABLE q (id BIGINT) DELAY 0;
INSERT INTO q(id) VALUES (1),(2),(3);`, dbArg}); code != exitOK {
		t.Fatalf("seed = %d", code)
	}
	if code := runCLI(ctx, []string{"-c", "DELETE FROM j WHERE id=1; FIFO POP q LIMIT 2", dbArg}); code != exitOK {
		t.Fatalf("delete = %d", code)
	}
	var out bytes.Buffer
	if code := runCLIWith(ctx, []string{"vacuum", dbArg, "--engine", "fifo", "--full"}, &out); code != exitOK {
		t.Fatalf("vacuum fifo = %d", code)
	}
	if !strings.Contains(out.String(), "fifo") {
		t.Fatalf("vacuum output = %s", out.String())
	}
	out.Reset()
	if code := runCLIWith(ctx, []string{"vacuum", dbArg, "--engine", "json", "--full"}, &out); code != exitOK {
		t.Fatalf("vacuum json = %d", code)
	}
	if !strings.Contains(out.String(), "json") {
		t.Fatalf("vacuum json output = %s", out.String())
	}
	out.Reset()
	if code := runCLIWith(ctx, []string{"vacuum", dbArg, "--engine", "fifo", "--full=false"}, &out); code != exitOK {
		t.Fatalf("vacuum quick = %d", code)
	}
	if code := runCLI(ctx, []string{"vacuum", dbArg, "--engine", "nope"}); code != exitUsage {
		t.Fatalf("invalid engine exit = %d", code)
	}
}
