// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

// TestJSONBFirstClass pins the binary JSONB value model: JSON functions return
// JSONB nodes, TEXT is only produced at boundaries (CAST), and storing JSONB in
// text/typed columns is rejected rather than silently stringified.
func TestJSONBFirstClass(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	if _, err := db.Exec(ctx, "CREATE TABLE t (id INT PRIMARY KEY, doc VARCHAR(64))", nil); err != nil {
		t.Fatal(err)
	}
	// JSONB 不能隐式写进 VARCHAR
	if _, err := db.Exec(ctx, `INSERT INTO t VALUES (1, json_object_set('{}','a',1))`, nil); err == nil ||
		!strings.Contains(err.Error(), "cannot store JSONB") {
		t.Fatalf("jsonb->varchar insert err = %v", err)
	}
	// 文本照常可写；显式 CAST 到 TEXT 也可以
	if _, err := db.Exec(ctx, `INSERT INTO t VALUES (1, '{"a":1}')`, nil); err != nil {
		t.Fatalf("text insert: %v", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO t VALUES (2, CAST(json_object_set('{}','a',1) AS TEXT))`, nil); err != nil {
		t.Fatalf("cast insert: %v", err)
	}
	rs, err := db.Query(ctx, "SELECT doc FROM t ORDER BY id", nil)
	if err != nil || len(rs.Rows) != 2 || rs.Rows[1][0].S != `{"a":1}` {
		t.Fatalf("rows = %v (err %v)", rs.Rows, err)
	}

	// 函数链路全程 JSONB，不再经文本：类型/取值/数组下标/写路径
	rs, err = db.Query(ctx, `SELECT
		json_typeof(json_object_set('{}','a',1)),
		json_extract(json_object_set('{}','a',1), '$.a'),
		json_extract('[10,20]', '$[1]'),
		json_set('[1,2]', '$[0]', 9),
		json_array_push(json_array_push(json_new_array(), 1), 2)`, nil)
	if err != nil {
		t.Fatal(err)
	}
	row := rs.Rows[0]
	if row[0].S != "object" || row[1].I != 1 || row[2].I != 20 {
		t.Fatalf("json chain = %v", row)
	}
	if row[3].String() != "[9,2]" || row[4].String() != "[1,2]" {
		t.Fatalf("json mutators = %q %q", row[3].String(), row[4].String())
	}
	if row[3].Kind != TypeJSONB {
		t.Fatalf("json_set kind = %v, want JSONB", row[3].Kind)
	}

	// JSON 集合的 $ 直接接受 JSONB；原型标量字段拒绝 JSONB
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c(id, $) VALUES (1, json_object_set('{}','id',1))`, nil); err != nil {
		t.Fatalf("insert jsonb document: %v", err)
	}
	rs, err = db.Query(ctx, "SELECT id, $ FROM c", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 1 || !strings.Contains(rs.Rows[0][1].String(), `"id":1`) {
		t.Fatalf("json collection deep = %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c(id) VALUES (json_object_set('{}','x',1))`, nil); err == nil ||
		!strings.Contains(err.Error(), "cannot store JSONB") {
		t.Fatalf("jsonb->bigint field err = %v", err)
	}
}
