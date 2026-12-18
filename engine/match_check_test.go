// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCheckMatchOperator(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE TABLE domain (
		id   INT PRIMARY KEY,
		name VARCHAR(64) CHECK (length(name) > 0 AND name MATCH '^([.]|[^.](.*[^.])?)$')
	)`, nil); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{".", "a", "com", "a.b"} {
		if _, err := db.Exec(ctx, "INSERT INTO domain (id, name) VALUES (?, ?)", []any{i + 1, name}); err != nil {
			t.Fatalf("valid name %q: %v", name, err)
		}
	}
	for i, name := range []string{".a", "a.", "..", ""} {
		if _, err := db.Exec(ctx, "INSERT INTO domain (id, name) VALUES (?, ?)", []any{100 + i, name}); !errors.Is(err, ErrConstraint) {
			t.Fatalf("invalid name %q: %v", name, err)
		}
	}

	if _, err := db.Exec(ctx, `CREATE TABLE neg (
		id   INT PRIMARY KEY,
		name VARCHAR(16) CHECK (name NOT MATCH '^z')
	)`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO neg VALUES (1, 'abc')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO neg VALUES (2, 'zzz')", nil); !errors.Is(err, ErrConstraint) {
		t.Fatalf("NOT MATCH should reject zzz: %v", err)
	}

	if _, err := db.Exec(ctx, "SELECT name FROM domain WHERE name MATCH 'a'", nil); err == nil || !strings.Contains(err.Error(), "only allowed in CHECK") {
		t.Fatalf("MATCH outside CHECK = %v", err)
	}
	if _, err := db.Exec(ctx, `CREATE TABLE bad (
		x VARCHAR(8) CHECK (x MATCH '^' || 'a')
	)`, nil); err == nil || !strings.Contains(err.Error(), "string literal") {
		t.Fatalf("non-literal MATCH pattern = %v", err)
	}
	if _, err := db.Exec(ctx, `CREATE TABLE badre (
		x VARCHAR(8) CHECK (x MATCH '[')
	)`, nil); err == nil || !strings.Contains(err.Error(), "invalid MATCH pattern") {
		t.Fatalf("invalid MATCH regex = %v", err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ctx, "INSERT INTO domain (id, name) VALUES (10, 'x.y')", nil); err != nil {
		t.Fatalf("reopen valid: %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO domain (id, name) VALUES (11, '.x')", nil); !errors.Is(err, ErrConstraint) {
		t.Fatalf("reopen invalid: %v", err)
	}
}
