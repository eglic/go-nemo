// SPDX-License-Identifier: MIT

package engine

// Read-path comparison between a native NEMO table and the same dataset served
// by an attached read-only SQLite file. Gated:
//
//	NEMO_EXT_BENCH=1 go test ./engine -run TestExternalVsNemoReads -v -timeout 30m

import (
	"context"
	"database/sql"
	"fmt"
	"git.ziima.cn/eglic/nss-core/consts"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExternalVsNemoReads(t *testing.T) {
	if os.Getenv(consts.NEMO_ENV_EXT_BENCH) != "1" {
		t.Skip("set NEMO_EXT_BENCH=1 to run the external SQLite read comparison")
	}
	const rows = 100000
	dir := t.TempDir()
	ctx := context.Background()

	// 1) 先写 SQLite 数据集（external 只在 Open 时挂载）。
	sqlitePath := filepath.Join(dir, "ext.db")
	sdb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(sqlitePath)+"?mode=rwc")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sdb.Exec("CREATE TABLE region_a (id INTEGER PRIMARY KEY, code TEXT, name TEXT)"); err != nil {
		t.Fatal(err)
	}
	tx, _ := sdb.Begin()
	stmt, _ := tx.Prepare("INSERT INTO region_a VALUES (?, ?, ?)")
	for i := 0; i < rows; i++ {
		if _, err := stmt.Exec(i+1, fmt.Sprintf("%08d", i%100000), "region-"+fmt.Sprint(i%1000)); err != nil {
			t.Fatal(err)
		}
	}
	_ = stmt.Close()
	_ = tx.Commit()
	if _, err := sdb.Exec("CREATE INDEX ext_code ON region_a(code)"); err != nil {
		t.Fatal(err)
	}
	_ = sdb.Close()

	// 2) 打开 DB，建同结构的 NEMO 表并导入同样数据。
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ctx, "CREATE TABLE region_native (id INTEGER PRIMARY KEY, code VARCHAR(12), name VARCHAR(32))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE INDEX region_code ON region_native(code)", nil); err != nil {
		t.Fatal(err)
	}
	seedStart := time.Now()
	for base := 0; base < rows; base += 2000 {
		var b strings.Builder
		b.WriteString("INSERT INTO region_native VALUES ")
		for i := base; i < base+2000 && i < rows; i++ {
			if i > base {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, "(%d,'%08d','region-%d')", i+1, i%100000, i%1000)
		}
		if _, err := db.Exec(ctx, b.String(), nil); err != nil {
			t.Fatal(err)
		}
	}
	seedDur := time.Since(seedStart)

	timeIt := func(n int, fn func() error) time.Duration {
		t.Helper()
		start := time.Now()
		for i := 0; i < n; i++ {
			if err := fn(); err != nil {
				t.Fatal(err)
			}
		}
		return time.Since(start) / time.Duration(n)
	}
	pointID := func(table string, id int) error {
		rs, err := db.Query(ctx, "SELECT name FROM "+table+" WHERE id = ?", []any{id})
		if err != nil {
			return err
		}
		if len(rs.Rows) != 1 {
			return fmt.Errorf("%s point %d rows=%d", table, id, len(rs.Rows))
		}
		return nil
	}
	pointCode := func(table string, code string) error {
		rs, err := db.Query(ctx, "SELECT name FROM "+table+" WHERE code = ?", []any{code})
		if err != nil {
			return err
		}
		if len(rs.Rows) != 1 {
			return fmt.Errorf("%s point code %s rows=%d", table, code, len(rs.Rows))
		}
		return nil
	}
	rangeQ := func(table string) error {
		rs, err := db.Query(ctx, "SELECT id, name FROM "+table+" WHERE code BETWEEN ? AND ?", []any{"00010000", "00019999"})
		if err != nil {
			return err
		}
		if len(rs.Rows) == 0 {
			return fmt.Errorf("%s range empty", table)
		}
		return nil
	}
	countQ := func(table string) error {
		_, err := db.Query(ctx, "SELECT count(*) FROM "+table, nil)
		return err
	}
	scanQ := func(table string) error {
		_, err := db.Query(ctx, "SELECT * FROM "+table, nil)
		return err
	}

	nemoPointID := timeIt(100, func() error { return pointID("region_native", 50000) })
	extPointID := timeIt(100, func() error { return pointID("ext.region_a", 50000) })
	nemoPoint := timeIt(100, func() error { return pointCode("region_native", "00050000") })
	extPoint := timeIt(100, func() error { return pointCode("ext.region_a", "00050000") })
	nemoRange := timeIt(20, func() error { return rangeQ("region_native") })
	extRange := timeIt(20, func() error { return rangeQ("ext.region_a") })
	nemoCount := timeIt(5, func() error { return countQ("region_native") })
	extCount := timeIt(5, func() error { return countQ("ext.region_a") })
	nemoScan := timeIt(3, func() error { return scanQ("region_native") })
	extScan := timeIt(3, func() error { return scanQ("ext.region_a") })

	t.Logf("seed nemo %d rows: %v", rows, seedDur)
	t.Logf("point by PK id (100x):  nemo=%v ext-sqlite=%v", nemoPointID, extPointID)
	t.Logf("point by code (100x):   nemo=%v ext-sqlite=%v", nemoPoint, extPoint)
	t.Logf("range 10k rows (20x):        nemo=%v ext-sqlite=%v", nemoRange, extRange)
	t.Logf("count(*)     (5x):           nemo=%v ext-sqlite=%v", nemoCount, extCount)
	t.Logf("full scan *  (3x):           nemo=%v ext-sqlite=%v", nemoScan, extScan)
}
