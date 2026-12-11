// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

func TestBuiltinFunctionsRegisteredInMaster(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	byName := func() map[string]MasterFunction {
		t.Helper()
		out := make(map[string]MasterFunction)
		for _, f := range db.MasterFunctions() {
			out[f.Name] = f
		}
		return out
	}
	funcs := byName()
	for name, want := range map[string]string{
		"abs":                 "type",
		"json_extract":        "json_row",
		"passwd":              "system",
		"nss_cipher_evaluate": "system",
	} {
		f, ok := funcs[name]
		if !ok {
			t.Fatalf("builtin %q missing from master", name)
		}
		if !f.Builtin || f.Category != want {
			t.Fatalf("builtin %q = %+v, want category %q", name, f, want)
		}
	}
	count := len(funcs)
	absVersion := funcs["abs"].Version
	if _, err := db.Exec(context.Background(), "CREATE FUNCTION abs AS 'x'", nil); err == nil || !strings.Contains(err.Error(), "builtin") {
		t.Fatalf("CREATE FUNCTION over builtin error = %v", err)
	}
	if _, err := db.Exec(context.Background(), "DROP FUNCTION abs", nil); err == nil || !strings.Contains(err.Error(), "builtin") {
		t.Fatalf("DROP FUNCTION builtin error = %v", err)
	}
	if _, err := db.Exec(context.Background(), "CREATE FUNCTION myfn AS 'x' SIGNATURE 'f(INT)'", nil); err != nil {
		t.Fatalf("create user function: %v", err)
	}
	user, ok := byName()["myfn"]
	if !ok || user.Builtin || user.Category != "user" {
		t.Fatalf("user function = %+v", user)
	}
	if _, err := db.Exec(context.Background(), "DROP FUNCTION myfn", nil); err != nil {
		t.Fatalf("drop user function: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	reopened := map[string]MasterFunction{}
	for _, f := range db2.MasterFunctions() {
		reopened[f.Name] = f
	}
	if len(reopened) != count {
		t.Fatalf("builtin count after reopen = %d, want %d", len(reopened), count)
	}
	if got := reopened["abs"].Version; got != absVersion {
		t.Fatalf("builtin version bumped on reopen: %d -> %d", absVersion, got)
	}
}
