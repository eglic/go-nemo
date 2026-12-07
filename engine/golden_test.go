// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestGoldenCppToGo verifies that the Go engine can open a database written
// by the C++ reference implementation without rewriting it first.
func TestGoldenCppToGo(t *testing.T) {
	src := filepath.Join("..", "tests", "golden", "cpp_to_go")
	if _, err := os.Stat(filepath.Join(src, "data.nm")); err != nil {
		t.Skipf("C++ golden fixture is not available: %v", err)
	}

	dir := t.TempDir()
	copyGoldenDir(t, src, dir)

	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open C++ golden database: %v", err)
	}
	defer db.Close()

	rs, err := db.Query(context.Background(), "SELECT id, name FROM golden ORDER BY id", nil)
	if err != nil {
		t.Fatalf("query C++ golden database: %v", err)
	}
	assertGoldenRows(t, rs)
}

// TestGoldenGoToCpp verifies that the C++ reference implementation can open a
// database written by the Go engine. It runs only when the helper binary has
// been built (see tools/cpp/nemo_golden.cpp).
func TestGoldenGoToCpp(t *testing.T) {
	helper := cppGoldenHelper(t)

	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("create Go golden database: %v", err)
	}
	for _, sql := range []string{
		"CREATE TABLE golden (id INTEGER, name TEXT)",
		"INSERT INTO golden VALUES (1, 'alpha')",
		"INSERT INTO golden VALUES (2, 'beta')",
	} {
		if _, err := db.Exec(context.Background(), sql, nil); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatalf("checkpoint Go golden database: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close Go golden database: %v", err)
	}

	out := runGoldenHelper(t, helper, "read", dir)
	got := strings.ReplaceAll(strings.TrimSpace(out), "\r\n", "\n")
	if want := "1|alpha\n2|beta"; got != want {
		t.Fatalf("C++ read = %q, want %q", got, want)
	}
}

// TestGoldenSchemaGoToCpp verifies that the C++ reference can open a Go
// database containing extra schemas. C++ has no schema-aware SQL parser, so
// non-main tables are addressable by their bare names only.
func TestGoldenSchemaGoToCpp(t *testing.T) {
	helper := cppGoldenHelper(t)
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("create Go schema database: %v", err)
	}
	for _, sql := range []string{
		"CREATE TABLE public_t (id INTEGER)",
		"INSERT INTO public_t VALUES (1)",
		"CREATE SCHEMA geo",
		"CREATE TABLE geo.places (id INTEGER)",
		"INSERT INTO geo.places VALUES (2)",
	} {
		if _, err := db.Exec(context.Background(), sql, nil); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatalf("checkpoint Go schema database: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close Go schema database: %v", err)
	}

	for _, tc := range []struct {
		sql  string
		want string
	}{
		{"SELECT id FROM public_t", "1"},
		{"SELECT id FROM places", "2"},
	} {
		out := runGoldenHelper(t, helper, "sql", dir, tc.sql)
		got := strings.ReplaceAll(strings.TrimSpace(out), "\r\n", "\n")
		if got != tc.want {
			t.Fatalf("C++ %q = %q, want %q", tc.sql, got, tc.want)
		}
	}
}

// TestCrashCppToGo verifies that Go ARIES recovery undoes a C++ loser
// transaction and keeps the committed golden rows.
func TestCrashCppToGo(t *testing.T) {
	helper := cppGoldenHelper(t)
	dir := t.TempDir()
	runGoldenHelper(t, helper, "create", dir)
	runGoldenHelper(t, helper, "crash", dir, "BEGIN; INSERT INTO golden VALUES (99, 'loser');")

	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open recovered C++ database: %v", err)
	}
	defer db.Close()
	rs, err := db.Query(context.Background(), "SELECT id, name FROM golden ORDER BY id", nil)
	if err != nil {
		t.Fatalf("query recovered C++ database: %v", err)
	}
	assertGoldenRows(t, rs)
}

// TestCrashGoToCpp verifies that C++ recovery undoes a Go loser transaction
// created through the native Tx API.
func TestCrashGoToCpp(t *testing.T) {
	cpp := cppGoldenHelper(t)
	goHelper := filepath.Join("..", "tools", "go", "nemo_golden")
	if runtime.GOOS == "windows" {
		goHelper += ".exe"
	}
	if _, err := os.Stat(goHelper); err != nil {
		t.Skipf("Go golden helper is not built: %v", err)
	}

	dir := t.TempDir()
	runGoldenHelper(t, goHelper, "create", dir)
	runGoldenHelper(t, goHelper, "crash_tx", dir, "INSERT INTO golden VALUES (99, 'loser')")

	out := runGoldenHelper(t, cpp, "sql", dir, "SELECT id, name FROM golden ORDER BY id")
	got := strings.ReplaceAll(strings.TrimSpace(out), "\r\n", "\n")
	if want := "1|alpha\n2|beta"; got != want {
		t.Fatalf("C++ recovered read = %q, want %q", got, want)
	}
}

func cppGoldenHelper(t *testing.T) string {
	t.Helper()
	helper := "nemo_golden"
	if runtime.GOOS == "windows" {
		helper += ".exe"
	}
	helper = filepath.Join("..", "tools", "cpp", helper)
	if _, err := os.Stat(helper); err != nil {
		t.Skipf("C++ golden helper is not built: %v", err)
	}
	return helper
}

func runGoldenHelper(t *testing.T, path string, args ...string) string {
	t.Helper()
	out, err := exec.Command(path, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v failed: %v\n%s", filepath.Base(path), args, err, out)
	}
	return string(out)
}

func assertGoldenRows(t *testing.T, rs ResultSet) {
	t.Helper()
	if len(rs.Rows) != 2 {
		t.Fatalf("row count = %d, want 2", len(rs.Rows))
	}
	want := []struct {
		id   int64
		name string
	}{{1, "alpha"}, {2, "beta"}}
	for i, row := range rs.Rows {
		if len(row) != 2 {
			t.Fatalf("row %d has %d columns, want 2", i, len(row))
		}
		if row[0].I != want[i].id {
			t.Fatalf("row %d id = %+v, want %d", i, row[0], want[i].id)
		}
		if row[1].S != want[i].name {
			t.Fatalf("row %d name = %q, want %q", i, row[1].S, want[i].name)
		}
	}
}

func copyGoldenDir(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, d.Type().Perm()|0o700)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, info.Mode().Perm())
	})
	if err != nil {
		t.Fatalf("copy golden fixture: %v", err)
	}
}
