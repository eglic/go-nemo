// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"path/filepath"
	"testing"
)

func TestCRUDTransactionAndPersistence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	ctx := context.Background()

	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE users (id INT, name VARCHAR(1024))", nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO users VALUES (?, ?)", []any{int64(1), "alice"}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	rs, err := db.Query(ctx, "SELECT id, name FROM users WHERE id = ?", []any{int64(1)})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][1].S != "alice" {
		t.Fatalf("unexpected rows: %+v", rs.Rows)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO users VALUES (?, ?)", []any{int64(2), "bob"}); err != nil {
		t.Fatalf("tx insert: %v", err)
	}
	outside, err := db.Query(ctx, "SELECT id FROM users", nil)
	if err != nil {
		t.Fatalf("outside query: %v", err)
	}
	if len(outside.Rows) != 1 {
		t.Fatalf("uncommitted row leaked: %d rows", len(outside.Rows))
	}
	inside, err := tx.Query(ctx, "SELECT id FROM users", nil)
	if err != nil {
		t.Fatalf("inside query: %v", err)
	}
	if len(inside.Rows) != 2 {
		t.Fatalf("own pending row not visible: %d rows", len(inside.Rows))
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	after, err := db.Query(ctx, "SELECT id FROM users", nil)
	if err != nil {
		t.Fatalf("post-rollback query: %v", err)
	}
	if len(after.Rows) != 1 {
		t.Fatalf("rolled back row visible: %d rows", len(after.Rows))
	}

	if _, err := db.Exec(ctx, "INSERT INTO users VALUES (?, ?)", []any{int64(3), "carol"}); err != nil {
		t.Fatalf("second insert: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	rs, err = reopened.Query(ctx, "SELECT id FROM users", nil)
	if err != nil {
		t.Fatalf("reopen query: %v", err)
	}
	if len(rs.Rows) != 2 {
		t.Fatalf("persistence mismatch: %d rows", len(rs.Rows))
	}
}

func TestWALReplayWithoutCleanClose(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	ctx := context.Background()

	writer, err := Open(dir)
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	defer writer.Close()
	if _, err := writer.Exec(ctx, "CREATE TABLE t (id INT)", nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := writer.Exec(ctx, "INSERT INTO t VALUES (?)", []any{int64(7)}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	rawClose(t, writer)

	reader, err := Open(dir)
	if err != nil {
		t.Fatalf("open reader: %v", err)
	}
	defer reader.Close()
	rs, err := reader.Query(ctx, "SELECT id FROM t", nil)
	if err != nil {
		t.Fatalf("replay query: %v", err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].I != 7 {
		t.Fatalf("WAL replay failed: %+v", rs.Rows)
	}
}
