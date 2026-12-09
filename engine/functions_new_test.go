// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestNewJSONMutatorsAndCipher(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	rs, err := db.Query(ctx, `SELECT
		json_object_set('{}', 'a', 1),
		json_object_unset('{"a":1,"b":2}', 'a'),
		json_array_push('[]', 'x'),
		json_array_pop('[1,2,3]'),
		json_array_shift('[1,2,3]'),
		nss_cipher_generate(12),
		nss_cipher_evaluate('password')`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 {
		t.Fatalf("rows = %+v", rs.Rows)
	}
	if got := rs.Rows[0][0].String(); got != `{"a":1}` {
		t.Fatalf("object set = %q", got)
	}
	if got := rs.Rows[0][1].String(); got != `{"b":2}` {
		t.Fatalf("object unset = %q", got)
	}
	if got := rs.Rows[0][2].String(); got != `["x"]` {
		t.Fatalf("array push = %q", got)
	}
	if got := rs.Rows[0][3].String(); got != `[1,2]` {
		t.Fatalf("array pop = %q", got)
	}
	if got := rs.Rows[0][4].String(); got != `[2,3]` {
		t.Fatalf("array shift = %q", got)
	}
	if got := len(rs.Rows[0][5].String()); got != 12 {
		t.Fatalf("cipher length = %d", got)
	}
	if rs.Rows[0][6].String() == "" {
		t.Fatal("cipher evaluate empty")
	}
}

func TestCaseModeColumns(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE x (lower_name VARCHAR(16) LOWER, upper_code VARCHAR(1024) UPPER)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO x VALUES ('AbC', 'xyZ')", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT lower_name, upper_code FROM x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rows[0][0].String() != "abc" || rs.Rows[0][1].String() != "XYZ" {
		t.Fatalf("case mode = %+v", rs.Rows)
	}
	if _, err := db.Exec(ctx, "UPDATE x SET lower_name='Q'", nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "SELECT lower_name FROM x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rows[0][0].String() != "q" {
		t.Fatalf("case update = %+v", rs.Rows)
	}
}

func TestShowTablesAndDescribe(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id BIGINT PRIMARY KEY AUTOINCREMENT, name VARCHAR(10) COMMENT 'n', code VARCHAR(1024) UPPER)", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SHOW TABLES", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "t" {
		t.Fatalf("show tables = %+v", rs.Rows)
	}
	rs, err = db.Query(ctx, "DESCRIBE t", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 3 || rs.Rows[1][0].String() != "name" || rs.Rows[2][5].String() != "UPPER" {
		t.Fatalf("describe = %+v", rs.Rows)
	}
}
