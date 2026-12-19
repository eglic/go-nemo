// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestCreateSpaceIfNotExistsAndComment(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec("CREATE NEMO SPACE IF NOT EXISTS nm_a PAGE 4096 COMMENT 'nemo 数据'")
	exec("CREATE JSON TABLESPACE IF NOT EXISTS js_a PAGE 2048 COMMENT 'json 数据'")
	exec("CREATE FIFO SPACE IF NOT EXISTS fq_a PAGE 1024 COMMENT '队列数据'")
	exec("CREATE LOG SPACE IF NOT EXISTS lg_a PAGE 8192 COMMENT '日志数据'")
	// A repeated IF NOT EXISTS must be a no-op, not replace page/comment.
	exec("CREATE JSON SPACE IF NOT EXISTS js_a PAGE 4096 COMMENT 'ignored'")

	want := map[string]string{
		"nemo.nm_a": "nemo 数据",
		"json.js_a": "json 数据",
		"fifo.fq_a": "队列数据",
		"log.lg_a":  "日志数据",
	}
	found := map[string]string{}
	for _, sp := range db.MasterSpaces() {
		found[sp.Engine+"."+sp.Name] = sp.Comment
		if sp.Engine == "json" && sp.Name == "js_a" && sp.PageSize != 2048 {
			t.Fatalf("json.js_a page = %d, want 2048 (IF NOT EXISTS must not replace)", sp.PageSize)
		}
	}
	for key, comment := range want {
		if found[key] != comment {
			t.Fatalf("space %s comment = %q, want %q", key, found[key], comment)
		}
	}
}
