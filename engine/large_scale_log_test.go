// SPDX-License-Identifier: MIT

package engine

// LOG acceptance run (0.4): 500k/1M rows append, pagination and ROTATE.
//
//	NEMO_LARGE_TESTS=1 NEMO_LOG_ROWS=500000 go test ./engine -run TestLargeScaleLog -v -timeout 60m

import (
	"context"
	"fmt"
	"git.ziima.cn/eglic/nss-core/consts"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestLargeScaleLog(t *testing.T) {
	if os.Getenv(consts.NEMO_ENV_LARGE_TESTS) != "1" {
		t.Skip("set NEMO_LARGE_TESTS=1")
	}
	rows := 500000
	if v := os.Getenv(consts.NEMO_ENV_LOG_ROWS); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			rows = n
		}
	}
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG TABLE big (id BIGINT, v VARCHAR(32))", nil); err != nil {
		t.Fatal(err)
	}
	eng, err := db.LogEngine()
	if err != nil {
		t.Fatal(err)
	}
	name := ""
	for n := range eng.tables {
		name = n
	}
	if name == "" {
		t.Fatal("LOG table not found in engine")
	}

	base := time.Now().Add(-48 * time.Hour).UnixNano()
	const batch = 50000
	start := time.Now()
	for baseRow := 0; baseRow < rows; baseRow += batch {
		end := baseRow + batch
		if end > rows {
			end = rows
		}
		rowsBatch := make([]logRow, 0, end-baseRow)
		for i := baseRow; i < end; i++ {
			rowsBatch = append(rowsBatch, logRow{
				Seq:       int64(i + 1),
				Timestamp: base + int64(i)*int64(time.Second),
				Vals:      []Value{IntValue(int64(i + 1)), StringValue(fmt.Sprintf("v-%d", i%1000))},
			})
		}
		if err := eng.AppendRows(name, rowsBatch); err != nil {
			t.Fatalf("append batch %d: %v", baseRow, err)
		}
	}
	writeDur := time.Since(start)
	size := fileSize(t, filepath.Join(dir, "main.lg"))
	t.Logf("append %d rows: %v (%.2f us/row), main.lg=%d bytes", rows, writeDur, float64(writeDur.Microseconds())/float64(rows), size)

	// Simple SQL pagination (segment-pruned scan) over the head of the table.
	start = time.Now()
	for i := 0; i < 100; i++ {
		rs, err := db.Query(ctx, "SELECT id FROM big ORDER BY __seq LIMIT 100 OFFSET 1000", nil)
		if err != nil {
			t.Fatalf("pagination: %v", err)
		}
		if len(rs.Rows) != 100 {
			t.Fatalf("pagination rows = %d", len(rs.Rows))
		}
	}
	t.Logf("pagination 100x (LIMIT 100 OFFSET 1000): %v", time.Since(start))

	// Rotate the older half by date through the SQL path (archive registration
	// included); chunked rotate must preserve counts.
	cutoffTime := time.Unix(0, base+int64(rows/2)*int64(time.Second)).In(time.Local)
	day := cutoffTime.Format("2006-01-02")
	dayTime, err := time.ParseInLocation("2006-01-02", day, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	all, _ := eng.Rows(name)
	var expectMoved int64
	for _, r := range all {
		if r.Timestamp < dayTime.UnixNano() {
			expectMoved++
		}
	}
	start = time.Now()
	if _, err := db.Exec(ctx, "ROTATE LOG TABLE big BEFORE '"+day+"'", nil); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	t.Logf("rotate: %v moved=%d", time.Since(start), expectMoved)
	archives := db.LogArchives("big")
	if len(archives) != 1 {
		t.Fatalf("archives = %+v", archives)
	}
	archive := archives[0].Archive
	src, ok := eng.Rows(name)
	if !ok || len(src) != rows-int(expectMoved) {
		t.Fatalf("source rows after rotate = %d (ok=%v), want %d", len(src), ok, rows-int(expectMoved))
	}
	arc, ok := eng.Rows(archive)
	if !ok || len(arc) != int(expectMoved) {
		t.Fatalf("archive rows = %d (ok=%v), want %d", len(arc), ok, expectMoved)
	}
	if rs, err := db.Query(ctx, "SELECT count(*) FROM "+archive, nil); err != nil || rs.Rows[0][0].I != expectMoved {
		t.Fatalf("archive count = %v (err %v)", rs.Rows, err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// LOG SELECT spans source + archives; the chain must still hold every row.
	if rs, err := db.Query(ctx, "SELECT count(*) FROM big", nil); err != nil || rs.Rows[0][0].I != int64(rows) {
		t.Fatalf("chain count after reopen = %v (err %v)", rs.Rows, err)
	}
}
