// SPDX-License-Identifier: MIT

package engine

import (
	"bytes"
	"strings"
	"testing"
)

func TestJSONChunkRoundTrip(t *testing.T) {
	for _, size := range []int{0, 1, 100, jsonChunkCapacity - 1, jsonChunkCapacity, jsonChunkCapacity + 1, 100000} {
		payload := bytes.Repeat([]byte{byte('a' + size%26)}, size)
		chunks, err := splitJSONDoc(payload)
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
	if err := writeJSONChunk(page, 1, 0, make([]byte, jsonChunkCapacity+1), 0); err == nil ||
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
	putU32(page, pageHeaderSize+12, uint32(jsonChunkCapacity+1))
	if _, _, _, _, err := readJSONChunk(page); err == nil {
		t.Fatal("invalid usedLen accepted")
	}
}
