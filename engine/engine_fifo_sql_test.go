// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFIFOSQLQueue(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE FIFO TABLE q (id BIGINT, name VARCHAR(20)) DELAY 0", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO q (id, name) VALUES (1,'a'),(2,'b'),(3,'c')", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT id, name FROM q", nil)
	if err != nil || len(rs.Rows) != 3 || rs.Rows[0][0].I != 1 {
		t.Fatalf("select = %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, "UPDATE q SET name='x' WHERE id=1", nil); err == nil {
		t.Fatal("UPDATE on FIFO accepted")
	}
	if _, err := db.Exec(ctx, "DELETE FROM q", nil); err == nil {
		t.Fatal("DELETE on FIFO accepted")
	}
	rs, err = db.Query(ctx, "FIFO PEEK q LIMIT 2", nil)
	if err != nil || len(rs.Rows) != 2 {
		t.Fatalf("peek = %v (err %v)", rs.Rows, err)
	}
	if n, _ := dbQueryCount(t, db, "SELECT count(*) FROM q"); n != 3 {
		t.Fatalf("peek consumed: count=%d", n)
	}
	rs, err = db.Query(ctx, "FIFO POP q LIMIT 2", nil)
	if err != nil || len(rs.Rows) != 2 || rs.Rows[0][0].I != 1 {
		t.Fatalf("pop = %v (err %v)", rs.Rows, err)
	}
	if n, _ := dbQueryCount(t, db, "SELECT count(*) FROM q"); n != 1 {
		t.Fatalf("count after pop = %d", n)
	}
	rs, err = db.Query(ctx, "FIFO STAT q", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][1].I != 1 {
		t.Fatalf("stat = %v (err %v)", rs.Rows, err)
	}
	// metadata.tables/columns 也要看到 FIFO 引擎
	rs, err = db.Query(ctx, "SELECT engine FROM metadata.tables WHERE table_name='q'", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].S != "fifo" {
		t.Fatalf("metadata.tables = %v (err %v)", rs.Rows, err)
	}
	rs, err = db.Query(ctx, "SELECT count(*) FROM metadata.columns WHERE table_name='q'", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 2 {
		t.Fatalf("metadata.columns = %v (err %v)", rs.Rows, err)
	}
	// FIFO 不允许显式事务
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO q (id,name) VALUES (9,'z')", nil); err == nil {
		t.Fatal("FIFO insert inside explicit tx accepted")
	}
	_ = tx.Rollback()
	// 重开后队列仍在
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(filepathDir(t, db))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err = db.Query(ctx, "FIFO POP q LIMIT 1", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 3 {
		t.Fatalf("reopen pop = %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, "DROP FIFO TABLE q", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Query(ctx, "SELECT * FROM q", nil); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("dropped queue select err = %v", err)
	}
}

func dbQueryCount(t *testing.T, db *DB, sql string) (int64, error) {
	t.Helper()
	rs, err := db.Query(context.Background(), sql, nil)
	if err != nil {
		return 0, err
	}
	return rs.Rows[0][0].I, nil
}

// filepathDir returns the DB directory for reopening (test helper).
func filepathDir(t *testing.T, db *DB) string {
	t.Helper()
	return db.dir
}

// TestFIFONoJoinOrMixedTx pins the independence rule: FIFO cannot join other
// tables/engines nor participate in NEMO transactions.
func TestFIFONoJoinOrMixedTx(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INTEGER PRIMARY KEY, v VARCHAR(20))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (1,'x')", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE FIFO TABLE q (id BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO q (id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Query(ctx, "SELECT q.id FROM q, t", nil); err == nil ||
		!strings.Contains(strings.ToLower(err.Error()), "joined") {
		t.Fatalf("FIFO join accepted: %v", err)
	}
	if _, err := db.Query(ctx, "SELECT q.id FROM q JOIN t ON 1=1", nil); err == nil {
		t.Fatal("FIFO JOIN accepted")
	}
	if _, err := db.Exec(ctx, "INSERT INTO t SELECT id, 'x' FROM q", nil); err == nil {
		t.Fatal("INSERT from FIFO into NEMO accepted")
	}
	if _, err := db.Exec(ctx, "INSERT INTO q SELECT id FROM t", nil); err == nil {
		t.Fatal("INSERT into FIFO from NEMO accepted")
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Query(ctx, "SELECT * FROM q", nil); err == nil {
		t.Fatal("FIFO read inside explicit NEMO transaction accepted")
	}
	if _, err := tx.Query(ctx, "FIFO POP q LIMIT 1", nil); err == nil {
		t.Fatal("FIFO POP inside explicit NEMO transaction accepted")
	}
	_ = tx.Rollback()
}

// TestFIFOOptionsSQL covers CAPACITY/DELAY DDL options and STAT columns.
func TestFIFOOptionsSQL(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE FIFO TABLE cap (id BIGINT) CAPACITY 2 DELAY 0", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO cap (id) VALUES (1),(2)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO cap (id) VALUES (3)", nil); err == nil ||
		!strings.Contains(strings.ToLower(err.Error()), "full") {
		t.Fatalf("capacity insert err = %v", err)
	}
	// 多行 INSERT 超容量必须整条拒绝，不能部分写入
	if _, err := db.Exec(ctx, "INSERT INTO cap (id) VALUES (3),(4)", nil); err == nil ||
		!strings.Contains(strings.ToLower(err.Error()), "full") {
		t.Fatalf("multi-row capacity err = %v", err)
	}
	if n, _ := dbQueryCount(t, db, "SELECT count(*) FROM cap"); n != 2 {
		t.Fatalf("partial insert after capacity error: count=%d", n)
	}
	rs, err := db.Query(ctx, "FIFO STAT cap", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("stat = %v (err %v)", rs.Rows, err)
	}
	if rs.Rows[0][3].I != 2 || rs.Rows[0][4].I != 0 {
		t.Fatalf("stat capacity/delay = %v", rs.Rows[0])
	}
	// 默认 DELAY 必须真的挡住 POP
	if _, err := db.Exec(ctx, "CREATE FIFO TABLE d (id BIGINT) DELAY 1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO d (id) VALUES (7)", nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "FIFO POP d LIMIT 1", nil)
	if err != nil || len(rs.Rows) != 0 {
		t.Fatalf("delayed pop = %v (err %v)", rs.Rows, err)
	}
	time.Sleep(1100 * time.Millisecond)
	rs, err = db.Query(ctx, "FIFO POP d LIMIT 1", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("visible pop = %v (err %v)", rs.Rows, err)
	}
}

// TestFIFOClaimAckSQL covers the reliable-consume surface.
func TestFIFOClaimAckSQL(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE FIFO TABLE q (id BIGINT) DELAY 0 LEASE 1 RETRY 1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO q (id) VALUES (1),(2)", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "FIFO CLAIM q LIMIT 1", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("claim = %v (err %v)", rs.Rows, err)
	}
	msgID := rs.Rows[0][1].I
	token := rs.Rows[0][2].I
	if msgID == 0 || token == 0 {
		t.Fatalf("claim ids = %v", rs.Rows[0])
	}
	if _, err := db.Exec(ctx, fmt.Sprintf("FIFO ACK q __msg_id = %d TOKEN %d", msgID, token), nil); err != nil {
		t.Fatal(err)
	}
	if n, _ := dbQueryCount(t, db, "SELECT count(*) FROM q"); n != 1 {
		t.Fatalf("count after ack = %d", n)
	}
	// 失败两次：第一次重入队，第二次（Retry=1 用尽）进失败视图
	rs, err = db.Query(ctx, "FIFO CLAIM q LIMIT 1", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("claim2 = %v (err %v)", rs.Rows, err)
	}
	msgID, token = rs.Rows[0][1].I, rs.Rows[0][2].I
	if _, err := db.Exec(ctx, fmt.Sprintf("FIFO FAIL q __msg_id = %d TOKEN %d", msgID, token), nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "FIFO CLAIM q LIMIT 1", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("claim3 = %v (err %v)", rs.Rows, err)
	}
	msgID, token = rs.Rows[0][1].I, rs.Rows[0][2].I
	if _, err := db.Exec(ctx, fmt.Sprintf("FIFO FAIL q __msg_id = %d TOKEN %d", msgID, token), nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "FIFO FAILED q", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("failed view = %v (err %v)", rs.Rows, err)
	}
	failedID := rs.Rows[0][1].I
	if _, err := db.Exec(ctx, fmt.Sprintf("FIFO RETRY q __msg_id = %d", failedID), nil); err != nil {
		t.Fatal(err)
	}
	if n, _ := dbQueryCount(t, db, "SELECT count(*) FROM q"); n != 1 {
		t.Fatalf("count after manual retry = %d", n)
	}
	rs, err = db.Query(ctx, "FIFO STAT q", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][8].I != 1 {
		t.Fatalf("stat lease column = %v (err %v)", rs.Rows, err)
	}
}

func TestFIFOInsertReturningAndFailDrop(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE FIFO TABLE q (id BIGINT) DELAY 0 LEASE 1 RETRY 0", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "INSERT INTO q (id) VALUES (7) RETURNING __msg_id, __seq, id", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][2].I != 7 {
		t.Fatalf("insert returning = %v (err %v)", rs.Rows, err)
	}
	msgID := rs.Rows[0][0].I
	// Retry=0：FAIL 直接进失败视图
	rs, err = db.Query(ctx, "FIFO CLAIM q LIMIT 1", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("claim = %v (err %v)", rs.Rows, err)
	}
	token := rs.Rows[0][2].I
	if _, err := db.Exec(ctx, fmt.Sprintf("FIFO FAIL q __msg_id = %d TOKEN %d", msgID, token), nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "FIFO FAILED q", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("failed view = %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, fmt.Sprintf("FIFO FAILED DROP q __msg_id = %d", msgID), nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "FIFO FAILED q", nil)
	if err != nil || len(rs.Rows) != 0 {
		t.Fatalf("failed view after drop = %v (err %v)", rs.Rows, err)
	}
	// 显式 FAIL DROP 直接删除
	if _, err := db.Exec(ctx, "INSERT INTO q (id) VALUES (8)", nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "FIFO CLAIM q LIMIT 1", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatal(err)
	}
	id8 := rs.Rows[0][1].I
	token = rs.Rows[0][2].I
	if _, err := db.Exec(ctx, fmt.Sprintf("FIFO FAIL q __msg_id = %d TOKEN %d DROP", id8, token), nil); err != nil {
		t.Fatal(err)
	}
	if n, _ := dbQueryCount(t, db, "SELECT count(*) FROM q"); n != 0 {
		t.Fatalf("count after fail drop = %d", n)
	}
}
