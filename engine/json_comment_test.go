// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestJSONCommentPersistence(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE JSON TABLE c PROTOTYPE {
		id: BIGINT REQUIRED PRIMARY KEY COMMENT '编号',
		nested: { name: VARCHAR(16) COMMENT '名称' }
	} ALLOW EXTRA COMMENT 'JSON 表说明'`, nil); err != nil {
		t.Fatal(err)
	}
	check := func(db *DB) {
		t.Helper()
		cols, err := db.JSONCollections()
		if err != nil || len(cols) != 1 {
			t.Fatalf("collections = %v (err %v)", cols, err)
		}
		def := cols[0].Def
		if def.Comment != "JSON 表说明" || len(def.Fields) < 2 || def.Fields[0].Comment != "编号" ||
			len(def.Fields[1].Children) != 1 || def.Fields[1].Children[0].Comment != "名称" ||
			def.Fields[1].Children[0].Length != 16 {
			t.Fatalf("comments = %+v", def)
		}
	}
	check(db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check(db)
}
