// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

// TestCoarseStorageResidentBounded is the acceptance test for the coarse-
// grained storage model: resident decoded rows are bounded by the window
// capacity, not by table size. A table with far more rows than the window
// must still scan correctly and survive a reopen.
func TestCoarseStorageResidentBounded(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	const capacity = 8
	db, err := OpenWithOptions(dir, OpenOptions{RowWindowCapacity: capacity})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := db.Exec(context.Background(), "CREATE TABLE big (id INTEGER PRIMARY KEY, v VARCHAR(1024))", nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	const n = 400
	for i := 0; i < n; i++ {
		stmt := fmt.Sprintf("INSERT INTO big VALUES (%d, 'v%04d')", i, i)
		if _, err := db.Exec(context.Background(), stmt, nil); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}

	// After reopening, no row values should be resident even though the table
	// has 400 rows. The shared table keeps only handles.
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	db, err = OpenWithOptions(dir, OpenOptions{RowWindowCapacity: capacity})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer db.Close()

	tbl := db.tables["big"]
	if tbl == nil {
		t.Fatal("table missing after reopen")
	}
	if got := len(tbl.RecordIDs); got != n {
		t.Fatalf("handles = %d, want %d", got, n)
	}
	resident := 0
	for _, row := range tbl.Rows {
		if row != nil {
			resident++
		}
	}
	if resident != 0 {
		t.Fatalf("resident rows at open = %d, want 0", resident)
	}
	// Recovery checkpoint may touch rows through the window, but residency
	// stays bounded by capacity regardless of the 400-row table size.
	if got := db.rows.residentRows(); got > capacity {
		t.Fatalf("window rows at open = %d, exceeds capacity %d", got, capacity)
	}

	// A full value scan must decode every row through the bounded window.
	// COUNT(*) alone may be answered without materializing row values.
	db.ResetRowWindowStats()
	rs, err := db.Query(context.Background(), "SELECT id, v FROM big", nil)
	if err != nil {
		t.Fatalf("full scan: %v", err)
	}
	if len(rs.Rows) != n {
		t.Fatalf("full scan returned %d rows, want %d", len(rs.Rows), n)
	}
	scanStats := db.RowWindowStats()
	if scanStats.Loads < n {
		t.Fatalf("full scan loaded %d rows from disk, want at least %d", scanStats.Loads, n)
	}
	if scanStats.Resident > capacity {
		t.Fatalf("window resident after full scan = %d, exceeds capacity %d", scanStats.Resident, capacity)
	}

	// Aggregation path must still see every row, while the window stays bounded.
	rs, err = db.Query(context.Background(), "SELECT COUNT(*) FROM big", nil)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].I != n {
		t.Fatalf("count = %v, want %d", rs.Rows, n)
	}
	if got := db.rows.residentRows(); got > capacity {
		t.Fatalf("window resident after scan = %d, exceeds capacity %d", got, capacity)
	}

	// Point lookups through the window must return correct values.
	for _, id := range []int{0, 7, 199, 399} {
		rs, err = db.Query(context.Background(), fmt.Sprintf("SELECT v FROM big WHERE id = %d", id), nil)
		if err != nil {
			t.Fatalf("lookup %d: %v", id, err)
		}
		want := fmt.Sprintf("v%04d", id)
		if len(rs.Rows) != 1 || rs.Rows[0][0].S != want {
			t.Fatalf("lookup %d = %v, want %s", id, rs.Rows, want)
		}
	}
}

// TestCoarseStorageWindowEvicts verifies the LRU actually evicts and reloads
// rather than silently growing with the number of distinct rows touched.
func TestCoarseStorageWindowEvicts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := OpenWithOptions(dir, OpenOptions{RowWindowCapacity: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(context.Background(), "CREATE TABLE ev (id INTEGER PRIMARY KEY, v VARCHAR(1024))", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		if _, err := db.Exec(context.Background(), fmt.Sprintf("INSERT INTO ev VALUES (%d, 'x')", i), nil); err != nil {
			t.Fatal(err)
		}
	}
	db.rows.resetStats()
	for i := 0; i < 60; i++ {
		if _, err := db.Query(context.Background(), fmt.Sprintf("SELECT v FROM ev WHERE id = %d", i), nil); err != nil {
			t.Fatal(err)
		}
	}
	stats := db.RowWindowStats()
	if stats.Evictions == 0 {
		t.Fatalf("expected LRU evictions, got stats %+v", stats)
	}
	if stats.Capacity != 4 || stats.Resident > 4 {
		t.Fatalf("public stats = %+v, want capacity 4 and resident <= 4", stats)
	}
	db.SetRowWindowCapacity(2)
	if got := db.RowWindowStats().Resident; got > 2 {
		t.Fatalf("resident after resize = %d, want <= 2", got)
	}
}
