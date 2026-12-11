// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func logSourceRows(t *testing.T, db *DB, table string) int {
	t.Helper()
	eng := db.logEngineIfExists()
	if eng == nil {
		t.Fatal("log engine missing")
	}
	rows, ok := eng.Rows(table)
	if !ok {
		t.Fatalf("LOG table %q missing", table)
	}
	return len(rows)
}

func insertLogRows(t *testing.T, db *DB, table string, n int) {
	t.Helper()
	ctx := context.Background()
	for i := 1; i <= n; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO "+table+" (id) VALUES (?)", []any{int64(i)}); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
}

func TestLogRotateChunkedSameFile(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG TABLE ct (id BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
	insertLogRows(t, db, "ct", 2000)
	day := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if _, err := db.Exec(ctx, "ROTATE LOG TABLE ct BEFORE '"+day+"'", nil); err != nil {
		t.Fatal(err)
	}
	archives := db.LogArchives("ct")
	if len(archives) != 1 {
		t.Fatalf("archives = %+v", archives)
	}
	archive := archives[0].Archive
	if got := countRows(t, db, "SELECT id FROM "+archive); got != 2000 {
		t.Fatalf("archive rows = %d", got)
	}
	if got := logSourceRows(t, db, "ct"); got != 0 {
		t.Fatalf("source rows = %d", got)
	}
	// A second rotate for the same cutoff is a no-op prune.
	res, err := db.Exec(ctx, "ROTATE LOG TABLE ct BEFORE '"+day+"'", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.RowsAffected != 0 {
		t.Fatalf("second rotate moved %d", res.RowsAffected)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if got := countRows(t, db2, "SELECT id FROM "+archive); got != 2000 {
		t.Fatalf("archive rows after reopen = %d", got)
	}
}

func TestLogRotateResumesPartialChunk(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG TABLE rt (id BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
	insertLogRows(t, db, "rt", 100)
	day := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	dayTime, err := time.ParseInLocation("2006-01-02", day, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := dayTime.UnixNano()
	archive := "rt_" + dayTime.Format("20060102")

	eng := db.logEngineIfExists()
	if eng == nil {
		t.Fatal("log engine missing")
	}
	rows, _ := eng.Rows("rt")
	var moved []logRow
	for _, r := range rows {
		if r.Timestamp < cutoff {
			moved = append(moved, r)
		}
	}
	if len(moved) != 100 {
		t.Fatalf("moved rows = %d", len(moved))
	}
	eng.mu.Lock()
	segRows := eng.tables["rt"].SegmentRows
	payload, err := encodeLogRotateChunk("rt", archive, cutoff, segRows, 0, false, moved[:40])
	if err == nil {
		err = eng.appendFrameLocked(logOpRotateChunk, payload)
	}
	eng.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crash: only the first chunk reached the file.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if got := countRows(t, db2, "SELECT id FROM "+archive); got != 40 {
		t.Fatalf("partial archive rows = %d", got)
	}
	if _, err := db2.Exec(ctx, "ROTATE LOG TABLE rt BEFORE '"+day+"'", nil); err != nil {
		t.Fatalf("resume rotate: %v", err)
	}
	if got := countRows(t, db2, "SELECT id FROM "+archive); got != 100 {
		t.Fatalf("archive rows after resume = %d", got)
	}
	if got := logSourceRows(t, db2, "rt"); got != 0 {
		t.Fatalf("source rows after resume = %d", got)
	}
}

func TestLogRotateCrossSpaceBatched(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE LOG SPACE cs PAGE 8192",
		"CREATE LOG TABLE xt (id BIGINT)",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	insertLogRows(t, db, "xt", 2000)
	day := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if _, err := db.Exec(ctx, "ROTATE LOG TABLE xt BEFORE '"+day+"' IN LOG SPACE cs", nil); err != nil {
		t.Fatal(err)
	}
	archives := db.LogArchives("xt")
	if len(archives) != 1 || archives[0].Space != "cs" {
		t.Fatalf("archives = %+v", archives)
	}
	archive := archives[0].Archive
	if got := countRows(t, db, "SELECT id FROM "+archive); got != 2000 {
		t.Fatalf("archive rows = %d", got)
	}
	ae, err := db.logEngineAt(filepath.Join(dir, archives[0].File))
	if err != nil {
		t.Fatal(err)
	}
	rows, ok := ae.Rows(archive)
	if !ok || len(rows) != 2000 {
		t.Fatalf("archive engine rows = %d ok=%v", len(rows), ok)
	}
	if rows[0].Seq != 1 || rows[0].Timestamp <= 0 {
		t.Fatalf("archive first row lost identity: %+v", rows[0])
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if got := countRows(t, db2, "SELECT id FROM "+archive); got != 2000 {
		t.Fatalf("archive rows after reopen = %d", got)
	}
	if got := logSourceRows(t, db2, "xt"); got != 0 {
		t.Fatalf("source rows after reopen = %d", got)
	}
}
