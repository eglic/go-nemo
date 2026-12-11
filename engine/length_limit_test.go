// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

// TestDDLLengthLimits pins the declared-length caps: CHAR(512), VARCHAR(1024)
// codepoints, BYTEA(512) bytes, at CREATE and ALTER time.
func TestDDLLengthLimits(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	if _, err := db.Exec(ctx, "CREATE TABLE l1 (a CHAR(512), b VARCHAR(1024), c BYTEA(512))", nil); err != nil {
		t.Fatalf("boundary definitions rejected: %v", err)
	}
	cases := []struct{ sql, want string }{
		{"CREATE TABLE l2 (a CHAR(513))", "CHAR"},
		{"CREATE TABLE l3 (b VARCHAR(1025))", "VARCHAR"},
		{"CREATE TABLE l4 (c BYTEA(513))", "BYTEA"},
		{"ALTER TABLE l1 ADD COLUMN d VARCHAR(1025)", "VARCHAR"},
		{"ALTER TABLE l1 ALTER COLUMN b TYPE VARCHAR(1025)", "VARCHAR"},
		{"ALTER TABLE l1 ALTER COLUMN a TYPE CHAR(513)", "CHAR"},
	}
	for _, c := range cases {
		_, err := db.Exec(ctx, c.sql, nil)
		if err == nil || !strings.Contains(err.Error(), "NEMO 引擎限制") || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%q: err = %v, want NEMO length limit on %s", c.sql, err, c.want)
		}
	}
}

// TestLengthOverflowModes checks the default (strict) error and the
// @@length_strict=off truncation switch for INSERT and UPDATE.
func TestLengthOverflowModes(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INTEGER PRIMARY KEY, s VARCHAR(4), b BYTEA(4))", nil); err != nil {
		t.Fatal(err)
	}
	insert := func(id int, s string, b []byte) error {
		_, err := db.Exec(ctx, "INSERT INTO t (id, s, b) VALUES (?, ?, ?)", []any{id, s, b})
		return err
	}

	// 默认：报错
	if err := insert(1, "abcdef", nil); err == nil || !strings.Contains(err.Error(), "value too long for t.s(4)") {
		t.Fatalf("default mode: err = %v, want value-too-long", err)
	}

	// 切到截断：字符按码点、字节按字节截断
	if _, err := db.Exec(ctx, "SET @@length_strict = off", nil); err != nil {
		t.Fatal(err)
	}
	if err := insert(2, "abcdef", []byte{1, 2, 3, 4, 5, 6}); err != nil {
		t.Fatalf("truncate mode insert: %v", err)
	}
	rs, err := db.Query(ctx, "SELECT s, b FROM t WHERE id = 2", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := rs.Rows[0][0].S; got != "abcd" {
		t.Fatalf("truncated text = %q, want abcd", got)
	}
	if got := rs.Rows[0][1].B; len(got) != 4 || got[3] != 4 {
		t.Fatalf("truncated bytes = %v, want first 4", got)
	}

	// UPDATE 也走同一开关
	if err := insert(3, "ok", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE t SET s = ? WHERE id = 3", []any{"123456"}); err != nil {
		t.Fatalf("truncate update: %v", err)
	}
	rs, err = db.Query(ctx, "SELECT s FROM t WHERE id = 3", nil)
	if err != nil || rs.Rows[0][0].S != "1234" {
		t.Fatalf("updated text = %v (err %v), want 1234", rs.Rows, err)
	}

	// 切回报错
	if _, err := db.Exec(ctx, "SET @@length_strict = on", nil); err != nil {
		t.Fatal(err)
	}
	if err := insert(4, "abcdef", nil); err == nil || !strings.Contains(err.Error(), "value too long") {
		t.Fatalf("back to error: err = %v", err)
	}
	if _, err := db.Exec(ctx, "SET @@length_strict = maybe", nil); err == nil {
		t.Fatal("invalid @@length_strict value accepted")
	}

	// 变量可见且可写
	found := false
	for _, v := range db.SystemVariables() {
		if v.Name == "@@length_strict" {
			found = true
			if v.Value != "on" || !v.Writable {
				t.Fatalf("@@length_strict = %+v, want on/writable", v)
			}
		}
	}
	if !found {
		t.Fatal("@@length_strict missing from SystemVariables")
	}
	names := map[string]bool{}
	for _, v := range db.SystemVariables() {
		names[v.Name] = true
	}
	for _, name := range []string{"@@nemo_cache_size", "@@json_cache_size", "@@fifo_cache_size"} {
		if !names[name] {
			t.Fatalf("%s missing from SystemVariables", name)
		}
	}
}

// TestAlterColumnLengthApplied checks ALTER COLUMN TYPE keeps the declared
// length (previously only the type was carried over).
func TestAlterColumnLengthApplied(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE a (v VARCHAR(16))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "ALTER TABLE a ALTER COLUMN v TYPE VARCHAR(2)", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT character_maximum_length FROM metadata.columns WHERE table_name = 'a' AND column_name = 'v'", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := rs.Rows[0][0].I; got != 2 {
		t.Fatalf("declared length = %d, want 2", got)
	}
	if _, err := db.Exec(ctx, "INSERT INTO a (v) VALUES ('abc')", nil); err == nil || !strings.Contains(err.Error(), "value too long") {
		t.Fatalf("length not enforced after ALTER: %v", err)
	}
}
