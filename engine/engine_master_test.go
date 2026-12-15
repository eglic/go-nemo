// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestMasterCatalogDefaults(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	spaces := db.MasterSpaces()
	if len(spaces) != 4 {
		t.Fatalf("spaces = %+v", spaces)
	}
	want := map[string]string{"nemo": "main.nm", "json": "main.jb", "fifo": "main.mq", "log": "main.lg"}
	for _, sp := range spaces {
		if sp.Name != "main" || !sp.Builtin || want[sp.Engine] != sp.File {
			t.Fatalf("space = %+v", sp)
		}
	}
	schemas := db.MasterSchemas()
	if len(schemas) != 1 || schemas[0].Name != "main" {
		t.Fatalf("schemas = %+v", schemas)
	}
	for _, eng := range []string{"nemo", "json", "fifo", "log"} {
		if schemas[0].Defaults[eng] != "main" {
			t.Fatalf("default %s = %q", eng, schemas[0].Defaults[eng])
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "master.ms")); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := OpenWithOptions(dir, OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if len(ro.MasterSpaces()) != 4 {
		t.Fatalf("readonly spaces = %+v", ro.MasterSpaces())
	}
}

func TestSpaceDDL(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE NEMO SPACE archive PAGE 4096", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "ALTER NEMO SPACE archive PAGE 2048", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "FORMAT NEMO SPACE archive AS JSON PAGE 1536", nil); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, sp := range db.MasterSpaces() {
		if sp.Name == "archive" && sp.Engine == "json" && sp.PageSize == 1536 && sp.File == "archive.jb" {
			found = true
		}
	}
	if !found {
		t.Fatalf("spaces = %+v", db.MasterSpaces())
	}
	if _, err := db.Exec(ctx, "DROP JSON SPACE archive", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "DROP NEMO SPACE main", nil); err == nil {
		t.Fatal("dropped builtin")
	}
	if _, err := db.Exec(ctx, "CREATE SPACE bad PAGE 1000", nil); err == nil {
		t.Fatal("invalid page accepted")
	}
}

func TestSchemaEngineDefault(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE SCHEMA test", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE JSON TABLE test.x PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY }", nil); err == nil {
		t.Fatal("JSON table without space accepted")
	}
	if _, err := db.Exec(ctx, "CREATE JSON SPACE test PAGE 1536", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "ALTER SCHEMA test ATTACH JSON SPACE test", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE JSON TABLE test.x PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY }", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE LOG TABLE test.log (id BIGINT)", nil); err == nil {
		t.Fatal("LOG table without space accepted")
	}
	if _, err := db.Exec(ctx, "CREATE LOG SPACE test PAGE 8192", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "ALTER SCHEMA test ATTACH LOG SPACE test", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE LOG TABLE test.log (id BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
}

func TestMasterFormatMST1(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "master.ms"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw[:4]) != "MST1" {
		t.Fatalf("magic = %q", raw[:4])
	}
	// CRC corruption must be rejected.
	bad := append([]byte(nil), raw...)
	bad[len(bad)-1] ^= 0xff
	if _, err := decodeMaster(bad); err == nil {
		t.Fatal("corrupt master accepted")
	}
}

func TestMasterWALReplay(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(context.Background(), "CREATE SPACE wal_space PAGE 4096", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "wal", "M00000001.wal")); !os.IsNotExist(err) {
		t.Fatalf("WAL should be removed after checkpoint: %v", err)
	}
	m, err := loadMaster(dir, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a catalog update that only reached the WAL.
	m.Spaces = append(m.Spaces, MasterSpace{ID: 99, Engine: "nemo", Name: "recovered", File: "recovered.nm", PageSize: 4096, State: "empty"})
	raw, err := encodeMaster(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := appendMasterWAL(dir, raw); err != nil {
		t.Fatal(err)
	}
	got, err := loadMaster(dir, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, sp := range got.Spaces {
		if sp.Name == "recovered" {
			found = true
		}
	}
	if !found {
		t.Fatalf("WAL replay missing space: %+v", got.Spaces)
	}
}

func TestMasterWALTornHeaderAndTailIgnored(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "wal"), 0o755); err != nil {
		t.Fatal(err)
	}
	wal := filepath.Join(dir, "wal", "M00000001.wal")
	for _, raw := range [][]byte{
		nil,         // 崩溃发生在 O_CREATE 与写魔数之间
		[]byte("M"), // 魔数只写了一部分
		[]byte("MWAL"),
		[]byte("MWAL1"), // 只有魔数，没有记录
		[]byte("MWAL1\xff\xff\xff\xff"),
	} {
		if err := os.WriteFile(wal, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := readMasterWAL(dir)
		if err != nil || got != nil {
			t.Fatalf("raw=%q got=%v err=%v", raw, got, err)
		}
	}
	// 记录头完整但记录体被截断：忽略尾部记录。
	full := append([]byte(masterWALMagic), masterWALRecord([]byte("hello"))...)
	if err := os.WriteFile(wal, full[:len(full)-1], 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := readMasterWAL(dir); err != nil || got != nil {
		t.Fatalf("truncated tail got=%v err=%v", got, err)
	}
	// 完整记录仍能回放。
	if err := os.WriteFile(wal, full, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := readMasterWAL(dir); err != nil || string(got) != "hello" {
		t.Fatalf("complete record got=%q err=%v", got, err)
	}
}

func TestMasterTableRegistry(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE n (id INT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE JSON TABLE j PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY }", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE FIFO TABLE q (id BIGINT) DELAY 0", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE LOG TABLE l (id BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
	tables := db.MasterTables()
	if len(tables) != 4 {
		t.Fatalf("master tables = %+v", tables)
	}
	engines := map[string]bool{}
	for _, mt := range tables {
		if mt.ObjectID == 0 || mt.Version != 1 || mt.Space == "" {
			t.Fatalf("bad table entry: %+v", mt)
		}
		engines[mt.Engine] = true
	}
	for _, e := range []string{"nemo", "json", "fifo", "log"} {
		if !engines[e] {
			t.Fatalf("missing engine %s in %+v", e, tables)
		}
	}
	if _, err := db.Exec(ctx, "DROP TABLE n", nil); err != nil {
		t.Fatal(err)
	}
	for _, mt := range db.MasterTables() {
		if mt.Name == "n" {
			t.Fatalf("dropped table still registered: %+v", mt)
		}
	}
}

func TestMasterDDLVersionsAndTypes(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TYPE mood AS ENUM ('a','b')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE SEQUENCE seq1 START 10", nil); err != nil {
		t.Fatal(err)
	}
	if len(db.MasterTypes()) != 1 || len(db.MasterSequences()) != 1 {
		t.Fatalf("types/seq = %+v / %+v", db.MasterTypes(), db.MasterSequences())
	}
	if _, err := db.Exec(ctx, "CREATE TABLE vt (id INT, m mood)", nil); err != nil {
		t.Fatal(err)
	}
	version := func() uint64 {
		for _, mt := range db.MasterTables() {
			if mt.Name == "vt" {
				return mt.Version
			}
		}
		return 0
	}
	if version() != 1 {
		t.Fatalf("initial version = %d", version())
	}
	if _, err := db.Exec(ctx, "ALTER TABLE vt ADD COLUMN x INT", nil); err != nil {
		t.Fatal(err)
	}
	if version() != 2 {
		t.Fatalf("alter version = %d", version())
	}
	if _, err := db.Exec(ctx, "CREATE INDEX ix_vt ON vt(x)", nil); err != nil {
		t.Fatal(err)
	}
	if version() != 3 {
		t.Fatalf("index version = %d", version())
	}
	if _, err := db.Exec(ctx, "TRUNCATE TABLE vt", nil); err != nil {
		t.Fatal(err)
	}
	if version() != 4 {
		t.Fatalf("truncate version = %d", version())
	}
}
