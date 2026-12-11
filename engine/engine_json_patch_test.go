// SPDX-License-Identifier: MIT

package engine

import (
	"strings"
	"testing"
)

func jsonFieldFor(t *testing.T, doc *jsonNode, name string) *jsonNode {
	t.Helper()
	v := jsonFieldLookup(doc, name)
	if v == nil {
		t.Fatalf("field %q missing", name)
	}
	return v
}

// TestJSONDocInPlacePatch pins the v3 patch rules: strings may use their slack,
// scalars may only be replaced by the same encoded size, anything else rewrites.
func TestJSONDocInPlacePatch(t *testing.T) {
	j, _ := openTestJSONEngine(t)
	defer j.Close()
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	doc, err := encodeJSONDocument(jsonTestNode(t, `{"n":1,"s":"hello","b":true}`))
	if err != nil {
		t.Fatal(err)
	}
	id, err := j.NewDocument("c", doc)
	if err != nil {
		t.Fatal(err)
	}
	ref0, err := j.lookupRef(j.collections["c"], id)
	if err != nil {
		t.Fatal(err)
	}
	// 标量原地改
	patched, err := j.PatchDocument("c", id, map[string]*jsonNode{"n": jsonIntNode(42)})
	if err != nil || !patched {
		t.Fatalf("scalar patch = %v (err %v)", patched, err)
	}
	payload, version, err := j.GetDocument("c", id)
	if err != nil || version != 2 {
		t.Fatalf("get after patch version=%d err=%v", version, err)
	}
	got, err := decodeJSONDocument(payload)
	if err != nil {
		t.Fatal(err)
	}
	if v := jsonFieldFor(t, got, "n"); v.tag != jsonTagInt || v.i != 42 {
		t.Fatalf("n after patch = %+v", v)
	}
	ref1, _ := j.lookupRef(j.collections["c"], id)
	if ref1.chunkRoot != ref0.chunkRoot {
		t.Fatalf("patch rewrote chunk chain: %d -> %d", ref0.chunkRoot, ref1.chunkRoot)
	}
	// 字符串余量内原地改（cap = 5 + max(8,0) = 13）
	patched, err = j.PatchDocument("c", id, map[string]*jsonNode{"s": jsonStrNode("hi")})
	if err != nil || !patched {
		t.Fatalf("string patch = %v (err %v)", patched, err)
	}
	payload, version, _ = j.GetDocument("c", id)
	got, _ = decodeJSONDocument(payload)
	if v := jsonFieldFor(t, got, "s"); v.s != "hi" || version != 3 {
		t.Fatalf("s after patch = %q version=%d", v.s, version)
	}
	// 超出余量：不原地改
	patched, err = j.PatchDocument("c", id, map[string]*jsonNode{"s": jsonStrNode(strings.Repeat("x", 200))})
	if err != nil || patched {
		t.Fatalf("long string patch = %v (err %v)", patched, err)
	}
	// 新字段：不原地改
	patched, err = j.PatchDocument("c", id, map[string]*jsonNode{"zzz": jsonIntNode(1)})
	if err != nil || patched {
		t.Fatalf("new field patch = %v (err %v)", patched, err)
	}
	// v3 值变长（int 9B → true 1B）不在原地改，走整文档重写。
	patched, err = j.PatchDocument("c", id, map[string]*jsonNode{"n": {tag: jsonTagTrue}})
	if err != nil || patched {
		t.Fatalf("size-changing tag patch = %v (err %v)", patched, err)
	}
	// 同编码长度的标量替换（int → double）仍可原地改。
	patched, err = j.PatchDocument("c", id, map[string]*jsonNode{"n": {tag: jsonTagDouble, f: 3.5}})
	if err != nil || !patched {
		t.Fatalf("same-size tag patch = %v (err %v)", patched, err)
	}
}

// TestJSONDocPatchCrossChunk rejects patches whose cell would cross a chunk
// boundary (the caller rewrites the document instead).
func TestJSONDocPatchCrossChunk(t *testing.T) {
	j, _ := openTestJSONEngine(t)
	defer j.Close()
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	var target []byte
	var targetID uint64
	found := false
	for n := 0; n < 2000 && !found; n++ {
		doc, err := encodeJSONDocument(jsonTestNode(t, `{"a":"`+strings.Repeat("x", n)+`","n":1}`))
		if err != nil {
			t.Fatal(err)
		}
		off, ok, err := jsonObjectFieldOffset(doc, 1, "n")
		if err != nil || !ok {
			t.Fatalf("locate n: %v", err)
		}
		cap := jsonChunkCapacityFor(jsonDefaultPageSize)
		if m := off % cap; m < cap && m+9 > cap {
			target = doc
			found = true
		}
	}
	if !found {
		t.Fatal("could not construct a cross-chunk document")
	}
	var err error
	targetID, err = j.NewDocument("c", target)
	if err != nil {
		t.Fatal(err)
	}
	patched, err := j.PatchDocument("c", targetID, map[string]*jsonNode{"n": jsonIntNode(2)})
	if err != nil || patched {
		t.Fatalf("cross-chunk patch = %v (err %v)", patched, err)
	}
	// 整文档重写仍然可用
	if _, err := j.PutDocument("c", targetID, target); err != nil {
		t.Fatal(err)
	}
}

// TestJSONDocPatchV1Fallback: v1 documents are readable but not patchable.
func TestJSONDocPatchV1Fallback(t *testing.T) {
	j, _ := openTestJSONEngine(t)
	defer j.Close()
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	v1, err := encodeJSONDocumentV1(jsonTestNode(t, `{"n":1}`))
	if err != nil {
		t.Fatal(err)
	}
	id, err := j.NewDocument("c", v1)
	if err != nil {
		t.Fatal(err)
	}
	patched, err := j.PatchDocument("c", id, map[string]*jsonNode{"n": jsonIntNode(2)})
	if err != nil || patched {
		t.Fatalf("v1 patch = %v (err %v)", patched, err)
	}
	// 读取仍兼容
	payload, _, err := j.GetDocument("c", id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeJSONDocument(payload); err != nil {
		t.Fatalf("v1 decode: %v", err)
	}
}
