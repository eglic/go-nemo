// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// TestUniqueConflictAfterBulkInsert keeps the unique-key cache honest: the
// cache is built once and extended per inserted row, so conflicts across
// statements (and inside one transaction) must still be detected.
func TestUniqueConflictAfterBulkInsert(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p0Exec(t, db, "CREATE TABLE c (id INTEGER PRIMARY KEY, u VARCHAR(1024) UNIQUE)")

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 500; i++ {
		if _, err := tx.Exec(context.Background(), "INSERT INTO c (id, u) VALUES (?, ?)", []any{i, fmt.Sprintf("k%d", i)}); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	// 同一事务内的重复主键与重复 UNIQUE 都必须被拒。
	if _, err := tx.Exec(context.Background(), "INSERT INTO c (id, u) VALUES (?, ?)", []any{250, "new"}); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("expected primary-key conflict, got %v", err)
	}
	if _, err := tx.Exec(context.Background(), "INSERT INTO c (id, u) VALUES (?, ?)", []any{600, "k250"}); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("expected unique conflict, got %v", err)
	}
	// ON CONFLICT DO NOTHING 不占行；DO UPDATE 改写既有行。
	if _, err := tx.Exec(context.Background(), "INSERT INTO c (id, u) VALUES (?, ?) ON CONFLICT DO NOTHING", []any{250, "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), "INSERT INTO c (id, u) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET u = excluded.u", []any{250, "renamed"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	rs, err := db.Query(context.Background(), "SELECT count(*) FROM c", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rows[0][0].I != 500 {
		t.Fatalf("row count after conflicts = %d, want 500", rs.Rows[0][0].I)
	}
	rs, err = db.Query(context.Background(), "SELECT u FROM c WHERE id = 250", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].S != "renamed" {
		t.Fatalf("ON CONFLICT DO UPDATE left %v, want renamed", rs.Rows)
	}

	// 提交后新建事务（新视图）仍能发现跨事务冲突。
	if _, err := db.Exec(context.Background(), "INSERT INTO c (id, u) VALUES (?, ?)", []any{700, "k1"}); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("expected unique conflict after commit, got %v", err)
	}
}
