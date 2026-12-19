// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.ziima.cn/eglic/nss-core/timezone"
)

func TestTimezoneConfigAndCasting(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "cst")
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT @@timezone, CAST('2024-03-15 10:30:00' AS TIMESTAMP)", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := rs.Rows[0][0].String(); got != "CST" {
		t.Fatalf("@timezone = %q, want CST", got)
	}
	wantCST := time.Date(2024, 3, 15, 10, 30, 0, 0, timezone.CST()).UnixMicro()
	if got := rs.Rows[0][1].I; got != wantCST {
		t.Fatalf("CST cast = %d, want %d", got, wantCST)
	}
	cfg, _ := os.ReadFile(filepath.Join(dir, "nemo.cnf"))
	if !strings.Contains(string(cfg), "timezone : CST") {
		t.Fatalf("generated nemo.cnf lacks timezone: %s", cfg)
	}
	// Reopen: text casting uses the newly configured global timezone.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nemo.cnf"), []byte("nemo {\n    timezone : UTC\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err = db.Query(ctx, "SELECT @@timezone, CAST('2024-03-15 10:30:00' AS TIMESTAMP)", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := rs.Rows[0][0].String(); got != "UTC" {
		t.Fatalf("@timezone = %q, want UTC", got)
	}
	wantUTC := time.Date(2024, 3, 15, 10, 30, 0, 0, time.UTC).UnixMicro()
	if got := rs.Rows[0][1].I; got != wantUTC {
		t.Fatalf("UTC cast = %d, want %d", got, wantUTC)
	}
	// A timestamp stored as an absolute instant is presented in UTC here.
	rs, err = db.Query(ctx, "SELECT date_part('hour', "+strconvI64(wantCST)+")", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := rs.Rows[0][0].String(); got != "2" {
		t.Fatalf("UTC presentation hour = %q, want 2", got)
	}
	// Implicit insertion casts use the DB timezone too.
	if _, err := db.Exec(ctx, "CREATE TABLE t (v TIMESTAMP)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES ('2024-03-15 10:30:00')", nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "SELECT v FROM t", nil)
	if err != nil || rs.Rows[0][0].I != wantUTC {
		t.Fatalf("implicit UTC cast = %v (err %v)", rs.Rows, err)
	}
}
