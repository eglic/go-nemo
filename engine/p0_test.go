// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func p0DB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func p0Exec(t *testing.T, db *DB, sql string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), sql, nil); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func p0Scalar(t *testing.T, db *DB, sql string) string {
	t.Helper()
	rs, err := db.Query(context.Background(), sql, nil)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	if len(rs.Rows) == 0 {
		return ""
	}
	var parts []string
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

func TestP0UpdateRollback(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'old')")
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), "UPDATE t SET v='new' WHERE id=1", nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := p0Scalar(t, db, "SELECT v FROM t WHERE id=1"); got != "old" {
		t.Fatalf("after UPDATE rollback = %q, want old", got)
	}
}

func TestP0UpdateDirtyRead(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'old')")
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), "UPDATE t SET v='new' WHERE id=1", nil); err != nil {
		t.Fatal(err)
	}
	if got := p0Scalar(t, db, "SELECT v FROM t WHERE id=1"); got != "old" {
		t.Fatalf("dirty read = %q, want old", got)
	}
	_ = tx.Rollback()
}

func TestP0DeleteRollback(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER)")
	p0Exec(t, db, "INSERT INTO t VALUES (1)")
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), "DELETE FROM t WHERE id=1", nil); err != nil {
		t.Fatal(err)
	}
	if got := p0Scalar(t, db, "SELECT COUNT(*) FROM t"); got != "1" {
		t.Fatalf("dirty delete = %q, want 1", got)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := p0Scalar(t, db, "SELECT COUNT(*) FROM t"); got != "1" {
		t.Fatalf("after DELETE rollback = %q, want 1", got)
	}
}

func TestP0MultiRowInsertAtomic(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER PRIMARY KEY, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'a')")
	_, err := db.Exec(context.Background(), "INSERT INTO t VALUES (2, 'b'), (1, 'dup')", nil)
	if err == nil {
		t.Fatal("multi-row insert with conflicting second row was accepted")
	}
	if got := p0Scalar(t, db, "SELECT COUNT(*) FROM t"); got != "1" {
		t.Fatalf("partial insert left %s rows, want 1", got)
	}
}

func TestP0DeleteLimitRejected(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER)")
	p0Exec(t, db, "INSERT INTO t VALUES (1)")
	p0Exec(t, db, "INSERT INTO t VALUES (2)")
	if _, err := db.Exec(context.Background(), "DELETE FROM t LIMIT 1", nil); err == nil {
		t.Fatal("DELETE ... LIMIT was silently accepted")
	}
	if got := p0Scalar(t, db, "SELECT COUNT(*) FROM t"); got != "2" {
		t.Fatalf("rows after rejected DELETE = %q, want 2", got)
	}
}

func TestP0SubstrNoPanic(t *testing.T) {
	db := p0DB(t)
	if got := p0Scalar(t, db, "SELECT substr('abcdef', 2, 3)"); got != "bcd" {
		t.Fatalf("substr = %q, want bcd", got)
	}
}

func TestP0TransactionIDNoCrashWithAutocommit(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER)")
	p0Exec(t, db, "INSERT INTO t VALUES (1)")
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if tx.id == 0 {
		t.Fatal("transaction id 0 is reserved")
	}
	if _, err := tx.Exec(context.Background(), "INSERT INTO t VALUES (2)", nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := p0Scalar(t, db, "SELECT COUNT(*) FROM t"); got != "1" {
		t.Fatalf("rows = %q, want 1", got)
	}
}

func TestP0ConcurrentAutoIncAndFlushNoDeadlock(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT, v VARCHAR(1024))")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 30; i++ {
			_ = db.Flush()
		}
	}()
	for i := 0; i < 30; i++ {
		if _, err := db.Exec(context.Background(), fmt.Sprintf("INSERT INTO t (v) VALUES ('v%d')", i), nil); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock: concurrent AUTOINCREMENT insert and Flush did not finish")
	}
}

func TestP0ConcurrentReadWriteNoRace(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	for i := 0; i < 20; i++ {
		p0Exec(t, db, fmt.Sprintf("INSERT INTO t VALUES (%d, 'v')", i))
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			if _, err := db.Query(context.Background(), "SELECT id, v FROM t", nil); err != nil {
				t.Errorf("query: %v", err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			if _, err := db.Exec(context.Background(), "UPDATE t SET v='x' WHERE id=1", nil); err != nil {
				t.Errorf("update: %v", err)
				return
			}
		}
	}()
	wg.Wait()
}

func TestP0TruncatedWALTailTolerated(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	p0Exec(t, db, "CREATE TABLE t (id INTEGER)")
	p0Exec(t, db, "INSERT INTO t VALUES (1)")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	seg := filepath.Join(dir, "wal", "N00000001.wal")
	b, err := os.ReadFile(seg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(seg, append(b, []byte{0x41, 0x42, 0x43}...), 0o644); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("open with truncated WAL tail: %v", err)
	}
	defer reopened.Close()
	if got := p0Scalar(t, reopened, "SELECT COUNT(*) FROM t"); got != "1" {
		t.Fatalf("rows = %q, want 1", got)
	}
}

func TestP0HeaderPageIsWALLogged(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p0Exec(t, db, "CREATE TABLE t (id INTEGER)")
	p0Exec(t, db, "INSERT INTO t VALUES (1)")
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	seg := filepath.Join(dir, "wal", "N00000001.wal")
	b, err := os.ReadFile(seg)
	if err != nil {
		t.Fatal(err)
	}
	// A page-write record for page id 0 must exist after a Flush.
	found := false
	for off := walSegHeaderSize; off+walRecHeaderSize <= len(b); {
		r, size, err := parseWalRecord(b[off:])
		if err != nil {
			break
		}
		if r.Type == walTypePageWrite && len(r.Payload) >= 20 {
			if getU64(r.Payload, 8) == 0 {
				found = true
			}
		}
		off += size
	}
	if !found {
		t.Fatal("database header page (id 0) was not logged to WAL")
	}
	_ = db.Close()
}

func TestP0SavepointUpdateRollback(t *testing.T) {
	db := p0DB(t)
	p0Exec(t, db, "CREATE TABLE t (id INTEGER, v VARCHAR(1024))")
	p0Exec(t, db, "INSERT INTO t VALUES (1, 'old')")
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Savepoint("sp1"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), "UPDATE t SET v='new' WHERE id=1", nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.RollbackTo("sp1"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := p0Scalar(t, db, "SELECT v FROM t WHERE id=1"); got != "old" {
		t.Fatalf("after savepoint rollback = %q, want old", got)
	}
}
