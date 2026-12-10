// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogArchiveIssuesDetectLoss(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG SPACE check_archive PAGE 8192", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE LOG TABLE checked (id BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO checked (id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	day := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if _, err := db.Exec(ctx, "ROTATE LOG TABLE checked BEFORE '"+day+"' IN LOG SPACE check_archive", nil); err != nil {
		t.Fatal(err)
	}
	if issues := db.LogArchiveIssues(); len(issues) != 0 {
		t.Fatalf("unexpected issues: %v", issues)
	}
	archives := db.LogArchives("checked")
	if len(archives) != 1 {
		t.Fatalf("archives = %+v", archives)
	}
	eng, err := db.logEngineAt(filepath.Join(dir, archives[0].File))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.DropTable(archives[0].Archive); err != nil {
		t.Fatal(err)
	}
	issues := db.LogArchiveIssues()
	if len(issues) != 1 || !strings.Contains(issues[0], "missing") {
		t.Fatalf("issues = %v", issues)
	}
}
