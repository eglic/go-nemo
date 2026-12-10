// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestMasterRegistrySurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, stmt := range []string{
		"CREATE TABLE persist_t (id INTEGER PRIMARY KEY, v VARCHAR(40))",
		"CREATE TYPE color AS ENUM ('red', 'green')",
		"CREATE SEQUENCE persist_seq START 10",
	} {
		if _, err := db.Exec(ctx, stmt, nil); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	before := db.MasterTables()
	if len(before) != 1 {
		t.Fatalf("tables before close = %+v", before)
	}
	oldID := before[0].ObjectID
	if oldID == 0 {
		t.Fatal("table registered without object id")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	tables := db2.MasterTables()
	if len(tables) != 1 || tables[0].Name != "persist_t" || tables[0].ObjectID != oldID {
		t.Fatalf("tables after reopen = %+v", tables)
	}
	ref, ok := db2.ResolveTable("main", "persist_t")
	if !ok || ref.ObjectID != oldID || ref.Space != "main" {
		t.Fatalf("resolve after reopen = %+v ok=%v", ref, ok)
	}
	if types := db2.MasterTypes(); len(types) != 1 || types[0].Name != "color" {
		t.Fatalf("types after reopen = %+v", types)
	}
	seqs := db2.MasterSequences()
	if len(seqs) != 1 || seqs[0].Name != "persist_seq" || seqs[0].StartWith != 10 {
		t.Fatalf("sequences after reopen = %+v", seqs)
	}
	if _, err := db2.Exec(ctx, "CREATE TABLE persist_t2 (id INTEGER PRIMARY KEY)", nil); err != nil {
		t.Fatal(err)
	}
	for _, mt := range db2.MasterTables() {
		if mt.Name == "persist_t2" && mt.ObjectID == oldID {
			t.Fatalf("object id reused after reopen: %+v", mt)
		}
	}
}

func TestSpaceIDsAssignedAndNotReused(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[uint64]string{}
	for _, sp := range db.MasterSpaces() {
		if sp.ID == 0 {
			t.Fatalf("space without id: %+v", sp)
		}
		if prev, ok := seen[sp.ID]; ok {
			t.Fatalf("duplicate space id %d: %s / %s.%s", sp.ID, prev, sp.Engine, sp.Name)
		}
		seen[sp.ID] = sp.Engine + "." + sp.Name
	}
	if len(seen) != 4 {
		t.Fatalf("builtin spaces = %v", seen)
	}
	if _, err := db.Exec(context.Background(), "CREATE NEMO SPACE id_probe PAGE 4096", nil); err != nil {
		t.Fatal(err)
	}
	probe, ok := db.Spaces().Get("nemo", "id_probe")
	if !ok || probe.ID == 0 || seen[probe.ID] != "" {
		t.Fatalf("probe space = %+v ok=%v", probe, ok)
	}
	firstID := probe.ID
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	again, ok := db2.Spaces().Get("nemo", "id_probe")
	if !ok || again.ID != firstID {
		t.Fatalf("space id changed across reopen: %+v ok=%v", again, ok)
	}
	if _, err := db2.Exec(context.Background(), "DROP NEMO SPACE id_probe", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db2.Exec(context.Background(), "CREATE NEMO SPACE id_probe2 PAGE 4096", nil); err != nil {
		t.Fatal(err)
	}
	second, ok := db2.Spaces().Get("nemo", "id_probe2")
	if !ok || second.ID <= firstID {
		t.Fatalf("space id reused: first=%d second=%+v", firstID, second)
	}
}

func TestCustomSpacePageSizeDefaults(t *testing.T) {
	dir := t.TempDir()
	db, err := OpenWithOptions(dir, OpenOptions{NemoPageSize: 4096})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE NEMO SPACE nemo_default", nil); err != nil {
		t.Fatal(err)
	}
	sp, ok := db.Spaces().Get("nemo", "nemo_default")
	if !ok || sp.PageSize != 4096 {
		t.Fatalf("nemo space page = %+v ok=%v", sp, ok)
	}
	if _, err := db.Exec(ctx, "CREATE JSON SPACE json_default", nil); err != nil {
		t.Fatal(err)
	}
	jsp, ok := db.Spaces().Get("json", "json_default")
	if !ok || jsp.PageSize != jsonDefaultPageSize {
		t.Fatalf("json space page = %+v ok=%v", jsp, ok)
	}
}
