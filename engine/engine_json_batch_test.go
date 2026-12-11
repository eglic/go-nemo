// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"path/filepath"
	"testing"
)

// TestJSONEngineBatch covers the batch APIs: one commit for many documents.
func TestJSONEngineBatch(t *testing.T) {
	j, _ := openTestJSONEngine(t)
	defer j.Close()
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	payloads := make([][]byte, 0, 5)
	for i := 1; i <= 5; i++ {
		doc, err := encodeJSONDocument(jsonTestNode(t, `{"n":`+intToString(i)+`}`))
		if err != nil {
			t.Fatal(err)
		}
		payloads = append(payloads, doc)
	}
	ids, err := j.InsertDocuments("c", payloads)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 5 || ids[0] != 1 || ids[4] != 5 {
		t.Fatalf("batch ids = %v", ids)
	}
	// 批量更新：原地补丁路径（顶层标量）
	updates := []jsonDocUpdate{
		{ID: ids[0], Sets: map[string]*jsonNode{"n": jsonIntNode(10)}},
		{ID: ids[1], Sets: map[string]*jsonNode{"n": jsonIntNode(11)}},
		{ID: ids[2], Sets: map[string]*jsonNode{"n": jsonIntNode(12)}, ExpectedVersion: 99}, // CAS miss
	}
	applied, err := j.UpdateDocuments("c", updates)
	if err != nil || !applied[0] || !applied[1] || applied[2] {
		t.Fatalf("batch update applied = %v (err %v)", applied, err)
	}
	for i, want := range []int64{10, 11, 3} {
		payload, _, err := j.GetDocument("c", ids[i])
		if err != nil {
			t.Fatal(err)
		}
		doc, err := decodeJSONDocument(payload)
		if err != nil {
			t.Fatal(err)
		}
		if got := jsonFieldFor(t, doc, "n").i; got != want {
			t.Fatalf("doc %d n = %d, want %d", i+1, got, want)
		}
	}
	deleted, err := j.DeleteDocuments("c", []uint64{ids[0], ids[1], 999}, 0)
	if err != nil || !deleted[0] || !deleted[1] || deleted[2] {
		t.Fatalf("batch delete = %v (err %v)", deleted, err)
	}
	count := 0
	if err := j.ScanDocuments("c", func(uint64, uint64, []byte) error { count++; return nil }); err != nil || count != 3 {
		t.Fatalf("count after batch delete = %d (err %v)", count, err)
	}
}

// TestJSONSQLBatchRows checks multi-row DML takes the batch path end to end.
func TestJSONSQLBatchRows(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	res, err := db.Exec(ctx, `INSERT INTO c(id, $) VALUES
		(1, '{"id":1,"n":1}'),
		(2, '{"id":2,"n":2}'),
		(3, '{"id":3,"n":3}')`, nil)
	if err != nil || res.RowsAffected != 3 {
		t.Fatalf("batch insert = %+v (err %v)", res, err)
	}
	res, err = db.Exec(ctx, `UPDATE c SET id = id + 10 WHERE id > 1`, nil)
	if err != nil || res.RowsAffected != 2 {
		t.Fatalf("batch update = %+v (err %v)", res, err)
	}
	rs, err := db.Query(ctx, "SELECT __id, id FROM c ORDER BY __id", nil)
	if err != nil || len(rs.Rows) != 3 {
		t.Fatalf("rows = %v (err %v)", rs.Rows, err)
	}
	if rs.Rows[1][1].I != 12 || rs.Rows[2][1].I != 13 {
		t.Fatalf("batch update values = %v", rs.Rows)
	}
	res, err = db.Exec(ctx, `DELETE FROM c WHERE id > 10`, nil)
	if err != nil || res.RowsAffected != 2 {
		t.Fatalf("batch delete = %+v (err %v)", res, err)
	}
}

func intToString(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(b[pos:])
}

// TestJSONWALTruncation checks closed WAL segments are dropped after each
// commit (data pages are fsynced by then), including forced rotations.
func TestJSONWALTruncation(t *testing.T) {
	old := walMaxSegmentSize
	walMaxSegmentSize = 8 << 10
	defer func() { walMaxSegmentSize = old }()

	j, dir := openTestJSONEngine(t)
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 10; i++ {
		payload, err := encodeJSONDocument(jsonTestNode(t, `{"n":`+intToString(i)+`}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := j.NewDocument("c", payload); err != nil {
			t.Fatal(err)
		}
		segs, err := filepath.Glob(filepath.Join(dir, "wal", "J*.wal"))
		if err != nil {
			t.Fatal(err)
		}
		if len(segs) != 1 {
			t.Fatalf("after commit %d: %d J segments left (%v)", i, len(segs), segs)
		}
	}
	// 恢复原阈值后重开，数据仍可读（此前的段已被数据文件 checkpoint 取代）
	walMaxSegmentSize = old
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err := openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	for i := uint64(1); i <= 10; i++ {
		if _, _, err := j.GetDocument("c", i); err != nil {
			t.Fatalf("doc %d after reopen: %v", i, err)
		}
	}
}
