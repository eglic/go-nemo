// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEngineCatalog(t *testing.T) {
	db := semDB(t)
	semMustExec(t, db, "CREATE TABLE api (id INTEGER PRIMARY KEY, v VARCHAR(1024) NOT NULL)")
	semMustExec(t, db, "CREATE UNIQUE INDEX api_v ON api(v)")
	semMustExec(t, db, "CREATE VIEW api_view AS SELECT id FROM api")
	c, err := db.Catalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Tables) != 1 || c.Tables[0].Name != "api" || len(c.Tables[0].Columns) != 2 {
		t.Fatalf("tables = %+v", c.Tables)
	}
	if !c.Tables[0].Columns[0].PrimaryKey || c.Tables[0].Columns[1].Nullable {
		t.Fatalf("column metadata = %+v", c.Tables[0].Columns)
	}
	if len(c.Indexes) != 1 || !c.Indexes[0].Unique {
		t.Fatalf("indexes = %+v", c.Indexes)
	}
	if c.Views["api_view"] == "" {
		t.Fatalf("views = %+v", c.Views)
	}
	// The snapshot must be independent of the catalog.
	c.Tables[0].Columns[0].Name = "mutated"
	c2, err := db.Catalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c2.Tables[0].Columns[0].Name != "id" {
		t.Fatal("Catalog returned a live reference")
	}
}

func TestEngineScan(t *testing.T) {
	db := semDB(t)
	semMustExec(t, db, "CREATE TABLE sc (id INTEGER, v VARCHAR(1024))")
	semMustExec(t, db, "INSERT INTO sc VALUES (1, 'a'), (2, 'b')")
	sc, err := db.Scan(context.Background(), "sc")
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()
	row, err := sc.Next()
	if err != nil {
		t.Fatal(err)
	}
	row[0].I = 99
	row[1].S = "mutated"
	next, err := sc.Next()
	if err != nil {
		t.Fatal(err)
	}
	if got := semScalar(t, db, "SELECT id FROM sc WHERE id = 1"); got != "1" {
		t.Fatalf("engine row was mutated through Scan: %q", got)
	}
	if next[0].I != 2 {
		t.Fatalf("second row = %+v", next)
	}
	ctx, cancel := context.WithCancel(context.Background())
	sc2, err := db.Scan(ctx, "sc")
	if err != nil {
		t.Fatal(err)
	}
	defer sc2.Close()
	cancel()
	if _, err := sc2.Next(); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled scan error = %v", err)
	}
}

func TestEngineInsertRows(t *testing.T) {
	db := semDB(t)
	semMustExec(t, db, "CREATE TABLE ir (id INTEGER PRIMARY KEY, v VARCHAR(1024) NOT NULL)")
	res, err := db.InsertRows(context.Background(), "ir", []string{"id", "v"}, []Row{
		{IntValue(1), StringValue("a")},
		{IntValue(2), StringValue("b")},
	})
	if err != nil || res.RowsAffected != 2 {
		t.Fatalf("InsertRows = %d, %v", res.RowsAffected, err)
	}
	if _, err := db.InsertRows(context.Background(), "ir", []string{"id", "v"}, []Row{
		{IntValue(3), StringValue("c")},
		{IntValue(1), StringValue("dup")},
	}); !errors.Is(err, ErrConstraint) {
		t.Fatalf("conflict error = %v, want ErrConstraint", err)
	}
	if got := semScalar(t, db, "SELECT COUNT(*) FROM ir"); got != "2" {
		t.Fatalf("partial batch was applied: %q", got)
	}
	_, err = db.InsertRows(context.Background(), "missing", nil, []Row{{IntValue(1)}})
	if ErrorKindOf(err) != ErrorNotFound {
		t.Fatalf("missing table kind = %v, err = %v", ErrorKindOf(err), err)
	}
}

func TestSplitStatements(t *testing.T) {
	sql := "CREATE TABLE s (v VARCHAR(1024)); -- comment with ;\n" +
		"INSERT INTO s VALUES ('a;b'); /* block ; */\n" +
		"SELECT v FROM s WHERE v = $$x;y$$;"
	parts, err := SplitStatements(sql)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 3 {
		t.Fatalf("statements = %q", parts)
	}
	if !strings.Contains(parts[1], "'a;b'") || !strings.Contains(parts[2], "$$x;y$$") {
		t.Fatalf("statement split inside a literal: %q", parts)
	}
}

func TestContentVersionAndSystemVariables(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	initial := db.ContentVersion()
	semMustExec(t, db, "CREATE TABLE cv (id INTEGER)")
	semMustExec(t, db, "INSERT INTO cv VALUES (1)")
	if db.ContentVersion() <= initial {
		t.Fatalf("content version did not advance: %d -> %d", initial, db.ContentVersion())
	}
	committed := db.ContentVersion()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), "INSERT INTO cv VALUES (2)", nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if db.ContentVersion() != committed {
		t.Fatalf("rollback advanced version: %d -> %d", committed, db.ContentVersion())
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	if db.ContentVersion() != committed {
		t.Fatalf("checkpoint advanced version: %d -> %d", committed, db.ContentVersion())
	}
	if got := semScalar(t, db, "SELECT @@content_version"); got != itoa(db.ContentVersion()) {
		t.Fatalf("@@content_version = %q, want %d", got, db.ContentVersion())
	}
	if got := semScalar(t, db, "SELECT @@engine_version"); !strings.Contains(got, "nemo/") {
		t.Fatalf("@@engine_version = %q", got)
	}
	if got := semScalar(t, db, "SELECT @@database_name"); got == "" {
		t.Fatal("@@database_name is empty")
	}
	if got := semScalar(t, db, "SELECT @@database_path"); got == "" {
		t.Fatal("@@database_path is empty")
	}
	if got := semScalar(t, db, "SELECT @@database_date"); got == "" {
		t.Fatal("@@database_date is empty")
	}
	if got := semScalar(t, db, "SELECT @@database_size"); got == "" {
		t.Fatal("@@database_size is empty")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.ContentVersion() != committed {
		t.Fatalf("version after reopen = %d, want %d", reopened.ContentVersion(), committed)
	}
}

func TestReadOnlyAndLockOptions(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	semMustExec(t, db, "CREATE TABLE ro (id INTEGER)")
	semMustExec(t, db, "INSERT INTO ro VALUES (7)")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := OpenWithOptions(dir, OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if got := semScalar(t, ro, "SELECT id FROM ro"); got != "7" {
		t.Fatalf("read-only query = %q", got)
	}
	if _, err := ro.Exec(context.Background(), "INSERT INTO ro VALUES (8)", nil); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only Exec error = %v", err)
	}
	if _, err := ro.Begin(); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only Begin error = %v", err)
	}
	if err := ro.Checkpoint(); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only Checkpoint error = %v", err)
	}
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}

	locked, err := OpenWithOptions(dir, OpenOptions{Lock: true})
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Close()
	_, err = OpenWithOptions(dir, OpenOptions{Lock: true})
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock error = %v", err)
	}
}

func TestReadOnlyRejectsUnappliedWAL(t *testing.T) {
	src := t.TempDir()
	db, err := Open(src)
	if err != nil {
		t.Fatal(err)
	}
	semMustExec(t, db, "CREATE TABLE wal (id INTEGER)")
	semMustExec(t, db, "INSERT INTO wal VALUES (1)")
	// Copy while the write handle is still open: the WAL has committed
	// records that have not been checkpointed into main.nm.
	dst := t.TempDir()
	copyDirForTest(t, src, dst)
	_, err = OpenWithOptions(dst, OpenOptions{ReadOnly: true})
	if !errors.Is(err, ErrNeedsRecovery) {
		t.Fatalf("read-only open with unapplied WAL: %v", err)
	}
	_ = db.Close()
}

func copyDirForTest(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == "lock" {
			continue
		}
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := os.MkdirAll(to, 0o755); err != nil {
				t.Fatal(err)
			}
			copyDirForTest(t, from, to)
			continue
		}
		b, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func itoa(v uint64) string {
	if v == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}

func TestOpenTakesExclusiveLockByDefault(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("second open error = %v, want ErrLocked", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen after close: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}
