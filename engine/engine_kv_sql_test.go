// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

func TestKVSQL(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	rs, err := db.Query(ctx, "SELECT kv_set('a','1'), kv_get('a'), kv_exists('a')", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 1 || rs.Rows[0][1].S != "1" {
		t.Fatalf("kv set/get = %v (err %v)", rs.Rows, err)
	}
	if rs, err := db.Query(ctx, "SELECT kv_incr('n', 3), kv_incr('n', 2)", nil); err != nil || rs.Rows[0][1].I != 5 {
		t.Fatalf("kv incr = %v (err %v)", rs.Rows, err)
	}
	if rs, err := db.Query(ctx, "KV SCAN 'a' LIMIT 10", nil); err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].S != "a" {
		t.Fatalf("kv scan = %v (err %v)", rs.Rows, err)
	}
	if rs, err := db.Query(ctx, "KV STAT", nil); err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I < 2 {
		t.Fatalf("kv stat = %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Query(ctx, "KV COMPACT", nil); err != nil {
		t.Fatal(err)
	}
	if rs, err := db.Query(ctx, "SELECT kv_del('a'), kv_get('a')", nil); err != nil || rs.Rows[0][0].I != 1 || !rs.Rows[0][1].IsNull() {
		t.Fatalf("kv del = %v (err %v)", rs.Rows, err)
	}
	// 显式事务内禁止 KV
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Query(ctx, "SELECT kv_set('x','y')", nil); err == nil ||
		!strings.Contains(strings.ToLower(err.Error()), "transaction") {
		t.Fatalf("kv in tx err = %v", err)
	}
	_ = tx.Rollback()
}

func TestKVReadOnlySQL(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Query(ctx, "SELECT kv_set('k','v')", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := OpenWithOptions(dir, OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	rs, err := ro.Query(ctx, "SELECT kv_get('k')", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].S != "v" {
		t.Fatalf("readonly kv get = %v (err %v)", rs.Rows, err)
	}
	if _, err := ro.Query(ctx, "SELECT kv_set('k','x')", nil); err == nil {
		t.Fatal("readonly kv set accepted")
	}
}
