// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"errors"
	"testing"
)

func TestEnumDefinitionMetaAndCase(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE TYPE mood AS ENUM (
		CASE 'happy' COMMENT '开心',
		CASE 'sad' COMMENT '悲伤'
	) UPPER COMMENT '心情'`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TYPE color AS ENUM ('red', 'green')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TYPE code AS ENUM ('AA', 'BB') LOWER", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TYPE dup AS ENUM ('a', 'A')", nil); err == nil {
		t.Fatal("case-insensitive duplicate should be rejected")
	}
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INT PRIMARY KEY, m mood, c color, x code)", nil); err != nil {
		t.Fatal(err)
	}
	// UPPER: input must be all upper, stored as the definition spelling.
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (1, 'HAPPY', 'RED', 'aa')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (2, 'happy', 'red', 'aa')", nil); !errors.Is(err, ErrConstraint) {
		t.Fatalf("UPPER accepts lowercase: %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (3, 'HAPPY', 'red', 'AA')", nil); !errors.Is(err, ErrConstraint) {
		t.Fatalf("LOWER accepts uppercase: %v", err)
	}
	rs, err := db.Query(ctx, "SELECT m, c, x FROM t", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := rs.Rows[0]
	if got[0].String() != "happy" || got[1].String() != "red" || got[2].String() != "AA" {
		t.Fatalf("stored labels = %q %q %q", got[0].String(), got[1].String(), got[2].String())
	}
	cat, err := db.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var mood *EnumInfo
	for i := range cat.Enums {
		if cat.Enums[i].Name == "mood" {
			mood = &cat.Enums[i]
		}
	}
	if mood == nil || mood.CaseMode != "UPPER" || mood.Comment != "心情" || len(mood.Values) != 2 ||
		mood.Values[0].Value != "happy" || mood.Values[0].Comment != "开心" ||
		mood.Values[1].Comment != "悲伤" {
		t.Fatalf("catalog enum = %+v", mood)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (4, 'sad', 'green', 'bb')", nil); !errors.Is(err, ErrConstraint) {
		t.Fatalf("reopened UPPER accepts lowercase: %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (5, 'SAD', 'green', 'bb')", nil); err != nil {
		t.Fatalf("reopened valid: %v", err)
	}
	rs, err = db.Query(ctx, "SELECT m FROM t WHERE id = 5", nil)
	if err != nil || rs.Rows[0][0].String() != "sad" {
		t.Fatalf("reopened label = %v, %v", rs, err)
	}
}
