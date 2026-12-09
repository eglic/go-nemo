// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func txScalar(t *testing.T, tx *Tx, query string) string {
	t.Helper()
	rs, err := tx.Query(context.Background(), query, nil)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	if len(rs.Rows) == 0 {
		return ""
	}
	parts := make([]string, 0, len(rs.Rows[0]))
	for _, v := range rs.Rows[0] {
		switch v.Kind {
		case TypeNull:
			parts = append(parts, "NULL")
		case TypeText, TypeVarChar, TypeChar:
			parts = append(parts, v.S)
		default:
			parts = append(parts, fmt.Sprint(valueNumber(v)))
		}
	}
	return strings.Join(parts, "|")
}

func beginTx(t *testing.T, db *DB) *Tx {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

func txExec(t *testing.T, tx *Tx, sql string) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), sql, nil); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func TestMVCCSnapshotIsolation(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'old')")

	reader := beginTx(t, db)
	if got := txScalar(t, reader, "SELECT v FROM t WHERE id=1"); got != "old" {
		t.Fatalf("initial snapshot = %q, want old", got)
	}

	writer := beginTx(t, db)
	txExec(t, writer, "UPDATE t SET v='new' WHERE id=1")
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}

	if got := txScalar(t, reader, "SELECT v FROM t WHERE id=1"); got != "old" {
		t.Fatalf("snapshot changed after concurrent commit: %q, want old", got)
	}
	if got := p0Scalar(t, db, "SELECT v FROM t WHERE id=1"); got != "new" {
		t.Fatalf("new transaction = %q, want new", got)
	}
	_ = reader.Rollback()
}

func TestMVCCReadOwnWrites(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'old')")

	tx := beginTx(t, db)
	txExec(t, tx, "UPDATE t SET v='mine' WHERE id=1")
	if got := txScalar(t, tx, "SELECT v FROM t WHERE id=1"); got != "mine" {
		t.Fatalf("own write = %q, want mine", got)
	}
	txExec(t, tx, "INSERT INTO t VALUES (2, 'added')")
	if got := txScalar(t, tx, "SELECT COUNT(*) FROM t"); got != "2" {
		t.Fatalf("own insert count = %q, want 2", got)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := p0Scalar(t, db, "SELECT COUNT(*) FROM t"); got != "2" {
		t.Fatalf("committed count = %q, want 2", got)
	}
}

func TestMVCCConcurrentDifferentRowsNoLostUpdate(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'a'), (2, 'b')")

	t1 := beginTx(t, db)
	t2 := beginTx(t, db)
	txExec(t, t1, "UPDATE t SET v='x' WHERE id=1")
	txExec(t, t2, "UPDATE t SET v='y' WHERE id=2")
	if err := t1.Commit(); err != nil {
		t.Fatalf("t1 commit: %v", err)
	}
	if err := t2.Commit(); err != nil {
		t.Fatalf("t2 commit: %v", err)
	}
	if got := p0Scalar(t, db, "SELECT COUNT(*) FROM t"); got != "2" {
		t.Fatalf("rows = %q, want 2", got)
	}
	if got := p0Scalar(t, db, "SELECT v FROM t WHERE id=1"); got != "x" {
		t.Fatalf("row 1 = %q, want x", got)
	}
	if got := p0Scalar(t, db, "SELECT v FROM t WHERE id=2"); got != "y" {
		t.Fatalf("row 2 = %q, want y", got)
	}
}

func TestMVCCWriteWriteConflict(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'old')")

	t1 := beginTx(t, db)
	t2 := beginTx(t, db)
	txExec(t, t1, "UPDATE t SET v='first' WHERE id=1")
	txExec(t, t2, "UPDATE t SET v='second' WHERE id=1")
	if err := t1.Commit(); err != nil {
		t.Fatalf("t1 commit: %v", err)
	}
	if err := t2.Commit(); err == nil || !strings.Contains(err.Error(), "write conflict") {
		t.Fatalf("t2 commit error = %v, want write conflict", err)
	}
	if got := p0Scalar(t, db, "SELECT v FROM t WHERE id=1"); got != "first" {
		t.Fatalf("row = %q, want first", got)
	}
}

func TestMVCCSnapshotSurvivesDeleteAndInsert(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'a')")

	reader := beginTx(t, db)
	if got := txScalar(t, reader, "SELECT COUNT(*) FROM t"); got != "1" {
		t.Fatalf("initial count = %q, want 1", got)
	}

	writer := beginTx(t, db)
	txExec(t, writer, "DELETE FROM t WHERE id=1")
	txExec(t, writer, "INSERT INTO t VALUES (2, 'b')")
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}

	if got := txScalar(t, reader, "SELECT COUNT(*) FROM t"); got != "1" {
		t.Fatalf("snapshot count after delete+insert = %q, want 1", got)
	}
	if got := txScalar(t, reader, "SELECT v FROM t WHERE id=1"); got != "a" {
		t.Fatalf("snapshot row = %q, want a", got)
	}
	if got := p0Scalar(t, db, "SELECT id, v FROM t"); got != "2|b" {
		t.Fatalf("current row = %q, want 2|b", got)
	}
	_ = reader.Rollback()
}

func TestMVCCLongReaderDoesNotBlockWriter(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'old')")

	reader := beginTx(t, db)
	if got := txScalar(t, reader, "SELECT v FROM t WHERE id=1"); got != "old" {
		t.Fatalf("reader snapshot = %q, want old", got)
	}

	done := make(chan error, 1)
	go func() {
		writer, err := db.Begin()
		if err != nil {
			done <- err
			return
		}
		if _, err := writer.Exec(context.Background(), "UPDATE t SET v='new' WHERE id=1", nil); err != nil {
			done <- err
			return
		}
		done <- writer.Commit()
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("writer blocked or failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("long reader blocked a writer commit")
	}

	if got := txScalar(t, reader, "SELECT v FROM t WHERE id=1"); got != "old" {
		t.Fatalf("reader snapshot changed: %q", got)
	}
	_ = reader.Rollback()
}

func TestMVCCConcurrentInsertAndRead(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")

	const n = 60
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			tx, err := db.Begin()
			if err != nil {
				errs <- err
				return
			}
			if _, err := tx.Exec(context.Background(), "INSERT INTO t VALUES (?, ?)", []any{i, "v"}); err != nil {
				errs <- err
				return
			}
			errs <- tx.Commit()
		}(i)
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent insert: %v", err)
		}
	}
	if got := p0Scalar(t, db, "SELECT COUNT(*) FROM t"); got != "60" {
		t.Fatalf("rows = %q, want 60", got)
	}
}
