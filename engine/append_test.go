// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"testing"
)

// TestFastAppendPreservesExistingRows exercises the insert-only page append
// path repeatedly and then reopens the database. A regression here means the
// append path dropped or relinked existing records.
func TestFastAppendPreservesExistingRows(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE w (id INTEGER, v VARCHAR(1024))", nil); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		if _, err := tx.Exec(ctx, "INSERT INTO w VALUES (?, ?)", []any{int64(i), fmt.Sprintf("v%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for i := 1000; i < 1005; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO w VALUES (?, ?)", []any{int64(i), fmt.Sprintf("v%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	if got := p0Scalar(t, re, "SELECT COUNT(*) FROM w"); got != "1005" {
		t.Fatalf("count after reopen = %q", got)
	}
	if got := p0Scalar(t, re, "SELECT COUNT(*) FROM w WHERE id >= 0"); got != "1005" {
		t.Fatalf("visible count after reopen = %q", got)
	}
	if got := p0Scalar(t, re, "SELECT v FROM w WHERE id = 0"); got != "v0" {
		t.Fatalf("first row = %q", got)
	}
	if got := p0Scalar(t, re, "SELECT v FROM w WHERE id = 1004"); got != "v1004" {
		t.Fatalf("last row = %q", got)
	}
}

// TestFastAppendIndexedTable ensures indexed tables can use the append path
// and still answer queries through the hash fallback after root invalidation.
func TestFastAppendIndexedTable(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE w (id INTEGER, v VARCHAR(1024))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE INDEX idx_w_id ON w(id)", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO w VALUES (?, ?)", []any{int64(i), "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := p0Scalar(t, db, "SELECT COUNT(*) FROM w WHERE id = 7"); got != "1" {
		t.Fatalf("indexed lookup = %q", got)
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	if got := p0Scalar(t, db, "SELECT COUNT(*) FROM w WHERE id = 7"); got != "1" {
		t.Fatalf("indexed lookup after rebuild = %q", got)
	}
}

// TestSparseInsertFallsBackForInsertSelect ensures INSERT ... SELECT keeps the
// full snapshot view; the sparse view must only be used for literal VALUES.
func TestSparseInsertFallsBackForInsertSelect(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE w (id INTEGER, v VARCHAR(1024))", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO w VALUES (?, ?)", []any{int64(i), fmt.Sprintf("v%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, "INSERT INTO w SELECT id + 100, v FROM w", nil); err != nil {
		t.Fatal(err)
	}
	if got := p0Scalar(t, db, "SELECT COUNT(*) FROM w"); got != "10" {
		t.Fatalf("count after INSERT SELECT = %q", got)
	}
}

// TestSparseUpdateDelete exercises autocommit UPDATE and DELETE through the
// sparse view and the incremental page mutation path, then reopens.
func TestSparseUpdateDelete(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE w (id INTEGER, v VARCHAR(1024))", nil); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		if _, err := tx.Exec(ctx, "INSERT INTO w VALUES (?, ?)", []any{int64(i), "seed"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE w SET v = 'updated-value-that-is-longer' WHERE id = 50", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "DELETE FROM w WHERE id = 51", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE w SET v = 'bulk' WHERE id < 10", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	if got := p0Scalar(t, re, "SELECT COUNT(*) FROM w"); got != "199" {
		t.Fatalf("count after update/delete = %q", got)
	}
	if got := p0Scalar(t, re, "SELECT v FROM w WHERE id = 50"); got != "updated-value-that-is-longer" {
		t.Fatalf("updated row = %q", got)
	}
	if got := p0Scalar(t, re, "SELECT COUNT(*) FROM w WHERE id = 51"); got != "0" {
		t.Fatalf("deleted row still visible: %q", got)
	}
	if got := p0Scalar(t, re, "SELECT v FROM w WHERE id = 9"); got != "bulk" {
		t.Fatalf("bulk update = %q", got)
	}
}

func TestSparseReturning(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE r (id INTEGER, v VARCHAR(1024))", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO r VALUES (?, ?)", []any{int64(i), fmt.Sprintf("v%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := db.Query(ctx, "UPDATE r SET v = 'updated' WHERE id = 5 RETURNING id, v", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "5" || rs.Rows[0][1].String() != "updated" {
		t.Fatalf("UPDATE RETURNING = %+v", rs.Rows)
	}
	rs, err = db.Query(ctx, "DELETE FROM r WHERE id = 6 RETURNING id, v", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "6" || rs.Rows[0][1].String() != "v6" {
		t.Fatalf("DELETE RETURNING = %+v", rs.Rows)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	re, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	if got := p0Scalar(t, re, "SELECT COUNT(*) FROM r"); got != "9" {
		t.Fatalf("count after reopen = %q", got)
	}
	if got := p0Scalar(t, re, "SELECT v FROM r WHERE id = 5"); got != "updated" {
		t.Fatalf("updated row after reopen = %q", got)
	}
	if got := p0Scalar(t, re, "SELECT COUNT(*) FROM r WHERE id = 6"); got != "0" {
		t.Fatalf("deleted row after reopen = %q", got)
	}
}
