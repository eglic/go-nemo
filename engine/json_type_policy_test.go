// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestJSONAndIntervalCannotBeTableColumns(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, sql := range []string{
		"CREATE TABLE bad_json (v JSON)",
		"CREATE TABLE bad_jsonb (v JSONB)",
		"CREATE TABLE bad_interval (v INTERVAL)",
	} {
		if _, err := db.Exec(ctx, sql, nil); err == nil {
			t.Fatalf("accepted %q", sql)
		}
	}
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"ALTER TABLE t ADD COLUMN v JSON",
		"ALTER TABLE t ADD COLUMN v JSONB",
		"ALTER TABLE t ADD COLUMN v INTERVAL",
		"ALTER TABLE t ADD COLUMN v TEXT; ALTER TABLE t ALTER COLUMN v TYPE JSONB",
	} {
		if _, err := db.Exec(ctx, sql, nil); err == nil {
			t.Fatalf("accepted %q", sql)
		}
	}
}
