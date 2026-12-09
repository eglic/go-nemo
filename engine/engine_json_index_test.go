// SPDX-License-Identifier: MIT

package engine

import (
	"bytes"
	"testing"
)

func jsonTestNode(t *testing.T, src string) *jsonNode {
	t.Helper()
	n, err := parseJSONDocument([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func jsonIntNode(v int64) *jsonNode  { return &jsonNode{tag: jsonTagInt, i: v} }
func jsonStrNode(s string) *jsonNode { return &jsonNode{tag: jsonTagString, s: s} }

func lookupIDs(t *testing.T, j *jsonEngine, coll, index string, want *jsonNode) []uint64 {
	t.Helper()
	ids, err := j.LookupIndex(coll, index, want)
	if err != nil {
		t.Fatalf("lookup %s: %v", index, err)
	}
	return ids
}

func assertIDs(t *testing.T, got []uint64, want ...uint64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ids = %v, want %v", got, want)
		}
	}
}

// TestJSONIndexMaintenance covers backfill, per-document maintenance on
// update/delete, multikey arrays and reopen persistence.
func TestJSONIndexMaintenance(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	docs := []string{
		`{"user_id":1,"tags":["a","b"],"view":{"size":5}}`,
		`{"user_id":2,"tags":["b"],"view":{"size":7}}`,
		`{"user_id":3,"tags":["c"],"view":{"size":5}}`,
	}
	for i, src := range docs {
		payload, err := encodeJSONDocument(jsonTestNode(t, src))
		if err != nil {
			t.Fatal(err)
		}
		id, err := j.NewDocument("c", payload)
		if err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
		if id != uint64(i+1) {
			t.Fatalf("id = %d", id)
		}
	}
	// 插入后建索引 → 回填
	for _, def := range [][2]string{{"i_user", "$.user_id"}, {"i_tags", "$.tags[*]"}, {"i_size", "$.view.size"}} {
		if err := j.CreateIndex("c", def[0], def[1]); err != nil {
			t.Fatalf("create %s: %v", def[0], err)
		}
	}
	assertIDs(t, lookupIDs(t, j, "c", "i_user", jsonIntNode(2)), 2)
	assertIDs(t, lookupIDs(t, j, "c", "i_tags", jsonStrNode("b")), 1, 2)
	assertIDs(t, lookupIDs(t, j, "c", "i_size", jsonIntNode(5)), 1, 3)
	if got := lookupIDs(t, j, "c", "i_size", jsonIntNode(6)); len(got) != 0 {
		t.Fatalf("missing value lookup = %v", got)
	}
	// 更新：旧值移除、新值加入（含数组）
	updated, err := encodeJSONDocument(jsonTestNode(t, `{"user_id":4,"tags":["z"],"view":{"size":9}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.PutDocument("c", 1, updated); err != nil {
		t.Fatal(err)
	}
	if got := lookupIDs(t, j, "c", "i_user", jsonIntNode(1)); len(got) != 0 {
		t.Fatalf("stale user_id entry: %v", got)
	}
	assertIDs(t, lookupIDs(t, j, "c", "i_user", jsonIntNode(4)), 1)
	assertIDs(t, lookupIDs(t, j, "c", "i_tags", jsonStrNode("a")))
	assertIDs(t, lookupIDs(t, j, "c", "i_tags", jsonStrNode("b")), 2)
	assertIDs(t, lookupIDs(t, j, "c", "i_tags", jsonStrNode("z")), 1)
	// 删除
	if err := j.DeleteDocument("c", 3); err != nil {
		t.Fatal(err)
	}
	assertIDs(t, lookupIDs(t, j, "c", "i_size", jsonIntNode(5)))
	assertIDs(t, lookupIDs(t, j, "c", "i_tags", jsonStrNode("c")))
	// 关闭重开后索引仍可用（定义与树都持久化）
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	assertIDs(t, lookupIDs(t, j, "c", "i_user", jsonIntNode(4)), 1)
	assertIDs(t, lookupIDs(t, j, "c", "i_tags", jsonStrNode("z")), 1)
	if err := j.DropIndex("c", "i_user"); err != nil {
		t.Fatal(err)
	}
	if _, err := j.LookupIndex("c", "i_user", jsonIntNode(4)); err == nil {
		t.Fatal("dropped index still queryable")
	}
	if err := j.DropIndexByName("i_tags"); err != nil {
		t.Fatal(err)
	}
}

// TestJSONIndexKeyOrder pins the order-preserving encoding used for future
// range scans: byte order must match numeric/string order.
func TestJSONIndexKeyOrder(t *testing.T) {
	enc := func(n *jsonNode) []byte {
		k, err := encodeJSONIndexKey(n, 1)
		if err != nil || k == nil {
			t.Fatalf("encode %+v: %v", n, err)
		}
		return k
	}
	ints := []int64{-1 << 40, -5, 0, 3, 1 << 40}
	for i := 1; i < len(ints); i++ {
		if bytes.Compare(enc(jsonIntNode(ints[i-1])), enc(jsonIntNode(ints[i]))) >= 0 {
			t.Fatalf("int key order broken between %d and %d", ints[i-1], ints[i])
		}
	}
	strs := []string{"", "a", "ab", "b"}
	for i := 1; i < len(strs); i++ {
		if bytes.Compare(enc(jsonStrNode(strs[i-1])), enc(jsonStrNode(strs[i]))) >= 0 {
			t.Fatalf("string key order broken between %q and %q", strs[i-1], strs[i])
		}
	}
	// 同一值不同 docID：docID 大端追加，仍按键序
	if bytes.Compare(enc(&jsonNode{tag: jsonTagInt, i: 1}), enc(&jsonNode{tag: jsonTagInt, i: 2})) >= 0 {
		t.Fatal("docID suffix broke value order")
	}
}

// TestJSONIndexPathParse covers the three path syntaxes and wildcards.
func TestJSONIndexPathParse(t *testing.T) {
	for _, path := range []string{"$.a", "$.a.b", "$.a[0]", "$.items[*].sku", "$.a.b[2].c[*]"} {
		if _, err := parseJSONIndexPath(path); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	for _, path := range []string{"a.b", "$.", "$.a[", "$.a[x]"} {
		if _, err := parseJSONIndexPath(path); err == nil {
			t.Fatalf("%s: expected error", path)
		}
	}
}

func TestJSONIndexSQLDDL(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c(id, $) VALUES (1, '{"id":1,"tags":["a","b"]}')`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `CREATE INDEX i_tags ON c ($.tags[*])`, nil); err != nil {
		t.Fatalf("create json index: %v", err)
	}
	eng, c, ok := db.jsonCollection("c")
	if !ok || len(c.Indexes) != 1 || c.Indexes[0].Path != "$.tags[*]" {
		t.Fatalf("index metadata = %+v (ok %v)", c, ok)
	}
	ids, err := eng.LookupIndex("c", "i_tags", jsonStrNode("b"))
	if err != nil || len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("index lookup = %v (err %v)", ids, err)
	}
	// 索引不影响普通查询
	rs, err := db.Query(ctx, "SELECT id FROM c", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 1 {
		t.Fatalf("select = %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, "DROP INDEX i_tags", nil); err != nil {
		t.Fatalf("drop json index: %v", err)
	}
	if _, _, ok := db.jsonCollection("c"); ok {
		// 集合仍在，只是索引没了
	}
	if len(c.Indexes) != 0 {
		t.Fatalf("index metadata after drop = %+v", c.Indexes)
	}
}
