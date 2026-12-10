// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strconv"
	"testing"
)

// TestPageSizeOptions covers per-engine page sizes chosen at creation and the
// read-only @@nemo_page_size / @@json_page_size variables.
func TestPageSizeOptions(t *testing.T) {
	dir := t.TempDir()
	db, err := OpenWithOptions(dir, OpenOptions{NemoPageSize: 4096, JSONPageSize: 2048})
	if err != nil {
		t.Fatal(err)
	}
	if got := db.nemo.pf.pageSize; got != 4096 {
		t.Fatalf("nemo page size = %d", got)
	}
	eng, err := db.JSONEngine()
	if err != nil {
		t.Fatal(err)
	}
	if got := eng.pf.pageSize; got != 2048 {
		t.Fatalf("json page size = %d", got)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(40))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (1,'x')", nil); err != nil {
		t.Fatal(err)
	}
	var nemo, jsonSize int64
	for _, v := range db.SystemVariables() {
		if v.Name == "@@nemo_page_size" {
			nemo = mustInt(t, v.Value)
		}
		if v.Name == "@@json_page_size" {
			jsonSize = mustInt(t, v.Value)
		}
	}
	if nemo != 4096 || jsonSize != 2048 {
		t.Fatalf("variables = nemo %d json %d", nemo, jsonSize)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// 不传选项重开：页大小来自文件 header。
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := db.nemo.pf.pageSize; got != 4096 {
		t.Fatalf("reopen nemo page size = %d", got)
	}
	if got := db.jsonPageSize(); got != 2048 {
		t.Fatalf("reopen json page size = %d", got)
	}
	rs, err := db.Query(ctx, "SELECT s FROM t WHERE id=1", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].S != "x" {
		t.Fatalf("query = %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, "CREATE JSON TABLE c PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } ALLOW EXTRA", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO c(id) VALUES (7)", nil); err != nil {
		t.Fatal(err)
	}
}

func mustInt(t *testing.T, s string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatalf("not an int: %q", s)
	}
	return n
}
