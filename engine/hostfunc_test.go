// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestHostFunctionInjection(t *testing.T) {
	db, err := OpenWithOptions(t.TempDir(), OpenOptions{HostFunctions: []HostFunctionSpec{
		{Name: "host_add", MinArgs: 2, MaxArgs: 2, Fn: func(_ context.Context, _ *DB, a []Value) (Value, error) {
			return IntValue(a[0].I + a[1].I), nil
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err := db.Query(context.Background(), "SELECT host_add(2,3)", nil)
	if err != nil || rs.Rows[0][0].I != 5 {
		t.Fatalf("host_add = %+v (err %v)", rs.Rows, err)
	}
	if _, err := db.Query(context.Background(), "SELECT host_add(1)", nil); err == nil {
		t.Fatal("arity accepted")
	}
	if err := db.RegisterHostFunction(HostFunctionSpec{Name: "host_add", MinArgs: 2, MaxArgs: 2, Fn: func(context.Context, *DB, []Value) (Value, error) { return IntValue(9), nil }}); err == nil {
		t.Fatal("duplicate accepted")
	}
	if err := db.RegisterHostFunction(HostFunctionSpec{Name: "host_upper", MinArgs: 1, Fn: func(_ context.Context, _ *DB, a []Value) (Value, error) {
		return StringValue(a[0].String()), nil
	}}); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(context.Background(), "SELECT host_upper('x')", nil)
	if err != nil || rs.Rows[0][0].S != "x" {
		t.Fatalf("post-open = %+v (err %v)", rs.Rows, err)
	}
	if err := db.RegisterHostFunction(HostFunctionSpec{Name: "panic_fn", Fn: func(context.Context, *DB, []Value) (Value, error) { panic("boom") }}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Query(context.Background(), "SELECT panic_fn()", nil); err == nil {
		t.Fatal("panic escaped")
	}
}
