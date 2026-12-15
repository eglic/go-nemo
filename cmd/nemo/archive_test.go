// SPDX-License-Identifier: MIT

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

func TestArchiveRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "src")
	archive := filepath.Join(dir, "out.nmz")

	if code := runCLIInput(ctx, []string{"--create", dbArg}, "CREATE TABLE t (id INTEGER PRIMARY KEY, name VARCHAR(1024) UNIQUE, score INTEGER CHECK (score > 0))"); code != exitOK {
		t.Fatalf("create db = %d", code)
	}
	if code := runCLI(ctx, []string{"-c", "INSERT INTO t VALUES (1, 'alice', 7); INSERT INTO t VALUES (2, 'bob', 9)", dbArg}); code != exitOK {
		t.Fatalf("seed db = %d", code)
	}
	if code := runCLI(ctx, []string{"archive", dbArg, "-o", archive}); code != exitOK {
		t.Fatalf("archive exit = %d", code)
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatal(err)
	}

	// info must list the archive without extracting it.
	var infoOut bytes.Buffer
	if code := runCLIWith(ctx, []string{"info", archive}, &infoOut); code != exitOK {
		t.Fatalf("info archive exit = %d", code)
	}
	for _, want := range []string{"content_version:", "data_sha256:", "entries:"} {
		if !strings.Contains(infoOut.String(), want) {
			t.Fatalf("info missing %q: %s", want, infoOut.String())
		}
	}

	target := filepath.Join(dir, "restored")
	if code := runCLI(ctx, []string{"extract", archive, "-o", target}); code != exitOK {
		t.Fatalf("extract exit = %d", code)
	}
	if _, err := os.Stat(filepath.Join(target, "main.nm")); err != nil {
		t.Fatalf("extracted main.nm: %v", err)
	}
	for _, name := range []string{"meta.json", "constraints.json", "index_roots.json", "row_ids.json", "version_roots.json"} {
		if _, err := os.Stat(filepath.Join(target, name)); err == nil {
			t.Fatalf("unexpected sidecar %s after extract", name)
		}
	}
	if st, err := os.Stat(filepath.Join(target, "wal")); err != nil || !st.IsDir() {
		t.Fatalf("wal directory missing: %v", err)
	}

	// Restored database must be queryable and carry the same constraints.
	var queryOut bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "SELECT id, name FROM t ORDER BY id", target}, &queryOut); code != exitOK {
		t.Fatalf("query restored exit = %d", code)
	}
	for _, want := range []string{"alice", "bob"} {
		if !strings.Contains(queryOut.String(), want) {
			t.Fatalf("restored query missing %q: %s", want, queryOut.String())
		}
	}
	// 约束必须仍在：违规插入要报错并让 -c 返回非零（旧断言把退出码 0 当成功，
	// 因为此前 -c 出错也返回 0，等于什么都没验证）。
	var badOut, badErr bytes.Buffer
	if code := Run(ctx, []string{"-c", "INSERT INTO t VALUES (3, 'carol', -1)", target}, strings.NewReader(""), &badOut, &badErr); code != exitError {
		t.Fatalf("restored database lost the CHECK constraint: exit = %d, stderr = %s", code, badErr.String())
	}
	if !strings.Contains(badErr.String(), "CHECK") {
		t.Fatalf("CHECK violation reported as %q", badErr.String())
	}
	if code := runCLI(ctx, []string{"-c", "INSERT INTO t VALUES (4, 'dave', 7)", target}); code != exitOK {
		t.Fatalf("valid insert after extract: exit = %d", code)
	}

	// Extracting into a non-empty directory requires --force.
	if code := runCLI(ctx, []string{"extract", archive, "-o", target}); code != exitError {
		t.Fatalf("extract into non-empty dir = %d, want %d", code, exitError)
	}
	if code := runCLI(ctx, []string{"extract", archive, "-o", target, "--force"}); code != exitOK {
		t.Fatalf("extract --force = %d", code)
	}
}

func TestArchiveRejectsTamperedMember(t *testing.T) {
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "src")
	archive := filepath.Join(dir, "out.nmz")
	if code := runCLIInput(context.Background(), []string{"--create", dbArg}, "CREATE TABLE t (id INTEGER)"); code != exitOK {
		t.Fatalf("create exit = %d", code)
	}
	if code := runCLI(context.Background(), []string{"archive", dbArg, "-o", archive}); code != exitOK {
		t.Fatalf("archive exit = %d", code)
	}
	b, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		data, err := readZipAll(f)
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == "main.nm" {
			data[0] ^= 0xff
		}
		h := &zip.FileHeader{Name: f.Name, Method: zip.Store}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runCLI(context.Background(), []string{"extract", archive, "-o", filepath.Join(dir, "dst")}); code != exitError {
		t.Fatalf("tampered extract = %d, want %d", code, exitError)
	}
}

func TestArchiveRejectsUnknownFormat(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "bad.nmz")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(archiveManifestName)
	if err != nil {
		t.Fatal(err)
	}
	mb, _ := json.Marshal(archiveManifest{Format: "other", FormatVersion: 1})
	if _, err := w.Write(mb); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runCLI(context.Background(), []string{"extract", archive, "-o", filepath.Join(dir, "dst")}); code != exitError {
		t.Fatalf("unknown format extract = %d, want %d", code, exitError)
	}
}

func runCLI(ctx context.Context, args []string) int {
	return runCLIWith(ctx, args, &bytes.Buffer{})
}

func runCLIWith(ctx context.Context, args []string, out *bytes.Buffer) int {
	return Run(ctx, args, strings.NewReader(""), out, &bytes.Buffer{})
}

func runCLIInput(ctx context.Context, args []string, input string) int {
	var out, errBuf bytes.Buffer
	code := Run(ctx, args, strings.NewReader(input), &out, &errBuf)
	if code != exitOK && errBuf.Len() > 0 {
		// Keep failures visible when a helper test is being debugged.
		_ = out
	}
	return code
}

func readZipAll(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	var b bytes.Buffer
	_, err = b.ReadFrom(rc)
	return b.Bytes(), err
}

func TestArchiveTruncatedRejected(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "src")
	archive := filepath.Join(dir, "out.nmz")
	if code := runCLIInput(ctx, []string{"--create", dbArg}, "CREATE TABLE t (id INTEGER PRIMARY KEY)"); code != exitOK {
		t.Fatalf("create db = %d", code)
	}
	if code := runCLI(ctx, []string{"-c", "INSERT INTO t VALUES (1)", dbArg}); code != exitOK {
		t.Fatalf("seed db = %d", code)
	}
	if code := runCLI(ctx, []string{"archive", dbArg, "-o", archive}); code != exitOK {
		t.Fatalf("archive exit = %d", code)
	}
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crash during archive writing: keep only the first half.
	if err := os.WriteFile(archive, data[:len(data)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "restored")
	if code := runCLI(ctx, []string{"extract", archive, "-o", target}); code != exitError {
		t.Fatalf("truncated archive extract = %d, want %d", code, exitError)
	}
	// The source database must remain intact and checkable.
	if code := runCLI(ctx, []string{"-c", "SELECT count(*) FROM t", dbArg}); code != exitOK {
		t.Fatalf("source db after truncated archive = %d", code)
	}
	if code := runCLI(ctx, []string{"check", dbArg}); code != exitOK {
		t.Fatalf("source check after truncated archive = %d", code)
	}
}

func TestArchiveIncludesNemoConfig(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "src")
	archive := filepath.Join(dir, "out.nmz")
	if code := runCLIInput(ctx, []string{"--create", dbArg}, "CREATE TABLE t (id INTEGER PRIMARY KEY)"); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	if code := runCLI(ctx, []string{"archive", dbArg, "-o", archive}); code != exitOK {
		t.Fatalf("archive = %d", code)
	}
	zr, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range zr.File {
		if f.Name == "nemo.cnf" {
			found = true
		}
	}
	_ = zr.Close()
	if !found {
		t.Fatal("nemo.cnf missing from archive")
	}
	target := filepath.Join(dir, "restored")
	if code := runCLI(ctx, []string{"extract", archive, "-o", target}); code != exitOK {
		t.Fatalf("extract = %d", code)
	}
	if _, err := os.Stat(filepath.Join(target, "nemo.cnf")); err != nil {
		t.Fatalf("restored nemo.cnf: %v", err)
	}
}

func TestArchiveIncludesKVTableFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "src")
	archive := filepath.Join(dir, "out.nmz")
	if code := runCLIInput(ctx, []string{"--create", dbArg}, "CREATE TABLE t (id INTEGER PRIMARY KEY)"); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	db, err := engine.Open(dbArg)
	if err != nil {
		t.Fatal(err)
	}
	def := engine.KVTableDef{ID: 1, Name: "kv", Columns: []engine.Column{{Name: "v", Type: engine.TypeText}}}
	st, err := db.KVTableStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Register(def); err != nil {
		t.Fatal(err)
	}
	if err := st.Put(def, "k", engine.Row{engine.StringValue("x")}, 0); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if code := runCLI(ctx, []string{"archive", dbArg, "-o", archive}); code != exitOK {
		t.Fatalf("archive = %d", code)
	}
	zr, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	found := false
	for _, f := range zr.File {
		if f.Name == "main.kv" {
			found = true
		}
	}
	if !found {
		t.Fatal("main.kv missing from archive")
	}
}
