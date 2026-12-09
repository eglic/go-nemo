// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func tokens(n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = fmt.Sprintf("v%d", i)
	}
	return strings.Join(parts, ",")
}

// TestArrayElementLimit pins the runtime ARRAY cap (128 elements): array
// constructors reject oversize results, and the row write path re-checks.
func TestArrayElementLimit(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE a (id INTEGER PRIMARY KEY, arr ARRAY)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO a (id, arr) VALUES (?, string_to_array(?, ','))", []any{1, tokens(128)}); err != nil {
		t.Fatalf("128 elements rejected: %v", err)
	}
	var n int64
	rs, err := db.Query(ctx, "SELECT array_length(arr) FROM a WHERE id = 1", nil)
	if err != nil || rs.Rows[0][0].I != 128 {
		t.Fatalf("array_length = %v (err %v), want 128", rs.Rows, err)
	}
	_ = n

	cases := []struct {
		sql  string
		args []any
		want string
	}{
		{"INSERT INTO a (id, arr) VALUES (?, string_to_array(?, ','))", []any{2, tokens(129)}, "ARRAY length 129 exceeds maximum 128"},
		{"SELECT string_to_array(?, ',')", []any{tokens(129)}, "ARRAY length 129 exceeds maximum 128"},
		{"SELECT array_append(string_to_array(?, ','), 1)", []any{tokens(128)}, "ARRAY length 129 exceeds maximum 128"},
		{"SELECT array_concat(string_to_array(?, ','), string_to_array(?, ','))", []any{tokens(100), tokens(100)}, "ARRAY length 200 exceeds maximum 128"},
		{"UPDATE a SET arr = string_to_array(?, ',') WHERE id = 1", []any{tokens(129)}, "ARRAY length 129 exceeds maximum 128"},
	}
	for _, c := range cases {
		var err error
		if strings.HasPrefix(c.sql, "SELECT") {
			_, err = db.Query(ctx, c.sql, c.args)
		} else {
			_, err = db.Exec(ctx, c.sql, c.args)
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%q: err = %v, want %q", c.sql, err, c.want)
		}
	}

	// 更新到 128 仍允许
	if _, err := db.Exec(ctx, "UPDATE a SET arr = string_to_array(?, ',') WHERE id = 1", []any{tokens(128)}); err != nil {
		t.Fatalf("update to 128 rejected: %v", err)
	}
}
