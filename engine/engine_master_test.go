// SPDX-License-Identifier: MIT

package engine

import (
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
	want := map[string]string{"nemo": "data.nm", "json": "json.nm", "fifo": "fifo.nm", "log": "main.lg"}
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
