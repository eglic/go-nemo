package engine

import (
	"context"
	"testing"
	"time"
)

func TestKVTableSQL(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	must := func(q string) ResultSet {
		t.Helper()
		rs, err := db.Query(ctx, q, nil)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return rs
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`CREATE KV TABLE kv (name TEXT, n INTEGER, user DICT)`)
	defer exec(`DROP TABLE kv`)
	exec(`INSERT INTO kv (__key, name, n, user) VALUES ('k1', 'alice', 1, dict_set(NULL, 'id', 1))`)
	exec(`INSERT INTO kv (__key, name, n, user) VALUES ('k2', 'bob', 2, dict_set(NULL, 'id', 2))`)
	rs := must(`SELECT __key, name, n, user.id FROM kv WHERE __key = 'k1'`)
	if len(rs.Rows) != 1 || rs.Rows[0][1].S != "alice" || rs.Rows[0][3].I != 1 {
		t.Fatalf("select = %+v", rs.Rows)
	}
	rs = must(`SELECT __val FROM kv WHERE __key = 'k1'`)
	if len(rs.Rows) != 1 || rs.Rows[0][0].Kind != TypeDict {
		t.Fatalf("__val = %+v", rs.Rows)
	}
	exec(`UPDATE kv SET user.id = 9, n = 3 WHERE __key = 'k1'`)
	rs = must(`SELECT n, user.id FROM kv WHERE __key = 'k1'`)
	if rs.Rows[0][0].I != 3 || rs.Rows[0][1].I != 9 {
		t.Fatalf("updated = %+v", rs.Rows)
	}
	ttl := time.Now().Add(time.Hour).Format("2006-01-02 15:04:05")
	exec(`UPDATE kv SET __ttl = '` + ttl + `' WHERE __key = 'k1'`)
	rs = must(`SELECT __ttl FROM kv WHERE __key = 'k1'`)
	if rs.Rows[0][0].IsNull() {
		t.Fatal("__ttl is null")
	}
	exec(`DELETE FROM kv WHERE __key LIKE 'k%'`)
	if rs := must(`SELECT __key FROM kv`); len(rs.Rows) != 0 {
		t.Fatalf("after delete = %+v", rs.Rows)
	}
	exec(`INSERT INTO kv (__key, name) VALUES ('x', 'x')`)
	exec(`TRUNCATE TABLE kv`)
	if rs := must(`SELECT __key FROM kv`); len(rs.Rows) != 0 {
		t.Fatalf("after truncate = %+v", rs.Rows)
	}
}
