// SPDX-License-Identifier: MIT

package engine

import (
	"strings"
	"testing"
)

func mustJSONDoc(t *testing.T, src string) *jsonNode {
	t.Helper()
	n, err := parseJSONDocument([]byte(src))
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	return n
}

// TestJSONDocumentRoundTrip checks canonical encode/decode, key order
// preservation via the ord table, and number kind selection.
func TestJSONDocumentRoundTrip(t *testing.T) {
	src := `{"b":1,"a":[true,null,"x",1.5],"c":{"z":2,"m":3},"d":-9223372036854775808}`
	doc, err := encodeJSONDocument(mustJSONDoc(t, src))
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeJSONDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]string, len(got.obj))
	for i, f := range got.obj {
		keys[i] = f.key
	}
	if strings.Join(keys, ",") != "b,a,c,d" {
		t.Fatalf("object order = %v, want [b a c d]", keys)
	}
	if got.obj[0].value.tag != jsonTagInt || got.obj[0].value.i != 1 {
		t.Fatalf("b = %+v, want int 1", got.obj[0].value)
	}
	arr := got.obj[1].value
	if arr.tag != jsonTagArray || len(arr.arr) != 4 {
		t.Fatalf("a = %+v", arr)
	}
	if arr.arr[0].tag != jsonTagTrue || arr.arr[1].tag != jsonTagNull || arr.arr[2].s != "x" || arr.arr[3].f != 1.5 {
		t.Fatalf("array elements = %+v", arr.arr)
	}
	inner := got.obj[2].value
	if inner.tag != jsonTagObject || len(inner.obj) != 2 || inner.obj[0].key != "z" || inner.obj[1].key != "m" {
		t.Fatalf("nested object = %+v", inner)
	}
	if got.obj[3].value.tag != jsonTagInt || got.obj[3].value.i != -9223372036854775808 {
		t.Fatalf("min int64 = %+v", got.obj[3].value)
	}
}

func TestJSONDocumentRejectsInvalidInput(t *testing.T) {
	cases := []struct{ src, want string }{
		{`{"a":1,"a":2}`, "duplicate JSON key"},
		{`{"a":}`, "invalid JSON"},
		{`[1,2`, "invalid JSON"},
		{`{"a":1} tail`, "trailing content"},
	}
	for _, c := range cases {
		if _, err := parseJSONDocument([]byte(c.src)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%q: err = %v, want %q", c.src, err, c.want)
		}
	}
	// 深度限制
	deep := strings.Repeat("[", maxJSONDepth+2) + strings.Repeat("]", maxJSONDepth+2)
	if _, err := parseJSONDocument([]byte(deep)); err == nil || !strings.Contains(err.Error(), "nesting levels") {
		t.Fatalf("deep document err = %v", err)
	}
}

// TestJSONDocumentCorruption ensures offset/length corruption is detected on
// decode instead of returning wrong values.
func TestJSONDocumentCorruption(t *testing.T) {
	doc, err := encodeJSONDocument(mustJSONDoc(t, `{"a":[1,2,3],"b":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]byte(nil), doc...)
	bad[0] = 9
	if _, err := decodeJSONDocument(bad); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("bad version err = %v", err)
	}
	// 破坏顶层对象第一个字段偏移（版本字节 + tag + count + ord + off）
	bad = append([]byte(nil), doc...)
	bad[1+1+4+2] = 0xff
	if _, err := decodeJSONDocument(bad); err == nil {
		t.Fatal("corrupt field offset accepted")
	}
	if _, err := decodeJSONDocument(doc[:len(doc)-1]); err == nil {
		t.Fatal("truncated document accepted")
	}
}

func TestJSONDocumentSizeLimit(t *testing.T) {
	node := &jsonNode{tag: jsonTagString, s: strings.Repeat("x", maxJSONDocumentBytes)}
	if _, err := encodeJSONDocument(node); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversize document err = %v", err)
	}
}

func TestJSONEncodingV3Compact(t *testing.T) {
	src := `{"a":null,"b":true,"c":123456,"d":1.5,"e":"hello","f":1700000000000}`
	node := jsonTestNode(t, src)
	v3, err := encodeJSONDocument(node)
	if err != nil {
		t.Fatal(err)
	}
	if v3[0] != jsonEncodingVersion || jsonEncodingVersion != 3 {
		t.Fatalf("version byte = %d", v3[0])
	}
	v2, err := encodeJSONDocumentVersion(node, jsonEncodingVersionV2)
	if err != nil {
		t.Fatal(err)
	}
	if len(v3) >= len(v2) {
		t.Fatalf("v3 (%d B) is not smaller than v2 (%d B)", len(v3), len(v2))
	}
	for _, payload := range [][]byte{v3, v2, mustEncodeV1(t, node)} {
		got, err := decodeJSONDocument(payload)
		if err != nil {
			t.Fatalf("decode v%d: %v", payload[0], err)
		}
		if f := jsonFieldFor(t, got, "c"); f.i != 123456 {
			t.Fatalf("c = %+v", f)
		}
		if f := jsonFieldFor(t, got, "e"); f.s != "hello" {
			t.Fatalf("e = %+v", f)
		}
	}
	// null/bool cost one byte each; int/double/timestamp cost nine.
	b, err := encodeJSONNodeV3(&jsonNode{tag: jsonTagNull}, 1, jsonEncodingVersion)
	if err != nil || len(b) != 1 {
		t.Fatalf("null cell = %d, %v", len(b), err)
	}
	b, err = encodeJSONNodeV3(&jsonNode{tag: jsonTagInt, i: 5}, 1, jsonEncodingVersion)
	if err != nil || len(b) != 9 {
		t.Fatalf("int cell = %d, %v", len(b), err)
	}
}

func mustEncodeV1(t *testing.T, node *jsonNode) []byte {
	t.Helper()
	b, err := encodeJSONDocumentVersion(node, jsonEncodingVersionV1)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
