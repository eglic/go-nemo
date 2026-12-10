// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
	"time"
)

func TestDropLogTableCleansArchivesAcrossSpaces(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG SPACE drop_archive PAGE 8192", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE LOG TABLE droplet (id BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO droplet (id) VALUES (1),(2)", nil); err != nil {
		t.Fatal(err)
	}
	day := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if _, err := db.Exec(ctx, "ROTATE LOG TABLE droplet BEFORE '"+day+"' IN LOG SPACE drop_archive", nil); err != nil {
		t.Fatal(err)
	}
	archives := db.LogArchives("droplet")
	if len(archives) != 1 {
		t.Fatalf("archives = %+v", archives)
	}
	archiveName := archives[0].Archive
	if _, err := db.Exec(ctx, "DROP LOG TABLE droplet", nil); err != nil {
		t.Fatal(err)
	}
	if got := db.LogArchives("droplet"); len(got) != 0 {
		t.Fatalf("master archives survived drop: %+v", got)
	}
	if _, err := db.Query(ctx, "SELECT count(*) FROM "+archiveName, nil); err == nil {
		t.Fatal("archive table still queryable after source drop")
	}
	if _, err := db.Query(ctx, "SELECT count(*) FROM droplet", nil); err == nil {
		t.Fatal("dropped LOG table still queryable")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if got := db2.LogArchives(""); len(got) != 0 {
		t.Fatalf("archives after reopen = %+v", got)
	}
	if _, err := db2.Exec(ctx, "CREATE LOG TABLE droplet (id BIGINT)", nil); err != nil {
		t.Fatalf("recreate after drop: %v", err)
	}
	if _, err := db2.Exec(ctx, "INSERT INTO droplet (id) VALUES (3)", nil); err != nil {
		t.Fatal(err)
	}
	if rs, err := db2.Query(ctx, "SELECT count(*) FROM droplet", nil); err != nil || rs.Rows[0][0].I != 1 {
		t.Fatalf("recreated rows = %+v (err %v)", rs, err)
	}
}
