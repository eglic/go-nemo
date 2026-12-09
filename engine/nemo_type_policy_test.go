// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

// TestNemoRejectsLongPayloadTypes pins the NEMO table engine type policy:
// TEXT/BLOB/JSON/JSONB are only reachable through their dedicated engines, and
// every DDL path that declares a column must refuse them with a hint.
func TestNemoRejectsLongPayloadTypes(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	cases := []struct{ typ, hint string }{
		{"TEXT", "FT 表"},
		{"BLOB", "LFS 引擎"},
		{"JSON", "JSON 表"},
		{"JSONB", "JSON 表"},
	}
	for _, c := range cases {
		creates := []string{
			"CREATE TABLE bad_" + strings.ToLower(c.typ) + " (v " + c.typ + ")",
			"CREATE NEMO TABLE bad_nemo_" + strings.ToLower(c.typ) + " (v " + c.typ + ")",
		}
		for _, sql := range creates {
			err := execErr(db, ctx, sql)
			if err == nil || !strings.Contains(err.Error(), "NEMO 引擎不支持列类型 "+c.typ) || !strings.Contains(err.Error(), c.hint) {
				t.Fatalf("%q: err = %v, want NEMO rejection mentioning %s", sql, err, c.hint)
			}
		}
	}

	if _, err := db.Exec(ctx, "CREATE TABLE ok (id INTEGER PRIMARY KEY, b BYTEA, s VARCHAR(16), c CHAR(4))", nil); err != nil {
		t.Fatalf("short types rejected: %v", err)
	}
	for _, sql := range []string{
		"ALTER TABLE ok ADD COLUMN t TEXT",
		"ALTER TABLE ok ADD COLUMN t BLOB",
		"ALTER TABLE ok ALTER COLUMN b TYPE BLOB",
		"ALTER TABLE ok ALTER COLUMN b TYPE TEXT",
	} {
		err := execErr(db, ctx, sql)
		if err == nil || !strings.Contains(err.Error(), "NEMO 引擎不支持列类型") {
			t.Fatalf("%q: err = %v, want NEMO rejection", sql, err)
		}
	}
	if _, err := db.Exec(ctx, "ALTER TABLE ok ADD COLUMN t VARCHAR(8)", nil); err != nil {
		t.Fatalf("allowed ALTER rejected: %v", err)
	}

	// JSON 表原型是 JSON 引擎自己的类型空间，TEXT 仍可声明。
	if _, err := db.Exec(ctx, "CREATE JSON TABLE jt PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY, note: TEXT }", nil); err != nil {
		t.Fatalf("JSON prototype with TEXT rejected: %v", err)
	}
}

func execErr(db *DB, ctx context.Context, sql string) error {
	if _, err := db.Exec(ctx, sql, nil); err != nil {
		return err
	}
	return nil
}
