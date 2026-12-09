// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

// TestJSONCollectionSQL covers the JSON-engine SQL surface: CREATE JSON TABLE
// declares a collection, $ and prototype fields are readable, and INSERT/
// UPDATE/DELETE/Scan go through the JSON engine (not NEMO tables).
func TestJSONCollectionSQL(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE user_setting PROTOTYPE {
		user_id: BIGINT REQUIRED PRIMARY KEY,
		view: { size: INT }
	} ALLOW EXTRA`, nil); err != nil {
		t.Fatalf("create json table: %v", err)
	}
	rs, err := db.Query(ctx, "SELECT table_name, engine FROM metadata.tables WHERE engine = 'json'", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].S != "user_setting" {
		t.Fatalf("metadata engine=json = %v (err %v)", rs.Rows, err)
	}
	// 字段方式插入
	if _, err := db.Exec(ctx, "INSERT INTO user_setting(user_id) VALUES (1)", nil); err != nil {
		t.Fatalf("insert field: %v", err)
	}
	// $ 方式插入（含嵌套对象）
	if _, err := db.Exec(ctx, `INSERT INTO user_setting(user_id, $) VALUES (2, '{"user_id":2,"view":{"size":5}}')`, nil); err != nil {
		t.Fatalf("insert $: %v", err)
	}
	rs, err = db.Query(ctx, "SELECT user_id, view, $ FROM user_setting ORDER BY user_id", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rs.Rows))
	}
	if rs.Rows[0][0].I != 1 || !rs.Rows[0][1].IsNull() {
		t.Fatalf("row1 = %v", rs.Rows[0])
	}
	if rs.Rows[1][0].I != 2 || rs.Rows[1][1].String() != `{"size":5}` {
		t.Fatalf("row2 = %v", rs.Rows[1])
	}
	if got := rs.Rows[1][2].String(); !strings.Contains(got, `"user_id":2`) || !strings.Contains(got, `"view":{"size":5}`) {
		t.Fatalf("$ document = %q", got)
	}
	// 嵌套路径投影（$ 列文本 + jsonPathValue）
	if _, err := db.Exec(ctx, `INSERT INTO user_setting(user_id, $) VALUES (4, '{"user_id":4,"view":{"size":7},"items":[{"sku":"A"},{"sku":"B"}]}')`, nil); err != nil {
		t.Fatalf("insert nested: %v", err)
	}
	rs, err = db.Query(ctx, "SELECT user_setting.$.view.size, user_setting.$.items[1].sku FROM user_setting WHERE user_id = 4", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 7 || rs.Rows[0][1].S != "B" {
		t.Fatalf("nested path = %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, "DELETE FROM user_setting WHERE user_id = 4", nil); err != nil {
		t.Fatalf("delete nested row: %v", err)
	}
	// WHERE 过滤
	rs, err = db.Query(ctx, "SELECT $ FROM user_setting WHERE user_id = 2", nil)
	if err != nil || len(rs.Rows) != 1 || !strings.Contains(rs.Rows[0][0].String(), `"size":5`) {
		t.Fatalf("where filter = %v (err %v)", rs.Rows, err)
	}
	// UPDATE 顶层字段
	if _, err := db.Exec(ctx, "UPDATE user_setting SET user_id = 3 WHERE user_id = 2", nil); err != nil {
		t.Fatalf("update field: %v", err)
	}
	// UPDATE 整个文档
	if _, err := db.Exec(ctx, `UPDATE user_setting SET $ = '{"user_id":1,"view":{"size":9}}' WHERE user_id = 1`, nil); err != nil {
		t.Fatalf("update $: %v", err)
	}
	rs, err = db.Query(ctx, "SELECT user_id, view FROM user_setting ORDER BY user_id", nil)
	if err != nil || len(rs.Rows) != 2 {
		t.Fatalf("after update: %v (err %v)", rs.Rows, err)
	}
	if rs.Rows[0][0].I != 1 || rs.Rows[0][1].String() != `{"size":9}` || rs.Rows[1][0].I != 3 {
		t.Fatalf("after update rows = %v", rs.Rows)
	}
	// DELETE
	if _, err := db.Exec(ctx, "DELETE FROM user_setting WHERE user_id = 3", nil); err != nil {
		t.Fatalf("delete: %v", err)
	}
	rs, err = db.Query(ctx, "SELECT user_id FROM user_setting", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 1 {
		t.Fatalf("after delete = %v (err %v)", rs.Rows, err)
	}
	// Required 校验
	if _, err := db.Exec(ctx, "INSERT INTO user_setting(view) VALUES (NULL)", nil); err == nil || !strings.Contains(err.Error(), "is required") {
		t.Fatalf("required check err = %v", err)
	}
	// DROP TABLE 落 JSON 引擎
	if _, err := db.Exec(ctx, "DROP TABLE user_setting", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Query(ctx, "SELECT $ FROM user_setting", nil); err == nil {
		t.Fatal("collection survived DROP TABLE")
	}
	if rs, _ := db.Query(ctx, "SELECT table_name FROM metadata.tables WHERE engine = 'json'", nil); len(rs.Rows) != 0 {
		t.Fatalf("metadata still lists dropped collection: %v", rs.Rows)
	}
}

// TestJSONCollectionSQLReopen checks the same surface after close/reopen.
func TestJSONCollectionSQLReopen(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c(id, $) VALUES (7, '{"id":7,"name":"n"}')`, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err := db.Query(ctx, "SELECT id, $ FROM c", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 7 || !strings.Contains(rs.Rows[0][1].String(), `"name":"n"`) {
		t.Fatalf("reopen rows = %v (err %v)", rs.Rows, err)
	}
}
