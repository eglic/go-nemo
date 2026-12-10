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
