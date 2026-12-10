// SPDX-License-Identifier: MIT

package engine

import (
	"path/filepath"
	"testing"
)

func seedCompactDocs(t *testing.T, j *jsonEngine, n int) []uint64 {
	t.Helper()
	payloads := make([][]byte, 0, n)
	for i := 1; i <= n; i++ {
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
	return ids
}

// TestJSONCompactRebuildsTrees checks Compact rebuilds doc + index trees from
// live documents after heavy deletions.
func TestJSONCompactRebuildsTrees(t *testing.T) {
	j, _ := openTestJSONEngine(t)
	defer j.Close()
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	ids := seedCompactDocs(t, j, 100)
	if err := j.CreateIndex("c", "i_n", "$.n", false); err != nil {
		t.Fatal(err)
	}
	deleted, err := j.DeleteDocuments("c", ids[:80], 0)
	if err != nil || len(deleted) != 80 {
		t.Fatalf("delete = %v (err %v)", deleted, err)
	}
	c, _ := j.Collection("c")
	if c.dirtyDeletes != 80 {
		t.Fatalf("dirtyDeletes = %d", c.dirtyDeletes)
	}
	if err := j.Compact(); err != nil {
		t.Fatal(err)
	}
	if c.dirtyDeletes != 0 {
		t.Fatalf("dirtyDeletes after compact = %d", c.dirtyDeletes)
	}
	for i := 81; i <= 100; i++ {
		if _, _, err := j.GetDocument("c", uint64(i)); err != nil {
			t.Fatalf("doc %d after compact: %v", i, err)
		}
	}
	if ids, err := j.LookupIndex("c", "i_n", jsonIntNode(90)); err != nil || len(ids) != 1 || ids[0] != 90 {
		t.Fatalf("index after compact = %v (err %v)", ids, err)
	}
	if ids, _ := j.LookupIndex("c", "i_n", jsonIntNode(5)); len(ids) != 0 {
		t.Fatalf("deleted value still indexed: %v", ids)
	}
}

// TestJSONCloseCompactsDeletionHeavy checks Close triggers compaction after
// enough deletions and the database reopens consistently.
func TestJSONCloseCompactsDeletionHeavy(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	ids := seedCompactDocs(t, j, 100)
	if err := j.CreateIndex("c", "i_n", "$.n", false); err != nil {
		t.Fatal(err)
	}
	if _, err := j.DeleteDocuments("c", ids[:80], 0); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil { // compactOnClose
		t.Fatal(err)
	}
	j, err := openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	count := 0
	if err := j.ScanDocuments("c", func(uint64, uint64, []byte) error { count++; return nil }); err != nil || count != 20 {
		t.Fatalf("documents after reopen = %d (err %v)", count, err)
	}
	if ids, err := j.LookupIndex("c", "i_n", jsonIntNode(95)); err != nil || len(ids) != 1 || ids[0] != 95 {
		t.Fatalf("index after reopen = %v (err %v)", ids, err)
	}
}

// TestJSONCompactTruncatesTail checks VACUUM-style Compact returns trailing
// free pages to the OS (not just the free bitmap).
func TestJSONCompactTruncatesTail(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	payload := []byte("{\"k\":\"0123456789\"}")
	payloads := make([][]byte, 1000)
	for i := range payloads {
		payloads[i] = payload
	}
	ids, err := j.InsertDocuments("c", payloads)
	if err != nil {
		t.Fatal(err)
	}
	sizeBefore := fileSize(t, filepath.Join(dir, "main.jb"))
	if _, err := j.DeleteDocuments("c", ids, 0); err != nil {
		t.Fatal(err)
	}
	sizeDeleted := fileSize(t, filepath.Join(dir, "main.jb"))
	if err := j.Compact(); err != nil {
		t.Fatal(err)
	}
	sizeCompacted := fileSize(t, filepath.Join(dir, "main.jb"))
	if sizeCompacted >= sizeDeleted/2 {
		t.Fatalf("compact did not truncate: before=%d deleted=%d compacted=%d", sizeBefore, sizeDeleted, sizeCompacted)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if _, err := j.InsertDocuments("c", payloads[:10]); err != nil {
		t.Fatalf("insert after truncate: %v", err)
	}
	if got := fileSize(t, filepath.Join(dir, "main.jb")); got > sizeCompacted+32*int64(pageSize) {
		t.Fatalf("file grew unexpectedly after truncate: %d -> %d", sizeCompacted, got)
	}
}
