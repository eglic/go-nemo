// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

// TestSchemaFlagsPersist guards state format v3: PK, UNIQUE and DEFAULT must
// survive a close/reopen, otherwise constraints silently disappear after a
// restart.
func TestSchemaFlagsPersist(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE s (id INTEGER PRIMARY KEY, email VARCHAR(1024) UNIQUE, tag VARCHAR(1024) NOT NULL DEFAULT 'x', n INTEGER DEFAULT 7)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO s (id, email) VALUES (1, 'a')", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	cat, err := re.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Tables) != 1 || len(cat.Tables[0].Columns) != 4 {
		t.Fatalf("catalog = %+v", cat.Tables)
	}
	cols := cat.Tables[0].Columns
	if !cols[0].PrimaryKey || !cols[1].Unique || !cols[2].HasDefault || cols[2].Default != "x" || !cols[3].HasDefault {
		t.Fatalf("column flags lost after reopen: %+v", cols)
	}

	if _, err := re.Exec(ctx, "INSERT INTO s (id, email) VALUES (1, 'b')", nil); err == nil || !strings.Contains(err.Error(), "UNIQUE") && !strings.Contains(err.Error(), "primary") && !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate PK accepted after reopen: %v", err)
	}
	if _, err := re.Exec(ctx, "INSERT INTO s (id, email) VALUES (2, 'a')", nil); err == nil {
		t.Fatal("duplicate UNIQUE accepted after reopen")
	}
	if _, err := re.Exec(ctx, "INSERT INTO s (id, email) VALUES (3, 'c')", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := re.Query(ctx, "SELECT tag, n FROM s WHERE id = 3", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "x" || rs.Rows[0][1].String() != "7" {
		t.Fatalf("defaults after reopen = %+v", rs.Rows)
	}
}
