// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestJSONPrototypeDictField(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE {
		id: UUID REQUIRED PRIMARY KEY,
		args: DICT
	}`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c($) VALUES ('{"id":"550e8400-e29b-41d4-a716-446655440000","args":{"n":1,"s":"x"}}')`, nil); err != nil {
		t.Fatalf("insert dict: %v", err)
	}
	rs, err := db.Query(ctx, "SELECT args FROM c", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].Kind != TypeDict {
		t.Fatalf("args = %+v", rs.Rows)
	}
	m, _ := rs.Rows[0][0].Extra.(map[string]Value)
	if m["n"].Kind != TypeBigInt || m["n"].I != 1 || m["s"].S != "x" {
		t.Fatalf("dict = %#v", m)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c($) VALUES ('{"id":"550e8400-e29b-41d4-a716-446655440001","args":[1]}')`, nil); err == nil {
		t.Fatal("DICT field should reject array")
	}
}
