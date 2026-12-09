// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

// TestArraySurvivesStorageRoundTrip is a regression test for ARRAY values
// losing their elements after cloning: cloneValue used to store the named Row
// type in Value.Extra, which broke every Extra.([]Value) assertion, so stored
// arrays came back empty.
func TestArraySurvivesStorageRoundTrip(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE a (id INTEGER PRIMARY KEY, arr ARRAY)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO a (id, arr) VALUES (?, string_to_array(?, ','))", []any{1, "a,b,c"}); err != nil {
		t.Fatal(err)
	}
	check := func(db *DB) {
		rs, err := db.Query(ctx, "SELECT array_length(arr), arr FROM a WHERE id = 1", nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := rs.Rows[0][0].I; got != 3 {
			t.Fatalf("array_length after storage = %d, want 3", got)
		}
		vals, ok := rs.Rows[0][1].Extra.([]Value)
		if !ok || len(vals) != 3 || vals[0].S != "a" || vals[2].S != "c" {
			t.Fatalf("stored array = %#v, want [a b c]", rs.Rows[0][1])
		}
	}
	check(db)
	// 关闭重开后仍完整（磁盘编解码路径）
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check(db)
	// 更新后仍完整
	if _, err := db.Exec(ctx, "UPDATE a SET arr = string_to_array(?, ',') WHERE id = 1", []any{"x,y"}); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT array_length(arr) FROM a WHERE id = 1", nil)
	if err != nil || rs.Rows[0][0].I != 2 {
		t.Fatalf("updated array length = %v (err %v), want 2", rs.Rows, err)
	}
}
