// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"testing"
)

// BenchmarkAutocommitInsert is the write-path baseline. Each measured
// operation is a single autocommit INSERT into a table that already holds
// `rows` rows, so it exposes the O(table) copy that the lazy write overlay is
// meant to remove.
func BenchmarkAutocommitInsert(b *testing.B) {
	for _, rows := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("rows=%d", rows), func(b *testing.B) {
			db, err := Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			defer func() {
				b.StopTimer()
				_ = db.Close()
			}()
			ctx := context.Background()
			if _, err := db.Exec(ctx, "CREATE TABLE w (id INTEGER, v VARCHAR(1024))", nil); err != nil {
				b.Fatal(err)
			}
			tx, err := db.Begin()
			if err != nil {
				b.Fatal(err)
			}
			for i := 0; i < rows; i++ {
				if _, err := tx.Exec(ctx, "INSERT INTO w VALUES (?, ?)", []any{int64(i), "seed"}); err != nil {
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := db.Exec(ctx, "INSERT INTO w VALUES (?, ?)", []any{int64(rows + i), "probe"}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkAutocommitUpdate isolates the update path: a table with `rows`
// rows, one autocommit UPDATE by id per measured iteration.
func BenchmarkAutocommitUpdate(b *testing.B) {
	for _, rows := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("rows=%d", rows), func(b *testing.B) {
			db, err := Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			defer func() {
				b.StopTimer()
				_ = db.Close()
			}()
			ctx := context.Background()
			if _, err := db.Exec(ctx, "CREATE TABLE w (id INTEGER, v VARCHAR(1024))", nil); err != nil {
				b.Fatal(err)
			}
			tx, err := db.Begin()
			if err != nil {
				b.Fatal(err)
			}
			for i := 0; i < rows; i++ {
				if _, err := tx.Exec(ctx, "INSERT INTO w VALUES (?, ?)", []any{int64(i), "seed"}); err != nil {
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := db.Exec(ctx, "UPDATE w SET v = 'probe' WHERE id = ?", []any{int64(rows / 2)}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkIndexedAutocommitInsert measures the fast table write path on a
// table with a secondary index. The index root is invalidated per commit and
// rebuilt at checkpoint, so this number excludes the rebuild.
func BenchmarkIndexedAutocommitInsert(b *testing.B) {
	for _, rows := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("rows=%d", rows), func(b *testing.B) {
			db, err := Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			defer func() {
				b.StopTimer()
				_ = db.Close()
			}()
			ctx := context.Background()
			if _, err := db.Exec(ctx, "CREATE TABLE ix (id INTEGER, v VARCHAR(1024))", nil); err != nil {
				b.Fatal(err)
			}
			if _, err := db.Exec(ctx, "CREATE INDEX ix_v ON ix(v)", nil); err != nil {
				b.Fatal(err)
			}
			tx, err := db.Begin()
			if err != nil {
				b.Fatal(err)
			}
			for i := 0; i < rows; i++ {
				if _, err := tx.Exec(ctx, "INSERT INTO ix VALUES (?, ?)", []any{int64(i), fmt.Sprintf("v%d", i)}); err != nil {
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := db.Exec(ctx, "INSERT INTO ix VALUES (?, ?)", []any{int64(rows + i), fmt.Sprintf("n%d", i)}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkCheckpoint10k measures metadata-only checkpoint after a 10k-row
// seed. VACUUM still performs the full table rewrite; Checkpoint no longer does.
func BenchmarkCheckpoint10k(b *testing.B) {
	db, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		b.StopTimer()
		_ = db.Close()
	}()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE c (id INTEGER, v VARCHAR(1024))", nil); err != nil {
		b.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 10000; i++ {
		if _, err := tx.Exec(ctx, "INSERT INTO c VALUES (?, ?)", []any{int64(i), "seed"}); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := db.Checkpoint(); err != nil {
			b.Fatal(err)
		}
	}
}
