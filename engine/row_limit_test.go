// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestOversizedRowRejectedWithoutGrowingFile pins the NEMO table engine row
// limit: a record that cannot fit an empty table page is rejected before any
// page is allocated, so repeated failures must not grow data.nm (the old path
// allocated a page first and leaked one 8KB page per rejected insert).
func TestOversizedRowRejectedWithoutGrowingFile(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	p0Exec(t, db, "CREATE TABLE big (id INTEGER PRIMARY KEY, doc TEXT)")
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}

	pagesBefore := db.pf.header.NextPageID
	sizeBefore := dataFileSize(t, dir)

	big := strings.Repeat("x", 9000)
	for i := 0; i < 20; i++ {
		_, err := db.Exec(context.Background(), "INSERT INTO big (id, doc) VALUES (?, ?)", []any{i, big})
		if err == nil || !strings.Contains(err.Error(), "row too large") {
			t.Fatalf("insert %d: expected row-too-large error, got %v", i, err)
		}
	}
	if got := db.pf.header.NextPageID; got != pagesBefore {
		t.Fatalf("rejected inserts allocated pages: NextPageID %d -> %d", pagesBefore, got)
	}
	if got := dataFileSize(t, dir); got != sizeBefore {
		t.Fatalf("rejected inserts grew data.nm: %d -> %d", sizeBefore, got)
	}

	p0Exec(t, db, "INSERT INTO big (id, doc) VALUES (100, 'ok')")
	rs, err := db.Query(context.Background(), "SELECT count(*) FROM big", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].I != 1 {
		t.Fatalf("count after rejected inserts = %v, want 1", rs.Rows)
	}
}

func dataFileSize(t *testing.T, dir string) int64 {
	t.Helper()
	st, err := os.Stat(dir + "/data.nm")
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}
