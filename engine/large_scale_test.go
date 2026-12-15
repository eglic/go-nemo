// SPDX-License-Identifier: MIT

package engine

// Large-scale stress harness. It is opt-in because the default suite must stay
// fast: NEMO_LARGE_TESTS=1 go test ./engine -run TestLargeScale -timeout 30m

import (
	"context"
	"fmt"
	"git.ziima.cn/eglic/nss-core/consts"
	"os"
	"testing"
)

func largeScaleRows(t *testing.T, def int) int {
	t.Helper()
	if os.Getenv(consts.NEMO_ENV_LARGE_TESTS) != "1" {
		t.Skip("set NEMO_LARGE_TESTS=1 to run large-scale stress tests")
	}
	if v := os.Getenv(consts.NEMO_ENV_LARGE_ROWS); v != "" {
		var n int
		if _, err := fmt.Sscan(v, &n); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func TestLargeScaleNemoMultiSpace(t *testing.T) {
	rows := largeScaleRows(t, 500000)
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, q := range []string{
		"CREATE NEMO SPACE big PAGE 8192",
		"CREATE TABLE big_main (id INTEGER PRIMARY KEY, v INTEGER)",
		"CREATE TABLE big_space (id INTEGER PRIMARY KEY, v INTEGER) IN NEMO SPACE big",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < rows; i++ {
		if _, err := tx.Exec(ctx, "INSERT INTO big_main (id, v) VALUES (?, ?)", []any{int64(i), int64(i)}); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO big_space (id, v) VALUES (?, ?)", []any{int64(i), int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, db, "SELECT id FROM big_main"); got != rows {
		t.Fatalf("big_main rows = %d", got)
	}
	if got := countRows(t, db, "SELECT id FROM big_space WHERE id >= 0"); got != rows {
		t.Fatalf("big_space rows = %d", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if got := countRows(t, db2, "SELECT id FROM big_space WHERE id >= 0"); got != rows {
		t.Fatalf("rows after reopen = %d", got)
	}
	t.Logf("spaces: %d bytes: %d", len(db2.MasterSpaces()), db2.SpaceFileSizeTotal())
}
