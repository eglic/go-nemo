// SPDX-License-Identifier: MIT

package engine

import (
	"bytes"
	"strings"
	"testing"
)

// TestJSONChunkCompression checks repetitive documents are stored as compressed
// chunks, read back intact, and in-place patches fall back to a rewrite.
func TestJSONChunkCompression(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("abcdefgh", 20000) // ~160KB，压缩后远小于原文
	node := &jsonNode{tag: jsonTagObject}
	setJSONField(node, "big", &jsonNode{tag: jsonTagString, s: big})
	setJSONField(node, "n", jsonIntNode(1))
	payload, err := encodeJSONDocument(node)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) <= 20000 {
		t.Fatalf("payload unexpectedly small: %d", len(payload))
	}
	id, err := j.NewDocument("c", payload)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := j.lookupRef(j.collections["c"], id)
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := j.pf.docHasCompressedChunk(ref.chunkRoot)
	if err != nil || !compressed {
		t.Fatalf("docHasCompressedChunk = %v (err %v)", compressed, err)
	}
	chunkCap := jsonChunkCapacityFor(jsonDefaultPageSize)
	rawChunks := (len(payload) + chunkCap - 1) / chunkCap
	count := 0
	for next := ref.chunkRoot; validPageID(next); count++ {
		p, err := j.pf.readPage(next)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, n, _, err := readJSONChunkMeta(p)
		if err != nil {
			t.Fatal(err)
		}
		next = n
	}
	if count >= rawChunks {
		t.Fatalf("compression did not reduce chunk count: %d vs raw %d", count, rawChunks)
	}
	got, _, err := j.GetDocument("c", id)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("read compressed doc: err=%v equal=%v", err, bytes.Equal(got, payload))
	}
	// 原地补丁在压缩文档上回退（返回 false 且不报错），随后整文档重写可用
	patched, err := j.PatchDocument("c", id, map[string]*jsonNode{"n": jsonIntNode(2)})
	if err != nil || patched {
		t.Fatalf("patch on compressed doc = %v (err %v)", patched, err)
	}
	newPayload := append([]byte(nil), payload...)
	if _, _, err := j.PutDocumentCAS("c", id, newPayload, 0); err != nil {
		t.Fatal(err)
	}
	// 重开后仍可读（压缩页随重放/读取路径一致）
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	got, _, err = j.GetDocument("c", id)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("read compressed doc after reopen: err=%v", err)
	}
}
