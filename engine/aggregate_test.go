// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

// TestSumKeepsIntegerSemantics pins SUM() returning an integer for integer
// inputs (big ints must not go through float64) and erroring on overflow.
func TestSumKeepsIntegerSemantics(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p0Exec(t, db, "CREATE TABLE s (v BIGINT)")

	q := func(sql string) (ResultSet, error) {
		return db.Query(context.Background(), sql, nil)
	}
	sumOf := func(sql string) (Value, error) {
		rs, err := q(sql)
		if err != nil {
			return NullValue(), err
		}
		if len(rs.Rows) != 1 || len(rs.Rows[0]) != 1 {
			t.Fatalf("unexpected result shape for %q", sql)
		}
		return rs.Rows[0][0], nil
	}

	// 2^53+1 与 2：用 float64 相加会丢 1，整数和必须精确。
	p0Exec(t, db, "INSERT INTO s (v) VALUES (9007199254740993), (2)")
	v, err := sumOf("SELECT sum(v) FROM s")
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != TypeBigInt || v.I != 9007199254740995 {
		t.Fatalf("integer sum = %s (kind %v), want 9007199254740995 as integer", v.String(), v.Kind)
	}

	// 浮点输入仍返回浮点。
	p0Exec(t, db, "CREATE TABLE f (v REAL)")
	p0Exec(t, db, "INSERT INTO f (v) VALUES (1), (2), (0.5)")
	v, err = sumOf("SELECT sum(v) FROM f")
	if err != nil {
		t.Fatal(err)
	}
	if !isFloatKind(v.Kind) || v.F != 3.5 {
		t.Fatalf("float sum = %s, want 3.5 as float", v.String())
	}

	// 整数溢出必须报错，而不是回绕或退化成浮点。
	p0Exec(t, db, "DELETE FROM s")
	p0Exec(t, db, "INSERT INTO s (v) VALUES (9223372036854775807), (1)")
	if _, err := sumOf("SELECT sum(v) FROM s"); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("expected integer overflow error, got %v", err)
	}
}
