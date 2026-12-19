// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func temporalDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func temporalQuery(t *testing.T, db *DB, sql string) ResultSet {
	t.Helper()
	rs, err := db.Query(context.Background(), sql, nil)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return rs
}

func temporalExec(t *testing.T, db *DB, sql string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), sql, nil); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func temporalScalar(t *testing.T, rs ResultSet) string {
	t.Helper()
	if len(rs.Rows) == 0 || len(rs.Rows[0]) == 0 {
		t.Fatalf("no rows")
	}
	return rs.Rows[0][0].String()
}

// TestDatePartOnDateColumn: date_part on a DATE (days since 1970) must not
// interpret the day count as microseconds (the old review inconsistency).
func TestDatePartOnDateColumn(t *testing.T) {
	db := temporalDB(t)
	temporalExec(t, db, "CREATE TABLE d (v DATE)")
	// 2024-03-15 is 19797 days since 1970-01-01.
	temporalExec(t, db, "INSERT INTO d VALUES (19797)")
	rs := temporalQuery(t, db, "SELECT date_part('year', v), date_part('month', v), date_part('day', v) FROM d")
	if len(rs.Rows) != 1 {
		t.Fatalf("rows=%+v", rs.Rows)
	}
	want := []string{"2024", "3", "15"}
	for i, w := range want {
		if rs.Rows[0][i].String() != w {
			t.Fatalf("date_part[%d]=%q want %q (row=%+v)", i, rs.Rows[0][i].String(), w, rs.Rows[0])
		}
	}
}

// TestDatePartOnTimestampColumn: TIMESTAMP stores microseconds since epoch;
// date_part presents its civil fields in the database-wide CST timezone.
func TestDatePartOnTimestampColumn(t *testing.T) {
	db := temporalDB(t)
	temporalExec(t, db, "CREATE TABLE ts (v TIMESTAMP)")
	utc := time.Date(2024, 3, 15, 10, 30, 0, 0, time.UTC)
	micros := utc.UnixNano() / int64(time.Microsecond)
	temporalExec(t, db, "INSERT INTO ts VALUES ("+strconvI64(micros)+")")
	rs := temporalQuery(t, db, "SELECT date_part('year', v), date_part('hour', v), date_part('minute', v) FROM ts")
	want := []string{"2024", "18", "30"}
	for i, w := range want {
		if rs.Rows[0][i].String() != w {
			t.Fatalf("date_part[%d]=%q want %q", i, rs.Rows[0][i].String(), w)
		}
	}
}

// TestDatePartOnISOString: an ISO string argument must be parsed as a civil
// time, matching the legacy reference behaviour.
func TestDatePartOnISOString(t *testing.T) {
	db := temporalDB(t)
	rs := temporalQuery(t, db, "SELECT date_part('year', '2021-07-04T13:45:00'), date_part('month', '2021-07-04')")
	if got := rs.Rows[0][0].String(); got != "2021" {
		t.Fatalf("iso year=%q want 2021", got)
	}
	if got := rs.Rows[0][1].String(); got != "7" {
		t.Fatalf("iso month=%q want 7", got)
	}
}

// TestCurrentDatePartConsistency: feeding current_date/current_timestamp into
// date_part must yield the current year, not 1970.
func TestCurrentDatePartConsistency(t *testing.T) {
	db := temporalDB(t)
	rs := temporalQuery(t, db, "SELECT date_part('year', current_date()), date_part('year', current_timestamp())")
	nowYear := time.Now().In(defaultTimezoneLocation()).Format("2006")
	for i := 0; i < 2; i++ {
		if got := rs.Rows[0][i].String(); got != nowYear {
			t.Fatalf("date_part(current)[%d]=%q want %q", i, got, nowYear)
		}
	}
}

func strconvI64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

var _ = temporalScalar
