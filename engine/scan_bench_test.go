// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// benchmarkDB builds a fixed read-only dataset once. The timer is reset by
// each benchmark, so setup cost is excluded from the measured query path.
func benchmarkDB(b *testing.B, rows int) *DB {
	b.Helper()
	db, err := Open(filepath.Join(b.TempDir(), "db"))
	if err != nil {
		b.Fatalf("open: %v", err)
	}
	b.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE bench (id INTEGER, name VARCHAR(1024), value DOUBLE)", nil); err != nil {
		b.Fatalf("create: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		b.Fatalf("begin: %v", err)
	}
	const batchSize = 100
	for start := 1; start <= rows; start += batchSize {
		end := start + batchSize - 1
		if end > rows {
			end = rows
		}
		var stmt strings.Builder
		stmt.WriteString("INSERT INTO bench VALUES ")
		for i := start; i <= end; i++ {
			if i > start {
				stmt.WriteString(", ")
			}
			fmt.Fprintf(&stmt, "(%d, 'row_%d', %.6f)", i, i, float64(i)*1.5)
		}
		if _, err := tx.Exec(ctx, stmt.String(), nil); err != nil {
			b.Fatalf("insert: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatalf("commit: %v", err)
	}
	return db
}

func BenchmarkScan10k(b *testing.B) {
	const rows = 10000
	db := benchmarkDB(b, rows)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rs, err := db.Query(ctx, "SELECT id, name FROM bench ORDER BY id", nil)
		if err != nil {
			b.Fatal(err)
		}
		if len(rs.Rows) != rows {
			b.Fatalf("scan returned %d rows, want %d", len(rs.Rows), rows)
		}
	}
}

func BenchmarkAggregate10k(b *testing.B) {
	const rows = 10000
	db := benchmarkDB(b, rows)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rs, err := db.Query(ctx, "SELECT COUNT(*), SUM(value) FROM bench", nil)
		if err != nil {
			b.Fatal(err)
		}
		if len(rs.Rows) != 1 {
			b.Fatalf("aggregate returned %d rows, want 1", len(rs.Rows))
		}
	}
}
