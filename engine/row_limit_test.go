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
// page is allocated, so repeated failures must not grow main.nm (the old path
// allocated a page first and leaked one 8KB page per rejected insert).
func TestOversizedRowRejectedWithoutGrowingFile(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// NEMO 表已不接受 TEXT；这里用多列 VARCHAR(1024) 凑出超过一个表页的行。
	p0Exec(t, db, "CREATE TABLE big (id INTEGER PRIMARY KEY, a VARCHAR(1024), b VARCHAR(1024), c VARCHAR(1024), d VARCHAR(1024), e VARCHAR(1024), f VARCHAR(1024))")
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}

	pagesBefore := db.nemo.pf.header.NextPageID
	sizeBefore := dataFileSize(t, dir)

	big := strings.Repeat("汉", 1024) // 每列 1024 码点 / 3072 字节，六列合计远超一页
	for i := 0; i < 20; i++ {
		_, err := db.Exec(context.Background(), "INSERT INTO big (id, a, b, c, d, e, f) VALUES (?, ?, ?, ?, ?, ?, ?)", []any{i, big, big, big, big, big, big})
		if err == nil || !strings.Contains(err.Error(), "row too large") {
			t.Fatalf("insert %d: expected row-too-large error, got %v", i, err)
		}
	}
	if got := db.nemo.pf.header.NextPageID; got != pagesBefore {
		t.Fatalf("rejected inserts allocated pages: NextPageID %d -> %d", pagesBefore, got)
	}
	if got := dataFileSize(t, dir); got != sizeBefore {
		t.Fatalf("rejected inserts grew main.nm: %d -> %d", sizeBefore, got)
	}

	p0Exec(t, db, "INSERT INTO big (id, a) VALUES (100, 'ok')")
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
	st, err := os.Stat(dir + "/main.nm")
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}
