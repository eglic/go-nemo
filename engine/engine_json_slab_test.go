// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJSONSlabBucketSequence(t *testing.T) {
	cases := map[int][]int{
		512:  {64, 128, 256},
		1024: {64, 128, 256, 512},
		1536: {64, 96, 192, 384, 768},
		2048: {64, 128, 256, 512, 1024},
		8192: {64, 128, 256, 512, 1024, 2048, 4096},
	}
	for pageSize, want := range cases {
		got := jsonSlabBuckets(pageSize)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("buckets(%d) = %v, want %v", pageSize, got, want)
		}
		for _, b := range got {
			if b < jsonSlabMinBucket {
				t.Fatalf("bucket %d below minimum", b)
			}
		}
	}
	if b, ok := jsonSlabBucketFor(114, 1536); !ok || b != 192 {
		t.Fatalf("bucket for 114 = %d,%v", b, ok)
	}
	if b, ok := jsonSlabBucketFor(52, 1536); !ok || b != 64 {
		t.Fatalf("bucket for 52 = %d,%v", b, ok)
	}
	if _, ok := jsonSlabBucketFor(jsonSlabBlockCapacity(768)+1, 1536); ok {
		t.Fatal("oversized document got a slab bucket")
	}
}

func TestJSONSlabPageRoundTrip(t *testing.T) {
	page := newPage(1536)
	if err := initJSONSlabPage(page, 192); err != nil {
		t.Fatal(err)
	}
	if slots := jsonSlabSlots(1536, 192); slots != 7 {
		t.Fatalf("slots = %d", slots)
	}
	payload := []byte("hello slab")
	if err := writeJSONSlabBlock(page, 192, 3, 42, payload); err != nil {
		t.Fatal(err)
	}
	got, ok, err := readJSONSlabBlock(page, 192, 3, 42)
	if err != nil || !ok || string(got) != string(payload) {
		t.Fatalf("read = %q ok=%v err=%v", got, ok, err)
	}
	if _, ok, _ := readJSONSlabBlock(page, 192, 3, 7); ok {
		t.Fatal("block matched the wrong document")
	}
	if _, ok, _ := readJSONSlabBlock(page, 192, 2, 42); ok {
		t.Fatal("empty slot matched")
	}
}

func TestJSONSlabEnginePacking(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	const n = 100
	payloads := make([][]byte, n)
	for i := range payloads {
		node := jsonTestNode(t, fmt.Sprintf(`{"id":%d,"status":"active","n":%d}`, i, i))
		data, err := encodeJSONDocument(node)
		if err != nil {
			t.Fatal(err)
		}
		payloads[i] = data
	}
	ids, err := j.InsertDocuments("c", payloads)
	if err != nil {
		t.Fatal(err)
	}
	size := fileSize(t, filepath.Join(dir, "main.jb"))
	// One page per document would be >150KB; shared slab pages must stay far below.
	if size > int64(n)*int64(jsonDefaultPageSize)/3 {
		t.Fatalf("slab packing too weak: %d bytes for %d docs", size, n)
	}
	for i, id := range ids {
		got, _, err := j.GetDocument("c", id)
		if err != nil {
			t.Fatalf("get %d: %v", i, err)
		}
		if string(got) != string(payloads[i]) {
			t.Fatalf("doc %d payload changed", i)
		}
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	for i, id := range ids {
		got, _, err := j.GetDocument("c", id)
		if err != nil || string(got) != string(payloads[i]) {
			t.Fatalf("after reopen doc %d: err=%v", i, err)
		}
	}
	// Delete half: blocks return to the free list, and re-inserting reuses pages.
	if _, err := j.DeleteDocuments("c", ids[:50], 0); err != nil {
		t.Fatal(err)
	}
	before := fileSize(t, filepath.Join(dir, "main.jb"))
	if _, err := j.InsertDocuments("c", payloads[:50]); err != nil {
		t.Fatal(err)
	}
	if after := fileSize(t, filepath.Join(dir, "main.jb")); after > before+2*int64(jsonDefaultPageSize) {
		t.Fatalf("slab free blocks not reused: %d -> %d", before, after)
	}
}

func TestJSONSlabPatchStaysInPlace(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	defer j.Close()
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	node := jsonTestNode(t, `{"id":1,"status":"active"}`)
	data, err := encodeJSONDocument(node)
	if err != nil {
		t.Fatal(err)
	}
	id, err := j.NewDocument("c", data)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := j.Collection("c")
	before, err := j.lookupRef(c, id)
	if err != nil || !before.slab {
		t.Fatalf("ref = %+v err=%v", before, err)
	}
	sizeBefore := fileSize(t, filepath.Join(dir, "main.jb"))
	patched, err := j.PatchDocument("c", id, map[string]*jsonNode{
		"status": {tag: jsonTagString, s: "inactive"},
	})
	if err != nil || !patched {
		t.Fatalf("patch = %v err=%v", patched, err)
	}
	after, err := j.lookupRef(c, id)
	if err != nil {
		t.Fatal(err)
	}
	if after.chunkRoot != before.chunkRoot || after.slot != before.slot {
		t.Fatalf("in-place patch moved document: %+v -> %+v", before, after)
	}
	if after.version != before.version+1 {
		t.Fatalf("version = %d", after.version)
	}
	if got := fileSize(t, filepath.Join(dir, "main.jb")); got != sizeBefore {
		t.Fatalf("patch changed file size: %d -> %d", sizeBefore, got)
	}
	got, _, err := j.GetDocument("c", id)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeJSONDocument(got)
	if err != nil {
		t.Fatal(err)
	}
	if f := jsonFieldFor(t, decoded, "status"); f == nil || f.s != "inactive" {
		t.Fatalf("patched status = %+v", f)
	}
	// A value beyond the reserved string capacity declines the in-place path;
	// UpdateDocuments rewrites the document (possibly into a larger bucket).
	long := "a-status-value-that-does-not-fit-the-cell"
	applied, err := j.UpdateDocuments("c", []jsonDocUpdate{{ID: id, Sets: map[string]*jsonNode{
		"status": {tag: jsonTagString, s: long},
	}}})
	if err != nil || len(applied) != 1 || !applied[0] {
		t.Fatalf("fallback update = %v err=%v", applied, err)
	}
	doc, _, err := j.GetDocument("c", id)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err = decodeJSONDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	if f := jsonFieldFor(t, decoded, "status"); f == nil || f.s != long {
		t.Fatalf("status after rewrite = %+v", f)
	}
}

func mustEncode(t *testing.T, src string) []byte {
	t.Helper()
	data, err := encodeJSONDocument(jsonTestNode(t, src))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestJSONSlabVacuum(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	payload := mustEncode(t, `{"id":1,"status":"active","n":1}`)
	ids, err := j.InsertDocuments("c", [][]byte{payload, payload, payload, payload})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.DeleteDocuments("c", ids[1:3], 0); err != nil {
		t.Fatal(err)
	}
	beforeVacuum := fileSize(t, filepath.Join(dir, "main.jb"))
	if err := j.VacuumFull(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint64{ids[0], ids[3]} {
		if _, _, err := j.GetDocument("c", id); err != nil {
			t.Fatalf("after vacuum doc %d: %v", id, err)
		}
	}
	if _, _, err := j.GetDocument("c", ids[1]); err == nil {
		t.Fatal("deleted doc survived vacuum")
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if _, _, err := j.GetDocument("c", ids[0]); err != nil {
		t.Fatalf("after vacuum reopen: %v", err)
	}
	st, err := os.Stat(filepath.Join(dir, "main.jb"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() > beforeVacuum {
		t.Fatalf("vacuum grew the file: %d -> %d", beforeVacuum, st.Size())
	}
}

func TestJSONSlabCompressedFallsBackToChunks(t *testing.T) {
	j, _ := openTestJSONEngine(t)
	defer j.Close()
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	payload := mustEncode(t, `{"s":"`+strings.Repeat("a", 600)+`"}`)
	id, err := j.NewDocument("c", payload)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := j.Collection("c")
	ref, err := j.lookupRef(c, id)
	if err != nil {
		t.Fatal(err)
	}
	if ref.slab {
		t.Fatalf("compressible document took a slab block: %+v", ref)
	}
	got, _, err := j.GetDocument("c", id)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("compressed document read back: err=%v", err)
	}
}
