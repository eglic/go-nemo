// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"encoding/json"
	"testing"
)

func TestJSONTableBasic(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE user_setting PROTOTYPE {
		user_id: BIGINT REQUIRED PRIMARY KEY,
		view: { size: INT, lang: TEXT }
	} ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO user_setting(user_id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO user_setting(user_id, $) VALUES (2, '{\"user_id\":2,\"view\":{\"size\":5}}')", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT user_setting.$.view.size FROM user_setting WHERE user_id = 2", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "5" {
		t.Fatalf("nested path = %+v", rs.Rows)
	}
	if _, err := db.Exec(ctx, "INSERT INTO user_setting(user_id, $) VALUES (3, '{\"user_id\":3,\"items\":[{\"sku\":\"A\"},{\"sku\":\"B\"}]}')", nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "SELECT user_setting.$.items[1].sku FROM user_setting WHERE user_id = 3", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "B" {
		t.Fatalf("array path = %+v", rs.Rows)
	}
	rs, err = db.Query(ctx, "SELECT $ FROM user_setting WHERE user_id = 1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 {
		t.Fatalf("rows = %+v", rs.Rows)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(rs.Rows[0][0].S), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["user_id"] != float64(1) {
		t.Fatalf("doc = %+v", doc)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err = db.Query(ctx, "SELECT $ FROM user_setting", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 3 {
		t.Fatalf("reopened rows = %+v", rs.Rows)
	}
}

func TestAlterJSONPrototypeAdd(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE JSON TABLE t PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "ALTER JSON TABLE t MODIFY PROTOTYPE ADD $.avatar STRING REQUIRED DEFAULT ''", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t(id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT t.$.avatar FROM t", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "" {
		t.Fatalf("altered prototype = %+v", rs.Rows)
	}
}

func TestJSONObjectArrayChildTable(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE t PROTOTYPE {
		id: BIGINT REQUIRED PRIMARY KEY,
		items: OBJECT ARRAY { sku: TEXT, qty: INT }
	} ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO t(id, $) VALUES (1, '{"id":1,"items":[{"sku":"A","qty":2},{"sku":"B","qty":3}]}')`, nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT sku, qty FROM t__items ORDER BY __ordinal", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 2 || rs.Rows[1][0].String() != "B" {
		t.Fatalf("child rows = %+v", rs.Rows)
	}
	if _, err := db.Exec(ctx, `UPDATE t SET $ = '{"id":1,"items":[{"sku":"C","qty":9}]}' WHERE id = 1`, nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "SELECT sku, qty FROM t__items ORDER BY __ordinal", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "C" {
		t.Fatalf("updated child rows = %+v", rs.Rows)
	}
}
