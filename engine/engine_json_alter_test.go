// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

// TestJSONAlterPrototype covers ADD / MODIFY / DROP with document migration:
// defaults are filled, dropped fields are removed, incompatible changes abort.
func TestJSONAlterPrototype(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE t PROTOTYPE {
		id: BIGINT REQUIRED PRIMARY KEY,
		name: VARCHAR(16) REQUIRED
	}`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO t(id, $) VALUES (1, '{"id":1,"name":"a"}')`, nil); err != nil {
		t.Fatal(err)
	}
	// ADD：新字段对旧文档为 NULL
	if _, err := db.Exec(ctx, `ALTER JSON TABLE t MODIFY PROTOTYPE ADD $.age INT`, nil); err != nil {
		t.Fatalf("add: %v", err)
	}
	rs, err := db.Query(ctx, "SELECT json_extract($, '$.age') FROM t", nil)
	if err != nil || !rs.Rows[0][0].IsNull() {
		t.Fatalf("age after add = %v (err %v)", rs.Rows, err)
	}
	// ADD REQUIRED DEFAULT：旧文档被回填默认值
	if _, err := db.Exec(ctx, `ALTER JSON TABLE t MODIFY PROTOTYPE ADD $.avatar VARCHAR(64) REQUIRED DEFAULT 'x'`, nil); err != nil {
		t.Fatalf("add default: %v", err)
	}
	rs, err = db.Query(ctx, "SELECT json_extract($, '$.avatar') FROM t", nil)
	if err != nil || rs.Rows[0][0].S != "x" {
		t.Fatalf("avatar default = %v (err %v)", rs.Rows, err)
	}
	// MODIFY：类型兼容时成功
	if _, err := db.Exec(ctx, `ALTER JSON TABLE t MODIFY PROTOTYPE MODIFY $.age BIGINT`, nil); err != nil {
		t.Fatalf("modify: %v", err)
	}
	// DROP：原型与文档同时移除字段
	if _, err := db.Exec(ctx, `ALTER JSON TABLE t MODIFY PROTOTYPE DROP $.name`, nil); err != nil {
		t.Fatalf("drop: %v", err)
	}
	rs, err = db.Query(ctx, "SELECT $ FROM t", nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rs.Rows[0][0].String(), `"name"`) {
		t.Fatalf("diagnostic: name not removed: %s", rs.Rows[0][0].String())
	}
	if _, err := db.Query(ctx, "SELECT name FROM t", nil); err == nil {
		t.Fatal("dropped prototype field still projected")
	}
	rs, err = db.Query(ctx, "SELECT column_name FROM metadata.columns WHERE table_name = 't' ORDER BY ordinal_position", nil)
	if err != nil {
		t.Fatal(err)
	}
	cols := make([]string, len(rs.Rows))
	for i, r := range rs.Rows {
		cols[i] = r[0].S
	}
	if strings.Join(cols, ",") != "id,age,avatar" {
		t.Fatalf("columns after alter = %v", cols)
	}
	// 不兼容的 MODIFY：文档 id 是整数，改成 VARCHAR 应失败且原型不变
	if _, err := db.Exec(ctx, `ALTER JSON TABLE t MODIFY PROTOTYPE MODIFY $.id VARCHAR(16)`, nil); err == nil ||
		!strings.Contains(err.Error(), "does not match the new prototype") {
		t.Fatalf("incompatible modify err = %v", err)
	}
	rs, err = db.Query(ctx, "SELECT data_type FROM metadata.columns WHERE table_name = 't' AND column_name = 'id'", nil)
	if err != nil || rs.Rows[0][0].S != "BIGINT" {
		t.Fatalf("prototype changed after failed alter: %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Query(ctx, "SELECT id FROM t", nil); err != nil {
		t.Fatalf("document damaged by failed alter: %v", err)
	}
	// DROP 不存在的字段
	if _, err := db.Exec(ctx, `ALTER JSON TABLE t MODIFY PROTOTYPE DROP $.nope`, nil); err == nil {
		t.Fatal("drop missing field succeeded")
	}
}
