// SPDX-License-Identifier: MIT

package engine

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestJSONChunkRoundTrip(t *testing.T) {
	chunkCap := jsonChunkCapacityFor(pageSize)
	for _, size := range []int{0, 1, 100, chunkCap - 1, chunkCap, chunkCap + 1, 100000} {
		payload := bytes.Repeat([]byte{byte('a' + size%26)}, size)
		chunks, err := splitJSONDoc(payload, chunkCap)
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		var rebuilt []byte
		var page Page = newPage(7)
		for i, chunk := range chunks {
			var next uint64 = invalidPageID
			if i+1 < len(chunks) {
				next = 100 + uint64(i+1)
			}
			if err := writeJSONChunk(page, 42, uint32(len(rebuilt)), chunk, next); err != nil {
				t.Fatalf("size %d chunk %d: %v", size, i, err)
			}
			page.seal()
			docID, off, data, n, err := readJSONChunk(page)
			if err != nil {
				t.Fatalf("size %d chunk %d read: %v", size, i, err)
			}
			if docID != 42 || int(off) != len(rebuilt) || n != next {
				t.Fatalf("chunk header mismatch: doc=%d off=%d next=%d", docID, off, n)
			}
			rebuilt = append(rebuilt, data...)
		}
		if !bytes.Equal(rebuilt, payload) {
			t.Fatalf("size %d: rebuilt != payload", size)
		}
	}
}

func TestJSONDocRefRoundTrip(t *testing.T) {
	ref := jsonDocRef{chunkRoot: 1234, version: 9, totalLen: 0x00abcdef, crc: 0xdeadbeef}
	got, err := decodeJSONDocRef(ref.encode())
	if err != nil {
		t.Fatal(err)
	}
	if got != ref {
		t.Fatalf("ref = %+v, want %+v", got, ref)
	}
	if _, err := decodeJSONDocRef([]uint64{1, 2}); err == nil {
		t.Fatal("short DocRef accepted")
	}
}

func TestJSONChunkRejectsInvalid(t *testing.T) {
	page := newPage(1)
	if err := writeJSONChunk(page, 1, 0, make([]byte, jsonChunkCapacityFor(pageSize)+1), 0); err == nil ||
		!strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversize chunk err = %v", err)
	}
	page = newPage(2)
	if _, _, _, _, err := readJSONChunk(page); err == nil {
		t.Fatal("non-chunk page accepted")
	}
	// 手工造一个 usedLen 越界的页
	page = newPage(3)
	h := page.header()
	h.PageType = jsonChunkPageType
	page.setHeader(h)
	putU32(page, pageHeaderSize+12, uint32(jsonChunkCapacityFor(pageSize)+1))
	if _, _, _, _, err := readJSONChunk(page); err == nil {
		t.Fatal("invalid usedLen accepted")
	}
}

func openTestPagedFile(t *testing.T) (*PagedFile, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	pf, err := openPagedFile(filepath.Join(dir, "data.nm"))
	if err != nil {
		t.Fatal(err)
	}
	return pf, filepath.Join(dir, "data.nm")
}

// TestJSONDocChain exercises the chunk chain on a real page file: write, read,
// checksum/length validation, freeing, and persistence across reopen.
func TestJSONDocChain(t *testing.T) {
	pf, path := openTestPagedFile(t)
	payload := bytes.Repeat([]byte("doc-payload-"), 20000) // ~240KB, 30 chunks
	root, err := pf.writeJSONDoc(99, payload)
	if err != nil {
		t.Fatal(err)
	}
	ref := jsonDocRef{chunkRoot: root, version: 3, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload)}
	got, err := pf.readJSONDoc(99, ref)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("readJSONDoc returned different payload")
	}
	// 长度/校验/归属错误必须被拒
	bad := ref
	bad.totalLen++
	if _, err := pf.readJSONDoc(99, bad); err == nil || !strings.Contains(err.Error(), "length") {
		t.Fatalf("length error = %v", err)
	}
	bad = ref
	bad.crc ^= 0xffff
	if _, err := pf.readJSONDoc(99, bad); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("checksum error = %v", err)
	}
	if _, err := pf.readJSONDoc(100, ref); err == nil || !strings.Contains(err.Error(), "belongs") {
		t.Fatalf("owner error = %v", err)
	}

	// 关闭重开后数据仍可读
	if err := pf.close(); err != nil {
		t.Fatal(err)
	}
	pf, err = openPagedFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err = pf.readJSONDoc(99, ref)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("reopen read: err=%v", err)
	}
	// 记录链上的页 id，free 后应全部进入空闲集并可被再次分配
	var chainIDs []uint64
	for id := root; validPageID(id); {
		chainIDs = append(chainIDs, id)
		p, err := pf.readPage(id)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, next, _, err := readJSONChunkMeta(p)
		if err != nil {
			t.Fatal(err)
		}
		id = next
	}
	freeBefore := pf.freePageCount()
	if err := pf.freeJSONDoc(root); err != nil {
		t.Fatal(err)
	}
	if pf.freePageCount() < freeBefore+len(chainIDs) {
		t.Fatalf("freeing chain returned %d pages, want >= %d", pf.freePageCount()-freeBefore, len(chainIDs))
	}
	freed := map[uint64]bool{}
	for _, id := range chainIDs {
		freed[id] = true
		if !pf.freeSet[id] {
			t.Fatalf("chunk page %d not marked free", id)
		}
	}
	root2, err := pf.writeJSONDoc(100, []byte("small"))
	if err != nil {
		t.Fatal(err)
	}
	if !freed[root2] {
		t.Fatalf("new document root %d did not reuse a freed chunk page", root2)
	}
	if err := pf.close(); err != nil {
		t.Fatal(err)
	}
}
