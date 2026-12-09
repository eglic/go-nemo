// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

// TestJSONPrototypeValidation pins REQUIRED / ALLOW EXTRA / type checks for
// both `$` inserts and whole-document updates, including nested fields.
func TestJSONPrototypeValidation(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	ddl := `CREATE JSON TABLE v PROTOTYPE {
		id: BIGINT REQUIRED PRIMARY KEY,
		name: VARCHAR(16) REQUIRED,
		nested: { n: INT },
		items: OBJECT ARRAY { sku: TEXT }
	}`
	if _, err := db.Exec(ctx, ddl, nil); err != nil {
		t.Fatal(err)
	}
	badInsert := []struct{ sql, want string }{
		{`INSERT INTO v($) VALUES ('{"id":1}')`, "name is required"},
		{`INSERT INTO v($) VALUES ('{"id":1,"name":"x","extra":1}')`, "extra is not allowed"},
		{`INSERT INTO v($) VALUES ('{"id":1,"name":123}')`, "name expects"},
		{`INSERT INTO v(id, name) VALUES ('abc', 'x')`, "id expects"},
		{`INSERT INTO v($) VALUES ('{"id":1,"name":"x","nested":{"n":"bad"}}')`, "n expects"},
		{`INSERT INTO v($) VALUES ('{"id":1,"name":"x","items":[{"sku":1}]}')`, "sku expects"},
	}
	for _, c := range badInsert {
		if _, err := db.Exec(ctx, c.sql, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: err = %v, want %q", c.sql, err, c.want)
		}
	}
	// 合法文档（含嵌套/对象数组）
	if _, err := db.Exec(ctx, `INSERT INTO v($) VALUES ('{"id":1,"name":"x","nested":{"n":2},"items":[{"sku":"A"}]}')`, nil); err != nil {
		t.Fatalf("valid insert: %v", err)
	}
	// 整文档 UPDATE 同样校验，失败时文档保持不变
	before, _, err := db.jsonEngineIfExists().GetDocument("v", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE v SET $ = '{"id":1}' WHERE id = 1`, nil); err == nil ||
		!strings.Contains(err.Error(), "name is required") {
		t.Fatalf("update validation err = %v", err)
	}
	after, _, err := db.jsonEngineIfExists().GetDocument("v", 1)
	if err != nil || string(before) != string(after) {
		t.Fatalf("failed update changed document")
	}
	if _, err := db.Exec(ctx, `UPDATE v SET $ = '{"id":1,"name":"y"}' WHERE id = 1`, nil); err != nil {
		t.Fatalf("valid update: %v", err)
	}
	rs, err := db.Query(ctx, "SELECT name FROM v", nil)
	if err != nil || rs.Rows[0][0].S != "y" {
		t.Fatalf("name after update = %v (err %v)", rs.Rows, err)
	}
}

// TestJSONInternalColumnsHidden checks SELECT * omits __id/__version while
// explicit selection still works.
func TestJSONInternalColumnsHidden(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE h PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO h(id, $) VALUES (1, '{"id":1,"n":2}')`, nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT * FROM h", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range rs.Columns {
		if name == "__id" || name == "__version" {
			t.Fatalf("SELECT * leaked internal column %q (%v)", name, rs.Columns)
		}
	}
	rs, err = db.Query(ctx, "SELECT __id, __version FROM h", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 1 || rs.Rows[0][1].I != 1 {
		t.Fatalf("explicit internals = %v (err %v)", rs.Rows, err)
	}
}

// TestJSONMetadataColumns checks information_schema exposes prototype fields.
func TestJSONMetadataColumns(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE m PROTOTYPE {
		id: BIGINT REQUIRED PRIMARY KEY,
		name: VARCHAR(16)
	} ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT column_name, data_type, is_nullable, is_primary_key FROM metadata.columns WHERE table_name = 'm' ORDER BY ordinal_position", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 2 {
		t.Fatalf("columns = %v", rs.Rows)
	}
	if rs.Rows[0][0].S != "id" || rs.Rows[0][1].S != "BIGINT" || rs.Rows[0][2].Kind != TypeBoolean || rs.Rows[0][2].I != 0 || rs.Rows[0][3].I != 1 {
		t.Fatalf("id column = %v", rs.Rows[0])
	}
	if rs.Rows[1][0].S != "name" || rs.Rows[1][1].S != "VARCHAR" {
		t.Fatalf("name column = %v", rs.Rows[1])
	}
}
