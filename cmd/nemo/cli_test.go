// SPDX-License-Identifier: MIT

package main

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

// TestCommandDashCReturnsErrorExit pins the -c exit status: a failing
// statement must make the CLI exit non-zero (scripts and CI depend on it);
// -bail=false keeps the old "print and continue" behaviour.
func TestCommandDashCReturnsErrorExit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	if code := runCLI(context.Background(), []string{dir, "--create"}); code != exitOK {
		t.Fatalf("create: exit = %d", code)
	}
	if code := runCLI(context.Background(), []string{"-c", "CREATE TABLE t (id INTEGER PRIMARY KEY)", dir}); code != exitOK {
		t.Fatalf("create table: exit = %d", code)
	}
	if code := runCLI(context.Background(), []string{"-c", "INSERT INTO t (id) VALUES (1)", dir}); code != exitOK {
		t.Fatalf("first insert: exit = %d", code)
	}
	if code := runCLI(context.Background(), []string{"-c", "INSERT INTO t (id) VALUES (1)", dir}); code != exitError {
		t.Fatalf("duplicate insert: exit = %d, want %d", code, exitError)
	}
	if code := runCLI(context.Background(), []string{"-c", "INSERT INTO t (id) VALUES (1); INSERT INTO t (id) VALUES (2)", "-bail=false", dir}); code != exitOK {
		t.Fatalf("-bail=false: exit = %d, want %d", code, exitOK)
	}
}

func TestVersionCommand(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run(context.Background(), []string{"--version"}, strings.NewReader(""), &out, &errBuf); code != exitOK {
		t.Fatalf("exit = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "nemo/") || !strings.Contains(out.String(), "Copyright") || !strings.Contains(out.String(), "Source:") {
		t.Fatalf("version output = %q", out.String())
	}
}

func TestHelpIntro(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run(context.Background(), []string{"--help"}, strings.NewReader(""), &out, &errBuf); code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(out.String(), "embedded relational database") {
		t.Fatalf("help lacks intro: %q", out.String())
	}
	if strings.Contains(out.String(), "not implemented") {
		t.Fatalf("help has stale implemented marker: %q", out.String())
	}
}

func TestMissingDatabaseRequiresCreate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"-c", "SELECT 1", dir}, strings.NewReader(""), &out, &errBuf)
	if code == exitOK || !strings.Contains(errBuf.String(), "does not exist") {
		t.Fatalf("missing -c db: code=%d stderr=%q", code, errBuf.String())
	}

	errBuf.Reset()
	code = Run(context.Background(), []string{"--create", "-c", "SELECT 1", dir}, strings.NewReader(""), &out, &errBuf)
	if code == exitOK || !strings.Contains(errBuf.String(), "does not exist") {
		t.Fatalf("-c unexpectedly created db: code=%d stderr=%q", code, errBuf.String())
	}

	errBuf.Reset()
	code = Run(context.Background(), []string{"--create", dir}, strings.NewReader("SELECT 1"), &out, &errBuf)
	if code != exitOK {
		t.Fatalf("--create shell: code=%d stderr=%q", code, errBuf.String())
	}
}

func TestInteractivePromptUsesNemoAndDBName(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &session{db: db, dbName: "nss"}
	var out strings.Builder
	if code := s.interactive(context.Background(), strings.NewReader(".quit\n"), &out, &out); code != exitOK {
		t.Fatalf("code = %d, out=%q", code, out.String())
	}
	if !strings.Contains(out.String(), "nemo[nss.main]>") || !strings.Contains(out.String(), "nemo nemo/") {
		t.Fatalf("prompt = %q", out.String())
	}
}

func TestInteractiveCtrlDAndSQLHelp(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &session{db: db, dbName: "nss"}
	var out strings.Builder
	if code := s.interactive(context.Background(), strings.NewReader(".help\n\x15\x04"), &out, &out); code != exitOK {
		t.Fatalf("code = %d, out=%q", code, out.String())
	}
	if !strings.Contains(out.String(), "SQL shell commands:") || strings.Contains(out.String(), "usage:") {
		t.Fatalf("help = %q", out.String())
	}
	if !strings.Contains(out.String(), "Ctrl+D") {
		t.Fatalf("help lacks Ctrl+D: %q", out.String())
	}
}

func TestShellMetaCommands(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE apple (id INT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE banana (id INT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `CREATE TYPE mood AS ENUM (
		CASE 'happy' COMMENT '开心',
		CASE 'sad' COMMENT '悲伤'
	) UPPER COMMENT '心情'`, nil); err != nil {
		t.Fatal(err)
	}
	s := &session{db: db, dbName: "nss", schema: "main"}
	var out strings.Builder
	input := ".help\n.schemas\n.tables\n.tables A\n.use metadata\n.use main\n.functions md5\n.enums mo\n.version\n.quit\n"
	if code := s.interactive(ctx, strings.NewReader(input), &out, &out); code != exitOK {
		t.Fatalf("code=%d out=%q", code, out.String())
	}
	text := out.String()
	for _, want := range []string{"nemo[nss.main]>", "SQL shell commands:", "metadata", "apple", "nemo/0.4.0", "md5", "mood", "UPPER", "心情", "happy", "开心"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
	if strings.Contains(text, ".schema ") {
		t.Fatalf("unexpected .schema in help: %q", text)
	}
}
