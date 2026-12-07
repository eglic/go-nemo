// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"errors"
	"testing"
)

func TestGlobalEnumType(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TYPE mood AS ENUM ('happy', 'sad')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE e (id INT PRIMARY KEY, m mood)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO e VALUES (1, 'happy')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO e VALUES (2, 'angry')", nil); !errors.Is(err, ErrConstraint) {
		t.Fatalf("bad enum = %v", err)
	}
	rs, err := db.Query(ctx, "SELECT m FROM e", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := rs.Rows[0][0].String(); got != "happy" {
		t.Fatalf("enum display = %q", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err = db.Query(ctx, "SELECT m FROM e", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := rs.Rows[0][0].String(); got != "happy" {
		t.Fatalf("reopened enum = %q", got)
	}
	cat, err := db.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Tables) != 1 || cat.Tables[0].Columns[1].EnumName != "mood" {
		t.Fatalf("catalog enum = %+v", cat.Tables)
	}
}
