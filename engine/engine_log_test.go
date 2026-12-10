// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestLogEngineSQL(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG TABLE main.task_log (id BIGINT, level VARCHAR(8), module VARCHAR(32)) SEGMENT 64K INDEX (level) INDEX (module)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO main.task_log (id,level,module) VALUES (1,'error','auth'),(2,'info','db')", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT id,level,__seq FROM main.task_log ORDER BY __seq", nil)
	if err != nil || len(rs.Rows) != 2 || rs.Rows[0][1].S != "error" || rs.Rows[0][2].I != 1 {
		t.Fatalf("select = %+v (err %v)", rs.Rows, err)
	}
	rs, err = db.Query(ctx, "SELECT count(*) FROM main.task_log WHERE level='error'", nil)
	if err != nil || rs.Rows[0][0].I != 1 {
		t.Fatalf("where = %+v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, "UPDATE main.task_log SET level='x' WHERE id=1", nil); err == nil {
		t.Fatal("UPDATE accepted")
	}
	if _, err := db.Exec(ctx, "DELETE FROM main.task_log WHERE id=1", nil); err == nil {
		t.Fatal("DELETE accepted")
	}
	if _, err := db.Exec(ctx, "TRUNCATE LOG TABLE main.task_log", nil); err != nil {
		t.Fatal(err)
	}
	rs, _ = db.Query(ctx, "SELECT count(*) FROM main.task_log", nil)
	if rs.Rows[0][0].I != 0 {
		t.Fatalf("truncate count = %v", rs.Rows)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err = db.Query(ctx, "SELECT count(*) FROM main.task_log", nil)
	if err != nil || rs.Rows[0][0].I != 0 {
		t.Fatalf("reopen count = %+v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, "DROP LOG TABLE main.task_log", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Query(ctx, "SELECT * FROM main.task_log", nil); err == nil {
		t.Fatal("dropped log table still selectable")
	}
	if _, err := os.Stat(filepath.Join(dir, "main.lg")); err != nil {
		t.Fatal(err)
	}
}

func TestLogPersistsAndPagination(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG TABLE lg (id BIGINT, level VARCHAR(8))", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO lg (id,level) VALUES (?,?)", []any{int64(i), "info"}); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := db.Query(ctx, "SELECT id FROM lg ORDER BY __seq LIMIT 3 OFFSET 2", nil)
	if err != nil || len(rs.Rows) != 3 || rs.Rows[0][0].I != 2 {
		t.Fatalf("page = %+v (err %v)", rs.Rows, err)
	}
	rs, err = db.Query(ctx, "SELECT * FROM lg LIMIT 1", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range rs.Columns {
		if c == "__seq" || c == "__timestamp" {
			t.Fatalf("hidden column leaked: %v", rs.Columns)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err = db.Query(ctx, "SELECT count(*) FROM lg", nil)
	if err != nil || rs.Rows[0][0].I != 10 {
		t.Fatalf("persist count = %+v (err %v)", rs.Rows, err)
	}
}

func TestLogSegmentsAndPrunedScan(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG TABLE seg (id BIGINT) SEGMENT 2", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO seg (id) VALUES (?)", []any{int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	eng, err := db.LogEngine()
	if err != nil {
		t.Fatal(err)
	}
	rows, ok := eng.Rows("seg")
	if !ok || len(rows) != 10 {
		t.Fatalf("rows = %d", len(rows))
	}
	tbl := eng.tables["seg"]
	if len(tbl.Segments) != 5 || tbl.Segments[0].Count != 2 || tbl.Segments[4].StartIndex != 8 {
		t.Fatalf("segments = %+v", tbl.Segments)
	}
	got, err := eng.Scan("seg", rows[6].Timestamp, rows[7].Timestamp, 0)
	if err != nil || len(got) != 2 || got[0].Seq != rows[6].Seq {
		t.Fatalf("scan = %+v (err %v)", got, err)
	}
	got, _ = eng.Scan("seg", rows[6].Timestamp, 0, 1)
	if len(got) != 1 || got[0].Seq != rows[6].Seq {
		t.Fatalf("scan limit = %+v", got)
	}
}

func TestLogRotateAndChain(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG TABLE audit (id BIGINT, level VARCHAR(8))", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO audit (id,level) VALUES (?,?)", []any{int64(i), "info"}); err != nil {
			t.Fatal(err)
		}
	}
	tomorrow := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if _, err := db.Exec(ctx, "ROTATE LOG TABLE audit BEFORE '"+tomorrow+"'", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT count(*) FROM audit", nil)
	if err != nil || rs.Rows[0][0].I != 3 {
		t.Fatalf("chain count = %+v (err %v)", rs.Rows, err)
	}
	if got := db.LogArchives("audit"); len(got) != 1 || got[0].Archive != "audit_"+time.Now().AddDate(0, 0, 1).Format("20060102") {
		t.Fatalf("master archives = %+v", got)
	}
	archive := "audit_" + time.Now().AddDate(0, 0, 1).Format("20060102")
	rs, err = db.Query(ctx, "SELECT count(*) FROM "+archive, nil)
	if err != nil || rs.Rows[0][0].I != 3 {
		t.Fatalf("archive count = %+v (err %v)", rs.Rows, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ctx, "TRUNCATE LOG TABLE audit", nil); err != nil {
		t.Fatal(err)
	}
	rs, qerr := db.Query(ctx, "SELECT count(*) FROM audit", nil)
	if qerr != nil {
		t.Fatal(qerr)
	}
	if rs.Rows[0][0].I != 0 {
		t.Fatalf("truncate chain = %+v", rs.Rows)
	}
	if _, err := db.Query(ctx, "SELECT * FROM "+archive, nil); err == nil {
		t.Fatal("archive survived truncate")
	}
}

func TestLogRotateCrossSpace(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG SPACE archive PAGE 8192", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE LOG TABLE xs (id BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO xs (id) VALUES (?)", []any{int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	day := time.Now().AddDate(0, 0, 1)
	if _, err := db.Exec(ctx, "ROTATE LOG TABLE xs BEFORE '"+day.Format("2006-01-02")+"' IN LOG SPACE archive", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "ROTATE LOG TABLE xs BEFORE '"+day.Format("2006-01-02")+"' IN LOG SPACE archive", nil); err != nil {
		t.Fatalf("idempotent rotate: %v", err)
	}
	archives := db.LogArchives("xs")
	if len(archives) != 1 || archives[0].Space != "archive" || archives[0].File != "archive.lg" {
		t.Fatalf("archives = %+v", archives)
	}
	if _, err := os.Stat(filepath.Join(dir, "archive.lg")); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT count(*) FROM xs", nil)
	if err != nil || rs.Rows[0][0].I != 4 {
		t.Fatalf("chain = %+v (err %v)", rs.Rows, err)
	}
	rs, err = db.Query(ctx, "SELECT count(*) FROM "+archives[0].Archive, nil)
	if err != nil || rs.Rows[0][0].I != 4 {
		t.Fatalf("archive = %+v (err %v)", rs.Rows, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(ctx, "TRUNCATE LOG TABLE xs", nil); err != nil {
		t.Fatal(err)
	}
	if len(db.LogArchives("xs")) != 0 {
		t.Fatalf("archives survived truncate")
	}
	if _, err := db.Query(ctx, "SELECT * FROM "+archives[0].Archive, nil); err == nil {
		t.Fatal("archive table survived truncate")
	}
}

func TestLogScanSQL(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG TABLE scanlog (id BIGINT) SEGMENT 2", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO scanlog (id) VALUES (?)", []any{int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := db.Query(ctx, "LOG SCAN scanlog LIMIT 2 OFFSET 1", nil)
	if err != nil || len(rs.Rows) != 2 || rs.Rows[0][0].I != 1 {
		t.Fatalf("scan = %+v (err %v)", rs.Rows, err)
	}
	eng, _ := db.LogEngine()
	all, _ := eng.Scan("scanlog", 0, 0, 0)
	rs, err = db.Query(ctx, "LOG SCAN scanlog FROM "+strconv.FormatInt(all[2].Timestamp, 10)+" TO "+strconv.FormatInt(all[3].Timestamp, 10), nil)
	if err != nil || len(rs.Rows) != 2 {
		t.Fatalf("range scan = %+v (err %v)", rs.Rows, err)
	}
}

func TestLogSelectPushdown(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG TABLE push (id BIGINT) SEGMENT 2", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO push (id) VALUES (?)", []any{int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := db.Query(ctx, "SELECT id FROM push WHERE __timestamp >= 0 ORDER BY __seq LIMIT 2", nil)
	if err != nil || len(rs.Rows) != 2 || rs.Rows[0][0].I != 0 {
		t.Fatalf("pushdown = %+v (err %v)", rs.Rows, err)
	}
	rs, err = db.Query(ctx, "SELECT count(*) FROM push WHERE id >= 3", nil)
	if err != nil || rs.Rows[0][0].I != 3 {
		t.Fatalf("fallback = %+v (err %v)", rs.Rows, err)
	}
}
