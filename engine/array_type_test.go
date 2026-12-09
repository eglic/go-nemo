// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

func arrayLen(t *testing.T, rs ResultSet, row int) int {
	t.Helper()
	if row >= len(rs.Rows) || len(rs.Rows[row]) == 0 {
		t.Fatalf("result row %d missing: %+v", row, rs.Rows)
	}
	return len(arrayValues(rs.Rows[row][0]))
}

// TestArrayTypeSpec covers ARRAY(SUBTYPE, LEN): allowed subtypes, declaration
// limits, and ALTER paths.
func TestArrayTypeSpec(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	for _, sql := range []string{
		"CREATE TABLE a1 (id INTEGER PRIMARY KEY, v ARRAY(BIGINT,5))",
		"CREATE TABLE a2 (v ARRAY(INT,128))",
		"CREATE TABLE a3 (v ARRAY(DTIMESTAMP,4))",
		"CREATE TABLE a4 (v ARRAY(DOUBLE,2))",
	} {
		if _, err := db.Exec(ctx, sql, nil); err != nil {
			t.Fatalf("%q rejected: %v", sql, err)
		}
	}
	bad := []struct{ sql, want string }{
		{"CREATE TABLE b1 (v ARRAY)", "ARRAY requires"},
		{"CREATE TABLE b2 (v ARRAY(INT))", "ARRAY requires"},
		{"CREATE TABLE b3 (v ARRAY(INT,0))", "ARRAY length must be"},
		{"CREATE TABLE b4 (v ARRAY(INT,129))", "ARRAY length must be"},
		{"CREATE TABLE b5 (v ARRAY(TEXT,5))", "does not support subtype TEXT"},
		{"CREATE TABLE b6 (v ARRAY(VARCHAR(8),5))", "does not support subtype"},
		{"CREATE TABLE b7 (v ARRAY(NUMERIC,5))", "does not support subtype"},
		{"CREATE TABLE b8 (v ARRAY(ARRAY,5))", "does not support subtype"},
		{"CREATE TABLE b9 (v ARRAY(no_such_enum,5))", "unknown enum type"},
	}
	for _, c := range bad {
		if _, err := db.Exec(ctx, c.sql, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%q: err = %v, want %q", c.sql, err, c.want)
		}
	}
	// ALTER：ADD 与 ALTER COLUMN TYPE 同规则
	if _, err := db.Exec(ctx, "ALTER TABLE a1 ADD COLUMN w ARRAY(DOUBLE,2)", nil); err != nil {
		t.Fatalf("ALTER ADD ARRAY rejected: %v", err)
	}
	if _, err := db.Exec(ctx, "ALTER TABLE a1 ADD COLUMN bad ARRAY(TEXT,2)", nil); err == nil {
		t.Fatal("ALTER ADD ARRAY(TEXT) accepted")
	}
	if _, err := db.Exec(ctx, "ALTER TABLE a4 ALTER COLUMN v TYPE ARRAY(BIGINT,3)", nil); err != nil {
		t.Fatalf("ALTER COLUMN TYPE ARRAY rejected: %v", err)
	}
	// Catalog 暴露元素类型与长度
	cat, err := db.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, ti := range cat.Tables {
		if ti.Name != "main.a1" && ti.Name != "a1" {
			continue
		}
		if ti.Columns[1].Type != "ARRAY" || ti.Columns[1].ElemType != "BIGINT" || ti.Columns[1].Length != 5 {
			t.Fatalf("catalog ARRAY column = %+v", ti.Columns[1])
		}
	}
}

// TestArrayEnumAndLiteral covers ENUM element subtypes and [..] literals with
// type inference.
func TestArrayEnumAndLiteral(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TYPE mood AS ENUM ('happy','sad')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE e (id INTEGER PRIMARY KEY, m ARRAY(mood,4))", nil); err != nil {
		t.Fatalf("ARRAY(mood,4) rejected: %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO e (id, m) VALUES (1, ['happy','sad'])", nil); err != nil {
		t.Fatalf("enum array insert: %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO e (id, m) VALUES (2, ['happy','nope'])", nil); err == nil || !strings.Contains(err.Error(), "invalid mood value") {
		t.Fatalf("bad enum element err = %v", err)
	}

	// 字面量推断
	cases := []struct {
		sql  string
		n    int
		kind Type
	}{
		{"SELECT [1,2,3]", 3, TypeBigInt},
		{"SELECT [1, 2.5]", 2, TypeDouble},
		{"SELECT ['a','b']", 2, TypeText},
		{"SELECT [true,false]", 2, TypeBoolean},
		{"SELECT []", 0, TypeInvalid},
	}
	for _, c := range cases {
		rs, err := db.Query(ctx, c.sql, nil)
		if err != nil {
			t.Fatalf("%q: %v", c.sql, err)
		}
		if got := arrayLen(t, rs, 0); got != c.n {
			t.Fatalf("%q: len = %d, want %d", c.sql, got, c.n)
		}
		if c.n > 0 {
			if got := rs.Rows[0][0].Extra.([]Value)[0].Kind; got != c.kind {
				t.Fatalf("%q: element kind = %v, want %v", c.sql, got, c.kind)
			}
		}
	}
	if _, err := db.Query(ctx, "SELECT [1,'a']", nil); err == nil || !strings.Contains(err.Error(), "cannot infer ARRAY element type") {
		t.Fatalf("mixed literal err = %v", err)
	}

	// 字面量写入声明列：元素转换与长度
	if _, err := db.Exec(ctx, "CREATE TABLE n (id INTEGER PRIMARY KEY, v ARRAY(BIGINT,3))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO n (id, v) VALUES (1, [1,2,3])", nil); err != nil {
		t.Fatalf("literal insert: %v", err)
	}
	rs, err := db.Query(ctx, "SELECT v FROM n WHERE id = 1", nil)
	if err != nil || arrayLen(t, rs, 0) != 3 {
		t.Fatalf("stored literal = %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO n (id, v) VALUES (2, [1,2,3,4])", nil); err == nil || !strings.Contains(err.Error(), "exceeds maximum 3") {
		t.Fatalf("declared length err = %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO n (id, v) VALUES (3, ['x'])", nil); err == nil || !strings.Contains(err.Error(), "ARRAY element 1") {
		t.Fatalf("element cast err = %v", err)
	}
	if _, err := db.Exec(ctx, "UPDATE n SET v = [4,5] WHERE id = 1", nil); err != nil {
		t.Fatalf("literal update: %v", err)
	}
}

// TestArrayNoNesting pins the "arrays are flat" rule: nested array literals and
// functions that would produce an array element are rejected at runtime.
func TestArrayNoNesting(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE n (id INTEGER PRIMARY KEY, v ARRAY(BIGINT,4))", nil); err != nil {
		t.Fatal(err)
	}
	cases := []string{
		"SELECT [[1,2],[3]]",
		"SELECT array_append([1], [2])",
		"SELECT array_prepend([2], [1])",
		"INSERT INTO n (id, v) VALUES (1, [[1]])",
	}
	for _, sql := range cases {
		var err error
		if strings.HasPrefix(sql, "SELECT") {
			_, err = db.Query(ctx, sql, nil)
		} else {
			_, err = db.Exec(ctx, sql, nil)
		}
		if err == nil || !strings.Contains(err.Error(), "nested ARRAY is not supported") {
			t.Fatalf("%q: err = %v, want nested-array rejection", sql, err)
		}
	}
	// 扁平操作仍然正常
	rs, err := db.Query(ctx, "SELECT array_concat([1,2],[3])", nil)
	if err != nil || arrayLen(t, rs, 0) != 3 {
		t.Fatalf("flat concat = %v (err %v)", rs.Rows, err)
	}
}

// TestArrayFunctionSet pins the renamed/removed array function surface.
func TestArrayFunctionSet(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	scalar := func(sql string) Value {
		t.Helper()
		rs, err := db.Query(ctx, sql, nil)
		if err != nil {
			t.Fatalf("%q: %v", sql, err)
		}
		return rs.Rows[0][0]
	}
	if v := scalar("SELECT array_join([1,2,3])"); v.S != "1,2,3" {
		t.Fatalf("array_join default = %q", v.S)
	}
	if v := scalar("SELECT array_join([1,2,3], '-')"); v.S != "1-2-3" {
		t.Fatalf("array_join delim = %q", v.S)
	}
	if v := scalar("SELECT array_empty([])"); v.I != 1 {
		t.Fatalf("array_empty([]) = %v", v)
	}
	if v := scalar("SELECT array_empty([1])"); v.I != 0 {
		t.Fatalf("array_empty([1]) = %v", v)
	}
	if v := scalar("SELECT array_unique([1,1,2])"); len(arrayValues(v)) != 2 {
		t.Fatalf("array_unique = %v", v)
	}
	if v := scalar("SELECT array_length(string_split('a,b,c', ','))"); v.I != 3 {
		t.Fatalf("string_split length = %v", v)
	}
	for _, name := range []string{
		"string_to_array('a,b', ',')",
		"array_cardinality([1])",
		"array_dims([1])",
		"array_ndims([1])",
		"array_is_empty([])",
		"array_to_string([1], ',')",
		"array_distinct([1])",
	} {
		if _, err := db.Query(ctx, "SELECT "+name, nil); err == nil || !strings.Contains(err.Error(), "unknown function") {
			t.Fatalf("%s: err = %v, want unknown function", name, err)
		}
	}
}
