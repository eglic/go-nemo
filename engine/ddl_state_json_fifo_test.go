// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestJSONFIFOCreatingStateRepair(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE JSON SPACE js PAGE 2048",
		"CREATE JSON TABLE jt PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } IN JSON SPACE js",
		"CREATE FIFO SPACE fs PAGE 1024",
		"CREATE FIFO TABLE fq (id BIGINT) IN FIFO SPACE fs DELAY 0",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// Simulate a crash between master registration and activation for both
	// engines, plus a ghost record whose physical object never landed.
	for _, name := range []string{"jt", "fq"} {
		if err := db.SetMasterTableState("main", name, "creating"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.RegisterMasterTableState("main", "ghost_json", "json", "js", "", "creating", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	states := map[string]string{}
	for _, mt := range db2.MasterTables() {
		states[mt.Name] = mt.State
	}
	if states["jt"] != "active" || states["fq"] != "active" {
		t.Fatalf("states = %v", states)
	}
	if _, ok := states["ghost_json"]; ok {
		t.Fatalf("ghost record survived: %v", states)
	}
	if _, err := db2.Query(ctx, "SELECT count(*) FROM jt", nil); err != nil {
		t.Fatalf("json table after repair: %v", err)
	}
	if _, err := db2.Query(ctx, "SELECT count(*) FROM fq", nil); err != nil {
		t.Fatalf("fifo table after repair: %v", err)
	}
}
