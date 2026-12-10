// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"testing"
)

// TestFreePageReuseAfterDrop verifies that DROP TABLE returns the table's
// pages to the free chain and that a subsequently created table reuses them
// instead of growing NextPageID.
func TestFreePageReuseAfterDrop(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Build a table large enough to span several pages.
	p0Exec(t, db, "CREATE TABLE big (id INTEGER, v VARCHAR(1024))")
	for i := 1; i <= 400; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO big VALUES (%d, '%s')", i, "padding-value-to-consume-space"))
	}
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	big := db.tables["big"]
	oldPages := db.nemo.pf.tablePageIDs(big.RootPage)
	if len(oldPages) < 2 {
		t.Fatalf("expected a multi-page table, got %d pages", len(oldPages))
	}
	nextBefore := db.nemo.pf.header.NextPageID

	p0Exec(t, db, "DROP TABLE big")
	if got := db.nemo.pf.freePageCount(); got < len(oldPages) {
		t.Fatalf("free pages after DROP = %d, want >= %d", got, len(oldPages))
	}

	// Creating and populating a similar table must reuse freed pages.
	p0Exec(t, db, "CREATE TABLE big2 (id INTEGER, v VARCHAR(1024))")
	for i := 1; i <= 400; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO big2 VALUES (%d, '%s')", i, "padding-value-to-consume-space"))
	}
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	if db.nemo.pf.header.NextPageID > nextBefore+1 {
		t.Fatalf("NextPageID grew from %d to %d despite %d free pages",
			nextBefore, db.nemo.pf.header.NextPageID, db.nemo.pf.freePageCount())
	}
}

// TestFreeBitmapSurvivesReopen verifies the NFR1 bitmap chain is persisted and
// reloaded correctly across close/open.
func TestFreeBitmapSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p0Exec(t, db, "CREATE TABLE tmp (id INTEGER, v VARCHAR(1024))")
	for i := 1; i <= 200; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO tmp VALUES (%d, 'x')", i))
	}
	p0Exec(t, db, "DROP TABLE tmp")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.nemo.pf.header.FreePageRoot == 0 {
		t.Fatal("free page root lost after reopen")
	}
	if reopened.nemo.pf.freePageCount() == 0 {
		t.Fatal("free page set lost after reopen")
	}
}

// TestTruncateReusesPages verifies TRUNCATE returns its old chain and does not
// grow the file on repeated truncate/insert cycles.
func TestTruncateReusesPages(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p0Exec(t, db, "CREATE TABLE cyc (id INTEGER, v VARCHAR(1024))")
	for i := 1; i <= 200; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO cyc VALUES (%d, 'x')", i))
	}
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	nextAfterFirst := db.nemo.pf.header.NextPageID
	for cycle := 0; cycle < 3; cycle++ {
		p0Exec(t, db, "TRUNCATE TABLE cyc")
		for i := 1; i <= 200; i++ {
			p0Exec(t, db, fmt.Sprintf("INSERT INTO cyc VALUES (%d, 'x')", i))
		}
		if err := db.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	if db.nemo.pf.header.NextPageID > nextAfterFirst+2 {
		t.Fatalf("NextPageID grew from %d to %d after TRUNCATE cycles",
			nextAfterFirst, db.nemo.pf.header.NextPageID)
	}
}
