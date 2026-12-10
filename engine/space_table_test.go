// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.ziima.cn/eglic/nss-nemo/engine/vacuum"
)

func TestNemoTableInCustomSpace(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE NEMO SPACE ts2 PAGE 4096",
		"CREATE TABLE ts_t (id INTEGER PRIMARY KEY, v VARCHAR(40)) IN NEMO SPACE ts2",
		"INSERT INTO ts_t (id, v) VALUES (1, 'a'), (2, 'b')",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	ref, ok := db.ResolveTable("main", "ts_t")
	if !ok || ref.Space != "ts2" {
		t.Fatalf("resolve ts_t = %+v ok=%v", ref, ok)
	}
	tbl := db.tables["ts_t"]
	if tbl == nil {
		t.Fatal("ts_t not loaded")
	}
	if tbl.SpaceID == 0 || tbl.ObjectID == 0 {
		t.Fatalf("table ids = space %d object %d", tbl.SpaceID, tbl.ObjectID)
	}
	if tbl.pf == db.nemo.pf {
		t.Fatal("ts_t still bound to the default space file")
	}
	if got := countRows(t, db, "SELECT id FROM ts_t ORDER BY id"); got != 2 {
		t.Fatalf("rows = %d", got)
	}
	if sp, ok := db.Spaces().Get("nemo", "ts2"); !ok || sp.State != "active" {
		t.Fatalf("space state after create = %+v ok=%v", sp, ok)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, db2, "SELECT id FROM ts_t ORDER BY id"); got != 2 {
		t.Fatalf("rows after reopen = %d", got)
	}
	if _, err := db2.Exec(ctx, "INSERT INTO ts_t (id, v) VALUES (3, 'c')", nil); err != nil {
		t.Fatal(err)
	}
	if err := db2.Close(); err != nil {
		t.Fatal(err)
	}

	db3, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db3.Close()
	if got := countRows(t, db3, "SELECT id FROM ts_t ORDER BY id"); got != 3 {
		t.Fatalf("rows after second reopen = %d", got)
	}
	if _, err := db3.Exec(ctx, "DROP NEMO SPACE ts2", nil); err == nil {
		t.Fatal("dropping a non-empty space succeeded")
	}
	if _, err := db3.Exec(ctx, "DROP TABLE ts_t", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db3.Exec(ctx, "DROP NEMO SPACE ts2", nil); err != nil {
		t.Fatalf("drop empty space: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ts2.nm")); !os.IsNotExist(err) {
		t.Fatalf("space file survived drop: %v", err)
	}
}

// countRows runs a query and returns its row count.
func countRows(t *testing.T, db *DB, q string) int {
	t.Helper()
	rs, err := db.Query(context.Background(), q, nil)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return len(rs.Rows)
}

func TestCrossSpaceTransaction(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE NEMO SPACE ts2 PAGE 4096",
		"CREATE TABLE a (id INTEGER PRIMARY KEY)",
		"CREATE TABLE b (id INTEGER PRIMARY KEY) IN NEMO SPACE ts2",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO a (id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO b (id) VALUES (2)", nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	tx, err = db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO a (id) VALUES (3)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO b (id) VALUES (4)", nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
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
	if got := countRows(t, db2, "SELECT id FROM a"); got != 1 {
		t.Fatalf("table a rows = %d, want 1", got)
	}
	if got := countRows(t, db2, "SELECT id FROM b"); got != 1 {
		t.Fatalf("table b rows = %d, want 1", got)
	}
	if got := countRows(t, db2, "SELECT a.id FROM a JOIN b ON a.id = b.id - 1"); got != 1 {
		t.Fatalf("cross-space join rows = %d", got)
	}
}

func TestMasterCreatingStateRepair(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE NEMO SPACE ts2 PAGE 4096", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE live (id INTEGER PRIMARY KEY) IN NEMO SPACE ts2", nil); err != nil {
		t.Fatal(err)
	}
	// A crash between master registration and physical creation leaves a
	// "creating" record without a local object; it must be dropped on open.
	if _, err := db.RegisterMasterTableState("main", "ghost", "nemo", "ts2", "", "creating", nil); err != nil {
		t.Fatal(err)
	}
	// A "creating" record whose object did reach the local catalog is repaired
	// to active.
	if err := db.SetMasterTableState("main", "live", "creating"); err != nil {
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
	for _, mt := range db2.MasterTables() {
		if mt.Name == "ghost" {
			t.Fatalf("ghost registration survived: %+v", mt)
		}
		if mt.Name == "live" && mt.State != "active" {
			t.Fatalf("live state = %q", mt.State)
		}
	}
	if got := countRows(t, db2, "SELECT id FROM live"); got != 0 {
		t.Fatalf("live rows = %d", got)
	}
}

func TestMultiSpaceBulkRows(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE NEMO SPACE bulk PAGE 8192",
		"CREATE TABLE bulk_main (id INTEGER PRIMARY KEY, v VARCHAR(32))",
		"CREATE TABLE bulk_ts (id INTEGER PRIMARY KEY, v VARCHAR(32)) IN NEMO SPACE bulk",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const rows = 500
	var mainVals, tsVals strings.Builder
	for i := 0; i < rows; i++ {
		if i > 0 {
			mainVals.WriteString(",")
			tsVals.WriteString(",")
		}
		fmt.Fprintf(&mainVals, "(%d, 'm%d')", i, i)
		fmt.Fprintf(&tsVals, "(%d, 't%d')", i, i)
	}
	for _, q := range []string{
		"INSERT INTO bulk_main (id, v) VALUES " + mainVals.String(),
		"INSERT INTO bulk_ts (id, v) VALUES " + tsVals.String(),
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("bulk insert: %v", err)
		}
	}
	if got := countRows(t, db, "SELECT id FROM bulk_main"); got != rows {
		t.Fatalf("bulk_main rows = %d", got)
	}
	if got := countRows(t, db, "SELECT id FROM bulk_ts"); got != rows {
		t.Fatalf("bulk_ts rows = %d", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, db2, "SELECT id FROM bulk_ts WHERE id >= 0"); got != rows {
		t.Fatalf("bulk_ts rows after reopen = %d", got)
	}
	if _, err := db2.Vacuum(ctx, vacuum.Options{Engines: []vacuum.Engine{vacuum.Nemo}}); err != nil {
		t.Fatalf("vacuum: %v", err)
	}
	if got := countRows(t, db2, "SELECT id FROM bulk_ts WHERE id >= 0"); got != rows {
		t.Fatalf("bulk_ts rows after vacuum = %d", got)
	}
	if err := db2.Close(); err != nil {
		t.Fatal(err)
	}
}
