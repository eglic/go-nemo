// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

// TestJSONVersionCAS covers optimistic concurrency through SQL: __version in
// WHERE is checked atomically against the stored DocRef version.
func TestJSONVersionCAS(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO c(id, $) VALUES (1, '{"id":1,"n":1}')`, nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT __version FROM c", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 1 {
		t.Fatalf("initial version = %v (err %v)", rs.Rows, err)
	}
	// 版本匹配：更新成功，版本 +1（补丁快路径）
	res, err := db.Exec(ctx, `UPDATE c SET id = 1 WHERE id = 1 AND __version = 1`, nil)
	if err != nil || res.RowsAffected != 1 {
		t.Fatalf("cas update = %+v (err %v)", res, err)
	}
	rs, _ = db.Query(ctx, "SELECT __version FROM c", nil)
	if rs.Rows[0][0].I != 2 {
		t.Fatalf("version after update = %v", rs.Rows)
	}
	// 旧版本再次更新：0 行，内容不被覆盖
	res, err = db.Exec(ctx, `UPDATE c SET $ = '{"id":1,"n":99}' WHERE id = 1 AND __version = 1`, nil)
	if err != nil || res.RowsAffected != 0 {
		t.Fatalf("stale cas update = %+v (err %v)", res, err)
	}
	rs, _ = db.Query(ctx, "SELECT $ FROM c", nil)
	if got := rs.Rows[0][0].String(); len(got) == 0 || got == `{"id":1,"n":99}` {
		t.Fatalf("stale cas overwrote document: %q", got)
	}
	// 当前版本可以更新，且整文档 $ 走重写路径
	res, err = db.Exec(ctx, `UPDATE c SET $ = '{"id":1,"n":7}' WHERE id = 1 AND __version = 2`, nil)
	if err != nil || res.RowsAffected != 1 {
		t.Fatalf("cas rewrite = %+v (err %v)", res, err)
	}
	rs, _ = db.Query(ctx, "SELECT json_extract($, '$.n'), __version FROM c", nil)
	if rs.Rows[0][0].I != 7 || rs.Rows[0][1].I != 3 {
		t.Fatalf("rewrite result = %v", rs.Rows)
	}
	// DELETE 也支持版本校验
	res, err = db.Exec(ctx, "DELETE FROM c WHERE id = 1 AND __version = 2", nil)
	if err != nil || res.RowsAffected != 0 {
		t.Fatalf("stale delete = %+v (err %v)", res, err)
	}
	res, err = db.Exec(ctx, "DELETE FROM c WHERE id = 1 AND __version = 3", nil)
	if err != nil || res.RowsAffected != 1 {
		t.Fatalf("cas delete = %+v (err %v)", res, err)
	}
}

// TestJSONEngineCASAPI covers the engine-level CAS methods directly.
func TestJSONEngineCASAPI(t *testing.T) {
	j, _ := openTestJSONEngine(t)
	defer j.Close()
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	first, err := encodeJSONDocument(jsonTestNode(t, `{"n":1}`))
	if err != nil {
		t.Fatal(err)
	}
	id, err := j.NewDocument("c", first)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := encodeJSONDocument(jsonTestNode(t, `{"n":2}`))
	version, applied, err := j.PutDocumentCAS("c", id, second, 1)
	if err != nil || !applied || version != 2 {
		t.Fatalf("put cas = v%d applied=%v err=%v", version, applied, err)
	}
	if _, applied, err := j.PutDocumentCAS("c", id, second, 1); err != nil || applied {
		t.Fatalf("stale put cas applied=%v err=%v", applied, err)
	}
	patched, declined, err := j.PatchDocumentCAS("c", id, map[string]*jsonNode{"n": jsonIntNode(3)}, 2)
	if err != nil || !patched || declined {
		t.Fatalf("patch cas = patched=%v declined=%v err=%v", patched, declined, err)
	}
	if patched, declined, _ := j.PatchDocumentCAS("c", id, map[string]*jsonNode{"n": jsonIntNode(4)}, 1); patched || declined {
		t.Fatalf("stale patch cas = patched=%v declined=%v", patched, declined)
	}
	ok, err := j.DeleteDocumentCAS("c", id, 2)
	if err != nil || ok {
		t.Fatalf("stale delete cas = %v (err %v)", ok, err)
	}
	ok, err = j.DeleteDocumentCAS("c", id, 3)
	if err != nil || !ok {
		t.Fatalf("delete cas = %v (err %v)", ok, err)
	}
}
