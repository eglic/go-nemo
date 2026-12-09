// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

// TestJSONTableFunction covers JSON_TABLE row expansion with typed columns,
// nested paths, missing values and empty arrays.
func TestJSONTableFunction(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	rs, err := db.Query(ctx, `SELECT jt.sku, jt.qty FROM JSON_TABLE(
		'{"items":[{"sku":"A","qty":2},{"sku":"B"}]}',
		'$.items[*]' COLUMNS (sku TEXT PATH '$.sku', qty INT PATH '$.qty')
	) AS jt ORDER BY jt.sku`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 2 {
		t.Fatalf("rows = %v", rs.Rows)
	}
	if rs.Rows[0][0].S != "A" || rs.Rows[0][1].I != 2 || rs.Rows[1][0].S != "B" || !rs.Rows[1][1].IsNull() {
		t.Fatalf("json_table rows = %v", rs.Rows)
	}

	// 路径不带 [*] 时也展开数组元素；根路径 $ 可用
	rs, err = db.Query(ctx, `SELECT jt.sku FROM JSON_TABLE(
		'{"items":[{"sku":"X"},{"sku":"Y"}]}', '$.items'
		COLUMNS (sku VARCHAR(16) PATH '$.sku')) AS jt ORDER BY jt.sku`, nil)
	if err != nil || len(rs.Rows) != 2 || rs.Rows[0][0].S != "X" || rs.Rows[1][0].S != "Y" {
		t.Fatalf("array path rows = %v (err %v)", rs.Rows, err)
	}

	rs, err = db.Query(ctx, `SELECT jt.v FROM JSON_TABLE(
		'{"a":{"b":[1,2]}}', '$.a.b[*]' COLUMNS (v INT PATH '$')) AS jt ORDER BY jt.v`, nil)
	if err != nil || len(rs.Rows) != 2 || rs.Rows[0][0].I != 1 || rs.Rows[1][0].I != 2 {
		t.Fatalf("root column path = %v (err %v)", rs.Rows, err)
	}

	// 空数组 / 缺失路径 → 0 行
	for _, src := range []string{`{"items":[]}`, `{"other":1}`} {
		rs, err = db.Query(ctx, `SELECT count(*) FROM JSON_TABLE('`+src+`', '$.items[*]'
			COLUMNS (sku TEXT PATH '$.sku')) AS jt`, nil)
		if err != nil || rs.Rows[0][0].I != 0 {
			t.Fatalf("%s: rows=%v err=%v", src, rs.Rows, err)
		}
	}

	// 与普通表 JOIN
	if _, err := db.Exec(ctx, "CREATE TABLE tag (sku VARCHAR(16))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO tag VALUES ('A')", nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, `SELECT jt.sku, t.sku FROM JSON_TABLE(
		'{"items":[{"sku":"A"},{"sku":"B"}]}', '$.items[*]' COLUMNS (sku TEXT PATH '$.sku')
	) AS jt JOIN tag t ON t.sku = jt.sku`, nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].S != "A" {
		t.Fatalf("join rows = %v (err %v)", rs.Rows, err)
	}

	// JSONB 列保留节点，可继续用 json_extract
	rs, err = db.Query(ctx, `SELECT json_extract(jt.item, '$.sku') FROM JSON_TABLE(
		'{"items":[{"sku":"Z"}]}', '$.items[*]' COLUMNS (item JSONB PATH '$')) AS jt`, nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].S != "Z" {
		t.Fatalf("jsonb column = %v (err %v)", rs.Rows, err)
	}

	// 语法错误提示
	if _, err := db.Query(ctx, `SELECT * FROM JSON_TABLE('{}', '$' , nope)`, nil); err == nil ||
		!strings.Contains(err.Error(), "JSON_TABLE") {
		t.Fatalf("bad syntax err = %v", err)
	}
}

// TestJSONTableLateral covers correlated JSON_TABLE: the source references
// the current collection row (c.$), with inner/left join semantics.
func TestJSONTableLateral(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c(id, $) VALUES
		(1, '{"id":1,"items":[{"sku":"A"},{"sku":"B"}]}'),
		(2, '{"id":2,"items":[{"sku":"C"}]}'),
		(3, '{"id":3}')`, nil); err != nil {
		t.Fatal(err)
	}
	// 逗号 = 横向连接：无 items 的文档被丢弃
	rs, err := db.Query(ctx, `SELECT c.id, jt.sku FROM c, JSON_TABLE(
		c.$, '$.items[*]' COLUMNS (sku TEXT PATH '$.sku')) jt
		ORDER BY c.id, jt.sku`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 3 {
		t.Fatalf("lateral rows = %v", rs.Rows)
	}
	want := [][2]string{{"1", "A"}, {"1", "B"}, {"2", "C"}}
	for i, w := range want {
		if intToString(int(rs.Rows[i][0].I)) != w[0] || rs.Rows[i][1].S != w[1] {
			t.Fatalf("row %d = %v, want %v", i, rs.Rows[i], w)
		}
	}
	// LEFT JOIN + ON true：无数组的文档保留一行 NULL
	rs, err = db.Query(ctx, `SELECT c.id, jt.sku FROM c LEFT JOIN JSON_TABLE(
		c.$, '$.items[*]' COLUMNS (sku TEXT PATH '$.sku')) jt ON true
		ORDER BY c.id, jt.sku`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 4 {
		t.Fatalf("left lateral rows = %v", rs.Rows)
	}
	if rs.Rows[3][0].I != 3 || !rs.Rows[3][1].IsNull() {
		t.Fatalf("left join null row = %v", rs.Rows[3])
	}
	// INNER JOIN + ON 过滤
	rs, err = db.Query(ctx, `SELECT c.id FROM c JOIN JSON_TABLE(
		c.$, '$.items[*]' COLUMNS (sku TEXT PATH '$.sku')) jt ON jt.sku = 'A'
		ORDER BY c.id`, nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 1 {
		t.Fatalf("inner lateral = %v (err %v)", rs.Rows, err)
	}
}
