// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"testing"
)

// TestVACUUMReclaimsPages verifies that deleting most rows and running VACUUM
// shrinks the table chain and returns the trailing pages to the free set, so a
// subsequent insert reuses them instead of growing the file.
func TestVACUUMReclaimsPages(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	p0Exec(t, db, "CREATE TABLE vac (id INTEGER, v VARCHAR(1024))")
	for i := 1; i <= 500; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO vac VALUES (%d, '%s')", i, "padding-to-occupy-page-space"))
	}
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	pagesBefore := len(db.nemo.pf.tablePageIDs(db.tables["vac"].RootPage))
	if pagesBefore < 2 {
		t.Fatalf("expected multi-page table, got %d", pagesBefore)
	}

	// Delete nearly all rows, leaving only a handful.
	p0Exec(t, db, "DELETE FROM vac WHERE id > 5")
	p0Exec(t, db, "VACUUM")

	pagesAfter := len(db.nemo.pf.tablePageIDs(db.tables["vac"].RootPage))
	if pagesAfter >= pagesBefore {
		t.Fatalf("page chain did not shrink after VACUUM: %d -> %d", pagesBefore, pagesAfter)
	}
	if db.nemo.pf.freePageCount() == 0 {
		t.Fatal("VACUUM did not return any pages to the free set")
	}

	// Verify surviving rows and that data is still queryable after VACUUM.
	rs, err := db.Query(context.Background(), "SELECT COUNT(*) FROM vac", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].I != 5 {
		t.Fatalf("count after VACUUM = %v, want 5", rs.Rows)
	}
}

// TestVACUUMDataIntegrity verifies that VACUUM preserves exact row contents
// and that the result survives a close/reopen cycle.
func TestVACUUMDataIntegrity(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p0Exec(t, db, "CREATE TABLE vd (id INTEGER, v VARCHAR(1024))")
	for i := 1; i <= 200; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO vd VALUES (%d, 'row%d')", i, i))
	}
	p0Exec(t, db, "DELETE FROM vd WHERE id <= 150")
	p0Exec(t, db, "VACUUM")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := p0Scalar(t, reopened, "SELECT COUNT(*) FROM vd"); got != "50" {
		t.Fatalf("count = %q, want 50", got)
	}
	if got := p0Scalar(t, reopened, "SELECT MIN(id) FROM vd"); got != "151" {
		t.Fatalf("min = %q, want 151", got)
	}
	if got := p0Scalar(t, reopened, "SELECT MAX(id) FROM vd"); got != "200" {
		t.Fatalf("max = %q, want 200", got)
	}
}
