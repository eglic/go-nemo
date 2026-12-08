// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestErrorLogToggleAndFailures(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithSource(context.Background(), "shell")
	if _, err := db.Exec(ctx, "CREATE TABLE elog (id INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO elog VALUES ('bad')", nil); err == nil {
		t.Fatal("expected conversion failure")
	}
	b, err := os.ReadFile(filepath.Join(dir, "error.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), " , shell , exec , ") || !strings.Contains(string(b), "invalid") {
		t.Fatalf("error.log = %q", b)
	}
	if _, err := db.Query(WithSource(context.Background(), "web"), "SELECT @@password_sal", nil); err == nil || !strings.Contains(err.Error(), "unknown variable") {
		t.Fatalf("unknown variable error = %v", err)
	}
	if _, err := db.Query(WithSource(context.Background(), "driver"), "SELECT * FROM missing_table", nil); err == nil {
		t.Fatal("expected driver error")
	}
	logBytes, _ := os.ReadFile(filepath.Join(dir, "error.log"))
	if !strings.Contains(string(logBytes), " , web , query , not_found , unknown variable") ||
		!strings.Contains(string(logBytes), " , driver , query , not_found , ") {
		t.Fatalf("source log = %q", logBytes)
	}

	if _, err := db.Exec(ctx, "SET @@ERROR_LOG = OFF", nil); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(filepath.Join(dir, "error.log"))
	if _, err := db.Exec(ctx, "SELECT * FROM missing_table", nil); err == nil {
		t.Fatal("expected missing table error")
	}
	after, _ := os.Stat(filepath.Join(dir, "error.log"))
	if before.Size() != after.Size() {
		t.Fatal("error.log grew while disabled")
	}
	if got := p0Scalar(t, db, "SELECT @@ERROR_LOG"); got != "0" {
		t.Fatalf("@@ERROR_LOG = %q, want 0", got)
	}

	if _, err := db.Exec(ctx, "SET @@ERROR_LOG = ON", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "SELECT * FROM still_missing", nil); err == nil {
		t.Fatal("expected missing table error")
	}
	afterOn, _ := os.Stat(filepath.Join(dir, "error.log"))
	if afterOn.Size() <= after.Size() {
		t.Fatal("error.log did not grow after re-enabling")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	if got := p0Scalar(t, re, "SELECT @@ERROR_LOG"); got != "1" {
		t.Fatalf("@@ERROR_LOG after reopen = %q, want 1", got)
	}
}
