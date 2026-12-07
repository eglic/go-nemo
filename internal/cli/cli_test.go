// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

func TestResolvePath(t *testing.T) {
	got, err := resolvePath("mydb")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, filepath.Join(".nemo", "mydb")) {
		t.Fatalf("bare name resolved to %q", got)
	}
	abs := filepath.Join(t.TempDir(), "db")
	got, err = resolvePath(abs)
	if err != nil {
		t.Fatal(err)
	}
	if got != abs {
		t.Fatalf("path resolved to %q, want %q", got, abs)
	}
}

func TestSQLLiteral(t *testing.T) {
	if got := sqlLiteral(engine.NullValue()); got != "NULL" {
		t.Fatalf("null = %q", got)
	}
	if got := sqlLiteral(engine.StringValue("a'b")); got != "'a''b'" {
		t.Fatalf("text = %q", got)
	}
	if got := sqlLiteral(engine.IntValue(7)); got != "7" {
		t.Fatalf("int = %q", got)
	}
}

func TestVersionCommand(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run(context.Background(), []string{"--version"}, strings.NewReader(""), &out, &errBuf); code != exitOK {
		t.Fatalf("exit = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "nss-nemo/") {
		t.Fatalf("version output = %q", out.String())
	}
}
