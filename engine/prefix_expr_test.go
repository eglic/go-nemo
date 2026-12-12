package engine

import (
	"context"
	"testing"
)

func TestStartsWithEndsWith(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, q := range []string{
		"CREATE TABLE p (name VARCHAR(20))",
		"INSERT INTO p VALUES ('alpha'), ('beta'), ('alps')",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatal(err)
		}
	}
	q := func(sql string) int {
		rs, err := db.Query(ctx, sql, nil)
		if err != nil {
			t.Fatal(err)
		}
		return len(rs.Rows)
	}
	if got := q("SELECT name FROM p WHERE name STARTSWITH 'al'"); got != 2 {
		t.Fatalf("starts with = %d", got)
	}
	if got := q("SELECT name FROM p WHERE name ENDSWITH 'ta'"); got != 1 {
		t.Fatalf("ends with = %d", got)
	}
	if got := q("SELECT name FROM p WHERE name NOT STARTSWITH 'al'"); got != 1 {
		t.Fatalf("not starts with = %d", got)
	}
}

func TestKVKeyStartsWithEndsWith(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE KV TABLE kv (v TEXT)", nil); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"abc:1", "abc:2", "xbc:1"} {
		if _, err := db.Exec(ctx, "INSERT INTO kv (__key,v) VALUES ('"+k+"','x')", nil); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := db.Query(ctx, "SELECT __key FROM kv WHERE __key STARTSWITH 'abc'", nil)
	if err != nil || len(rs.Rows) != 2 {
		t.Fatalf("kv starts rows=%d err=%v", len(rs.Rows), err)
	}
	rs, err = db.Query(ctx, "SELECT __key FROM kv WHERE __key ENDSWITH ':1'", nil)
	if err != nil || len(rs.Rows) != 2 {
		t.Fatalf("kv ends rows=%d err=%v", len(rs.Rows), err)
	}
}
