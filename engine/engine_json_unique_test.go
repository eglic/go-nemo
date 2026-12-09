// SPDX-License-Identifier: MIT

package engine

import (
	"strings"
	"testing"
)

// TestJSONUniqueIndex covers backfill, insert/update conflicts and multikey
// uniqueness for JSON path indexes.
func TestJSONUniqueIndex(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	if err := j.CreateCollection("u", nil); err != nil {
		t.Fatal(err)
	}
	first, err := encodeJSONDocument(jsonTestNode(t, `{"id":1,"name":"a"}`))
	if err != nil {
		t.Fatal(err)
	}
	second, _ := encodeJSONDocument(jsonTestNode(t, `{"id":2,"name":"b"}`))
	id1, err := j.NewDocument("u", first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.NewDocument("u", second); err != nil {
		t.Fatal(err)
	}
	if err := j.CreateIndex("u", "i_name", "$.name", true); err != nil {
		t.Fatalf("create unique index: %v", err)
	}
	// 插入重复值 → 报错且文档不落地
	dup, _ := encodeJSONDocument(jsonTestNode(t, `{"id":3,"name":"a"}`))
	if _, err := j.NewDocument("u", dup); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("insert duplicate err = %v", err)
	}
	count := 0
	_ = j.ScanDocuments("u", func(uint64, uint64, []byte) error { count++; return nil })
	if count != 2 {
		t.Fatalf("failed insert left %d docs", count)
	}
	// 更新成重复值 → 报错且内容不变
	if _, _, err := j.PutDocumentCAS("u", id1, second, 0); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("update duplicate err = %v", err)
	}
	payload, _, err := j.GetDocument("u", id1)
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := decodeJSONDocument(payload)
	if v := jsonFieldFor(t, doc, "name"); v.s != "a" {
		t.Fatalf("failed update changed doc: %q", v.s)
	}
	// multikey 唯一索引：同一文档内重复值允许，跨文档冲突
	if err := j.CreateCollection("m", nil); err != nil {
		t.Fatal(err)
	}
	mdoc1, _ := encodeJSONDocument(jsonTestNode(t, `{"tags":[{"v":"x"},{"v":"x"}]}`))
	mdoc2, _ := encodeJSONDocument(jsonTestNode(t, `{"tags":[{"v":"y"}]}`))
	if _, err := j.NewDocument("m", mdoc1); err != nil {
		t.Fatal(err)
	}
	if _, err := j.NewDocument("m", mdoc2); err != nil {
		t.Fatal(err)
	}
	if err := j.CreateIndex("m", "i_tag", "$.tags[*].v", true); err != nil {
		t.Fatalf("multikey unique: %v", err)
	}
	bad, _ := encodeJSONDocument(jsonTestNode(t, `{"tags":[{"v":"x"}]}`))
	if _, err := j.NewDocument("m", bad); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("multikey duplicate err = %v", err)
	}
	// 回填冲突：已有重复数据时建唯一索引失败
	if err := j.CreateCollection("d", nil); err != nil {
		t.Fatal(err)
	}
	d1, _ := encodeJSONDocument(jsonTestNode(t, `{"k":"same"}`))
	if _, err := j.NewDocument("d", d1); err != nil {
		t.Fatal(err)
	}
	if _, err := j.NewDocument("d", d1); err != nil {
		t.Fatal(err)
	}
	if err := j.CreateIndex("d", "i_k", "$.k", true); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("backfill duplicate err = %v", err)
	}
	// 重开后唯一约束仍在
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.CreateCollection("r", nil); err != nil {
		t.Fatal(err)
	}
	r1, _ := encodeJSONDocument(jsonTestNode(t, `{"name":"z"}`))
	if _, err := j.NewDocument("r", r1); err != nil {
		t.Fatal(err)
	}
	if err := j.CreateIndex("r", "i_r", "$.name", true); err != nil {
		t.Fatal(err)
	}
	if _, err := j.NewDocument("r", r1); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("reopen unique err = %v", err)
	}
}

// TestJSONUniqueIndexSQL covers CREATE UNIQUE INDEX through the SQL layer.
func TestJSONUniqueIndexSQL(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE u PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY, name: VARCHAR(16) } ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO u(id, $) VALUES (1, '{"id":1,"name":"a"}')`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `CREATE UNIQUE INDEX u_name ON u ($.name)`, nil); err != nil {
		t.Fatalf("create unique index: %v", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO u(id, $) VALUES (2, '{"id":2,"name":"a"}')`, nil); err == nil ||
		!strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("sql duplicate insert err = %v", err)
	}
	if _, err := db.Exec(ctx, `UPDATE u SET $ = '{"id":1,"name":"a"}' WHERE id = 1`, nil); err != nil {
		t.Fatalf("self update should pass: %v", err)
	}
}
