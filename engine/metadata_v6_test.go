// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"errors"
	"testing"
)

func TestV6CommentsLengthAndCompositeUnique(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE TABLE t (
		id INTEGER,
		a VARCHAR(1024),
		b VARCHAR(1024),
		short VARCHAR(3) COMMENT 'short text',
		UNIQUE (a, b)
	) COMMENT='test table'`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "COMMENT ON COLUMN t.a IS 'column a'", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "ALTER TABLE t COMMENT='changed table'", nil); err != nil {
		t.Fatal(err)
	}
	cat, err := db.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Tables) != 1 || cat.Tables[0].Comment != "changed table" {
		t.Fatalf("table comment = %+v", cat.Tables)
	}
	if got := cat.Tables[0].Columns[1].Comment; got != "column a" {
		t.Fatalf("column comment = %q", got)
	}
	if got := cat.Tables[0].Columns[3].Length; got != 3 {
		t.Fatalf("varchar length = %d", got)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (1, 'x', 'y', 'abcd')", nil); !errors.Is(err, ErrConstraint) {
		t.Fatalf("length error = %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (1, 'x', 'y', 'abc')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (2, 'x', 'y', 'abc')", nil); !errors.Is(err, ErrConstraint) {
		t.Fatalf("composite unique error = %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (2, 'x', 'z', 'abc')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE t SET b='y' WHERE id=2", nil); !errors.Is(err, ErrConstraint) {
		t.Fatalf("update composite unique error = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cat, err = db.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cat.Tables[0].Comment != "changed table" || cat.Tables[0].Columns[1].Comment != "column a" || cat.Tables[0].Columns[3].Length != 3 {
		t.Fatalf("reopened metadata = %+v", cat.Tables[0])
	}
}

func TestV6CompositePrimaryKeyAndCheckpoint(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE c (a INT, b INT, v VARCHAR(1024), PRIMARY KEY (a,b))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO c VALUES (1,1,'x'), (1,2,'y')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO c VALUES (1,1,'z')", nil); !errors.Is(err, ErrConstraint) {
		t.Fatalf("composite primary key = %v", err)
	}
	if _, err := db.Exec(ctx, "CHECKPOINT", nil); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
}
