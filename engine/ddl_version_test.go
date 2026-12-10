// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

func TestDDLVersionBumps(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE vt (id INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	version := func() uint64 {
		t.Helper()
		for _, mt := range db.MasterTables() {
			if mt.Name == "vt" {
				return mt.Version
			}
		}
		t.Fatal("vt not registered")
		return 0
	}
	base := version()
	if _, err := db.Exec(ctx, "CREATE INDEX vi ON vt (id)", nil); err != nil {
		t.Fatal(err)
	}
	afterIndex := version()
	if _, err := db.Exec(ctx, "DROP INDEX vi", nil); err != nil {
		t.Fatal(err)
	}
	afterDrop := version()
	if afterDrop <= afterIndex {
		t.Fatalf("DROP INDEX did not bump version: create=%d drop=%d (base %d)", afterIndex, afterDrop, base)
	}
	if _, err := db.Exec(ctx, "COMMENT ON TABLE vt IS 'hello'", nil); err != nil {
		t.Fatal(err)
	}
	if got := version(); got <= afterDrop {
		t.Fatalf("COMMENT did not bump version: %d -> %d", afterDrop, got)
	}
}

func TestDropType(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TYPE mood AS ENUM ('happy', 'sad')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE te (id INT PRIMARY KEY, m mood)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "DROP TYPE mood", nil); err == nil || !strings.Contains(err.Error(), "still used") {
		t.Fatalf("DROP TYPE in use error = %v", err)
	}
	if _, err := db.Exec(ctx, "DROP TABLE te", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "DROP TYPE mood", nil); err != nil {
		t.Fatalf("DROP TYPE: %v", err)
	}
	if types := db.MasterTypes(); len(types) != 0 {
		t.Fatalf("types after drop = %+v", types)
	}
	if _, err := db.Exec(ctx, "DROP TYPE mood", nil); err == nil {
		t.Fatal("second DROP TYPE did not report missing type")
	}
	if _, err := db.Exec(ctx, "DROP TYPE IF EXISTS mood", nil); err != nil {
		t.Fatalf("DROP TYPE IF EXISTS: %v", err)
	}
}
