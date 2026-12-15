// SPDX-License-Identifier: MIT

package engine

// Wide indexed NEMO acceptance run (0.4): 500k rows, 32 columns, 4 indexes.
//
//	NEMO_LARGE_TESTS=1 go test ./engine -run TestLargeScaleWideIndexed -v -timeout 60m

import (
	"context"
	"fmt"
	"git.ziima.cn/eglic/nss-core/consts"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLargeScaleWideIndexed(t *testing.T) {
	if os.Getenv(consts.NEMO_ENV_LARGE_TESTS) != "1" {
		t.Skip("set NEMO_LARGE_TESTS=1")
	}
	rows := 500000
	if v := os.Getenv(consts.NEMO_ENV_LARGE_ROWS); v != "" {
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

	var ddl strings.Builder
	ddl.WriteString("CREATE TABLE wide (id INTEGER PRIMARY KEY")
	for i := 0; i < 8; i++ {
		fmt.Fprintf(&ddl, ", v%d INTEGER", i)
	}
	for i := 0; i < 8; i++ {
		fmt.Fprintf(&ddl, ", b%d BIGINT", i)
	}
	for i := 0; i < 8; i++ {
		fmt.Fprintf(&ddl, ", s%d VARCHAR(32)", i)
	}
	for i := 0; i < 8; i++ {
		fmt.Fprintf(&ddl, ", t%d VARCHAR(64)", i)
	}
	ddl.WriteString(")")
	if _, err := db.Exec(ctx, ddl.String(), nil); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE INDEX w1 ON wide(v0)",
		"CREATE INDEX w2 ON wide(b0)",
		"CREATE INDEX w3 ON wide(v1,v2)",
		"CREATE INDEX w4 ON wide(s0)",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	const batch = 1000
	start := time.Now()
	for base := 0; base < rows; base += batch {
		end := base + batch
		if end > rows {
			end = rows
		}
		var b strings.Builder
		b.WriteString("INSERT INTO wide VALUES ")
		for i := base; i < end; i++ {
			if i > base {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, "(%d", i+1)
			for j := 0; j < 8; j++ {
				fmt.Fprintf(&b, ",%d", i*8+j)
			}
			for j := 0; j < 8; j++ {
				fmt.Fprintf(&b, ",%d", int64(i)*100000+int64(j))
			}
			for j := 0; j < 8; j++ {
				fmt.Fprintf(&b, ",'s%d-%d'", j, i%1000)
			}
			for j := 0; j < 8; j++ {
				fmt.Fprintf(&b, ",'t%d-%d'", j, i)
			}
			b.WriteString(")")
		}
		if _, err := db.Exec(ctx, b.String(), nil); err != nil {
			t.Fatalf("insert batch %d: %v", base, err)
		}
	}
	writeDur := time.Since(start)
	t.Logf("insert %d rows (32 cols, 4 indexes): %v (%.2f us/row)", rows, writeDur, float64(writeDur.Microseconds())/float64(rows))

	start = time.Now()
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	t.Logf("checkpoint: %v", time.Since(start))
	mainSize := fileSize(t, filepath.Join(dir, "main.nm"))
	t.Logf("main.nm size: %d bytes (%.1f MB)", mainSize, float64(mainSize)/1024/1024)

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("reopen: %v", time.Since(start))
	defer db.Close()
	if got := countRows(t, db, "SELECT id FROM wide"); got != rows {
		t.Fatalf("row count = %d, want %d", got, rows)
	}
	// Point lookups through each index (warm once, then 100 runs).
	queries := []struct {
		name string
		sql  string
		args []any
	}{
		{"pk", "SELECT id FROM wide WHERE id = ?", []any{int64(rows / 2)}},
		{"w1", "SELECT id FROM wide WHERE v0 = ?", []any{int64((rows / 2) * 8)}},
		{"w2", "SELECT id FROM wide WHERE b0 = ?", []any{int64((rows / 2) * 100000)}},
		{"w3", "SELECT id FROM wide WHERE v1 = ? AND v2 = ?", []any{int64((rows/2)*8 + 1), int64((rows/2)*8 + 2)}},
		{"w4", "SELECT id FROM wide WHERE s0 = ?", []any{fmt.Sprintf("s0-%d", (rows/2)%1000)}},
	}
	for _, q := range queries {
		if _, err := db.Query(ctx, q.sql, q.args); err != nil {
			t.Fatalf("%s warm: %v", q.name, err)
		}
		start := time.Now()
		for i := 0; i < 100; i++ {
			rs, err := db.Query(ctx, q.sql, q.args)
			if err != nil {
				t.Fatalf("%s: %v", q.name, err)
			}
			if len(rs.Rows) == 0 {
				t.Fatalf("%s returned no row", q.name)
			}
		}
		t.Logf("%s point query: %v/op", q.name, time.Since(start)/100)
	}
}
