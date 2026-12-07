// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestPointTypeAndPrecision(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, sql := range []string{
		"CREATE TABLE places (id INTEGER, loc POINT)",
		"INSERT INTO places VALUES (1, POINT(0.1))",
		"INSERT INTO places VALUES (2, POINT(0.1, 0.2))",
		"INSERT INTO places VALUES (3, POINT(0.1, 0.2, 0.3))",
	} {
		if _, err := db.Exec(ctx, sql, nil); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	rs, err := db.Query(ctx, "SELECT loc FROM places ORDER BY id", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := db.DisplayString(rs.Rows[0][0]); got != "POINT(0.100000)" {
		t.Fatalf("default point display = %q", got)
	}
	if _, err := db.Exec(ctx, "SET @@POINT_PRECISION = 2", nil); err != nil {
		t.Fatal(err)
	}
	if got := db.DisplayString(rs.Rows[2][0]); got != "POINT(0.10, 0.20, 0.30)" {
		t.Fatalf("point display precision = %q", got)
	}
	if got := scalarString(t, db, "SELECT @@POINT_PRECISION"); got != "2" {
		t.Fatalf("@@POINT_PRECISION = %q", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	rs, err = db.Query(ctx, "SELECT loc FROM places ORDER BY id", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := db.DisplayString(rs.Rows[1][0]); got != "POINT(0.100000, 0.200000)" {
		t.Fatalf("reopened point display = %q", got)
	}
}

func TestDecimalPrecisionAndLongAlias(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, sql := range []string{
		"CREATE TABLE vals (id LONG, amount NUMERIC)",
		"INSERT INTO vals VALUES (1, 123.456789)",
	} {
		if _, err := db.Exec(ctx, sql, nil); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := db.Query(ctx, "SELECT id, amount FROM vals", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := db.DisplayString(rs.Rows[0][0]); got != "1" {
		t.Fatalf("LONG value = %q", got)
	}
	if got := db.DisplayString(rs.Rows[0][1]); got != "123.456789" {
		t.Fatalf("decimal default = %q", got)
	}
	if _, err := db.Exec(ctx, "SET @@DECIMAL_PRECISION = 2", nil); err != nil {
		t.Fatal(err)
	}
	if got := db.DisplayString(rs.Rows[0][1]); got != "123.46" {
		t.Fatalf("decimal precision = %q", got)
	}
	if _, err := db.Exec(ctx, "SET @@DECIMAL_PRECISION = 8", nil); err != nil {
		t.Fatal(err)
	}
	if got := db.DisplayString(rs.Rows[0][1]); got != "123.456789" {
		t.Fatalf("decimal reset = %q", got)
	}
}

func TestPointRejectsWrongArity(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Query(ctx, "SELECT POINT()", nil); err == nil {
		t.Fatal("POINT() accepted")
	}
	if _, err := db.Query(ctx, "SELECT POINT(1,2,3,4)", nil); err == nil {
		t.Fatal("4D POINT accepted")
	}
	if _, err := db.Query(ctx, "SELECT POINT('x')", nil); err == nil {
		t.Fatal("invalid POINT coordinate accepted")
	}
}

func scalarString(t *testing.T, db *DB, sql string) string {
	t.Helper()
	rs, err := db.Query(context.Background(), sql, nil)
	if err != nil {
		t.Fatal(err)
	}
	return db.DisplayString(rs.Rows[0][0])
}
