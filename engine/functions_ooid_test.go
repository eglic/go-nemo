// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
	"time"

	"git.ziima.cn/eglic/nss-core/ooid"
)

func TestOOIDBuiltinFunctions(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	raw := ooid.NewOOID("T", 3214)
	if _, err := db.Exec(ctx, "CREATE TABLE o (v BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO o VALUES ("+strconvI64(raw)+")", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, `SELECT ooid_valid(v), ooid_stringfy(v),
		ooid_match_cat(v, 'T'), ooid_match_cat(v, 'P'),
		ooid_match_uid(v, 3214), ooid_match_uid(v, 3213)
		FROM o`, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"true", ooid.ToString(raw), "true", "false", "true", "false"}
	for i, w := range want {
		if got := rs.Rows[0][i].String(); got != w {
			t.Fatalf("column %d = %q, want %q", i, got, w)
		}
	}
	rs, err = db.Query(ctx, "SELECT ooid_valid(v), ooid_valid(v + 1), ooid_valid(-v) FROM o", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, w := range []string{"true", "false", "false"} {
		if got := rs.Rows[0][i].String(); got != w {
			t.Fatalf("valid column %d = %q, want %q", i, got, w)
		}
	}
	// Minute-only thresholds: before fills :00, after fills :59. The OOID
	// minute itself must be neither before nor after its own threshold.
	minute := int64((uint64(raw) >> 32) & 0x3FFFFFF)
	fieldStart := time.Unix(1577836800+minute*60, 0)
	at := fieldStart.In(defaultTimezoneLocation()).Format("2006-01-02 15:04")
	prev := fieldStart.Add(-time.Minute).In(defaultTimezoneLocation()).Format("2006-01-02 15:04")
	next := fieldStart.Add(time.Minute).In(defaultTimezoneLocation()).Format("2006-01-02 15:04")
	rs, err = db.Query(ctx, "SELECT ooid_time_before(v, '"+at+"'), ooid_time_after(v, '"+at+"'), ooid_time_before(v, '"+next+"'), ooid_time_after(v, '"+prev+"'), ooid_time_before(v, '"+at+":01') FROM o", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, w := range []string{"false", "false", "true", "true", "true"} {
		if got := rs.Rows[0][i].String(); got != w {
			t.Fatalf("time column %d = %q, want %q", i, got, w)
		}
	}
}
