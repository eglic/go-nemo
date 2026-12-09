// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

// TestMetadataTablesReportEngine checks the virtual metadata schema exposes the
// owning engine, and that CREATE NEMO TABLE is the explicit default-engine
// spelling of CREATE TABLE.
func TestMetadataTablesReportEngine(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p0Exec(t, db, "CREATE TABLE plain (id INTEGER PRIMARY KEY)")
	p0Exec(t, db, "CREATE NEMO TABLE explicit (id INTEGER PRIMARY KEY)")

	rs, err := db.Query(context.Background(), "SELECT table_name, engine FROM metadata.tables WHERE table_schema = 'main' ORDER BY table_name", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 2 {
		t.Fatalf("metadata.tables rows = %d, want 2", len(rs.Rows))
	}
	want := []string{"explicit", "plain"}
	for i, row := range rs.Rows {
		if row[0].S != want[i] || row[1].S != "nemo" {
			t.Fatalf("row %d = %v, want name=%s engine=nemo", i, row, want[i])
		}
	}

	// 虚拟元数据关系不属于存储引擎，engine 为空。
	rs, err = db.Query(context.Background(), "SELECT engine FROM metadata.tables WHERE table_name = 'tables'", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || !rs.Rows[0][0].IsNull() {
		t.Fatalf("virtual relation engine = %v, want NULL", rs.Rows)
	}
}
