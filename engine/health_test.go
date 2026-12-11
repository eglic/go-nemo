// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartupHealthRecordsArchiveLoss(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG SPACE hs PAGE 8192", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE LOG TABLE hlt (id BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO hlt (id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	day := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if _, err := db.Exec(ctx, "ROTATE LOG TABLE hlt BEFORE '"+day+"' IN LOG SPACE hs", nil); err != nil {
		t.Fatal(err)
	}
	archives := db.LogArchives("hlt")
	if len(archives) != 1 {
		t.Fatalf("archives = %+v", archives)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, archives[0].File)); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if len(db2.StartupIssues()) == 0 {
		t.Fatal("startup issues empty after archive loss")
	}
	global := StartupHealth()
	if len(global.Issues) == 0 || !strings.Contains(strings.Join(global.Issues, "\n"), "missing") {
		t.Fatalf("global health = %+v", global)
	}
}
