// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func benchmarkMultiSpaceDB(b *testing.B) *DB {
	b.Helper()
	db, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE NEMO SPACE bench PAGE 8192",
		"CREATE TABLE bm (id INTEGER PRIMARY KEY, v INTEGER)",
		"CREATE TABLE bs (id INTEGER PRIMARY KEY, v INTEGER) IN NEMO SPACE bench",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			b.Fatal(err)
		}
	}
	return db
}

func BenchmarkNemoMultiSpaceInsert(b *testing.B) {
	db := benchmarkMultiSpaceDB(b)
	defer db.Close()
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO bm (id, v) VALUES (?, ?)", []any{int64(i), int64(i)}); err != nil {
			b.Fatal(err)
		}
		if _, err := db.Exec(ctx, "INSERT INTO bs (id, v) VALUES (?, ?)", []any{int64(i), int64(i)}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNemoMultiSpaceScan(b *testing.B) {
	db := benchmarkMultiSpaceDB(b)
	defer db.Close()
	ctx := context.Background()
	for i := 0; i < 1000; i++ {
		for _, q := range []string{"INSERT INTO bm (id, v) VALUES (?, ?)", "INSERT INTO bs (id, v) VALUES (?, ?)"} {
			if _, err := db.Exec(ctx, q, []any{int64(i), int64(i)}); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := db.Query(ctx, "SELECT count(*) FROM bm", nil); err != nil {
			b.Fatal(err)
		}
		if _, err := db.Query(ctx, "SELECT count(*) FROM bs", nil); err != nil {
			b.Fatal(err)
		}
	}
}
