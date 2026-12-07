// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"strings"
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
	p0Exec(t, db, "CREATE TABLE big (id INTEGER, v TEXT)")
	for i := 1; i <= 400; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO big VALUES (%d, '%s')", i, "padding-value-to-consume-space"))
	}
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	big := db.tables["big"]
	oldPages := db.pf.tablePageIDs(big.RootPage)
	if len(oldPages) < 2 {
		t.Fatalf("expected a multi-page table, got %d pages", len(oldPages))
	}
	nextBefore := db.pf.header.NextPageID

	p0Exec(t, db, "DROP TABLE big")
	if got := db.pf.freePageCount(); got < len(oldPages) {
		t.Fatalf("free pages after DROP = %d, want >= %d", got, len(oldPages))
	}

	// Creating and populating a similar table must reuse freed pages.
	p0Exec(t, db, "CREATE TABLE big2 (id INTEGER, v TEXT)")
	for i := 1; i <= 400; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO big2 VALUES (%d, '%s')", i, "padding-value-to-consume-space"))
	}
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	if db.pf.header.NextPageID > nextBefore {
		t.Fatalf("NextPageID grew from %d to %d despite %d free pages",
			nextBefore, db.pf.header.NextPageID, db.pf.freePageCount())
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
	p0Exec(t, db, "CREATE TABLE tmp (id INTEGER, v TEXT)")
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
	if reopened.pf.header.FreePageRoot == 0 {
		t.Fatal("free page root lost after reopen")
	}
	if reopened.pf.freePageCount() == 0 {
		t.Fatal("free page set lost after reopen")
	}
}

// TestFreeBitmapChainCppReadable verifies the Go-written NFR1 chain is accepted
// by the C++ reference implementation. The helper only needs to open the
// database and read a surviving table; a malformed bitmap makes Open fail.
func TestFreeBitmapChainCppReadable(t *testing.T) {
	helper := cppGoldenHelper(t)
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p0Exec(t, db, "CREATE TABLE keep (id INTEGER, name TEXT)")
	p0Exec(t, db, "INSERT INTO keep VALUES (1, 'alpha')")
	p0Exec(t, db, "CREATE TABLE toss (id INTEGER)")
	for i := 1; i <= 100; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO toss VALUES (%d)", i))
	}
	p0Exec(t, db, "DROP TABLE toss")
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db.pf.header.FreePageRoot == 0 {
		t.Fatal("no free bitmap chain was written")
	}

	out := runGoldenHelper(t, helper, "sql", dir, "SELECT id, name FROM keep ORDER BY id")
	got := strings.ReplaceAll(strings.TrimSpace(out), "\r\n", "\n")
	if got != "1|alpha" {
		t.Fatalf("C++ read = %q, want 1|alpha", got)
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
	p0Exec(t, db, "CREATE TABLE cyc (id INTEGER, v TEXT)")
	for i := 1; i <= 200; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO cyc VALUES (%d, 'x')", i))
	}
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	nextAfterFirst := db.pf.header.NextPageID
	for cycle := 0; cycle < 3; cycle++ {
		p0Exec(t, db, "TRUNCATE TABLE cyc")
		for i := 1; i <= 200; i++ {
			p0Exec(t, db, fmt.Sprintf("INSERT INTO cyc VALUES (%d, 'x')", i))
		}
		if err := db.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	if db.pf.header.NextPageID > nextAfterFirst+2 {
		t.Fatalf("NextPageID grew from %d to %d after TRUNCATE cycles",
			nextAfterFirst, db.pf.header.NextPageID)
	}
}
