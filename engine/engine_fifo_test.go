// SPDX-License-Identifier: MIT

package engine

import (
	"git.ziima.cn/eglic/nss-core/consts"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFIFOEngineQueue(t *testing.T) {
	dir := t.TempDir()
	f, err := openFIFOEngine(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if f.pf.pageSize != fifoDefaultPageSize {
		t.Fatalf("page size = %d", f.pf.pageSize)
	}
	cols := []fifoColumn{{Name: "id", Type: TypeBigInt}, {Name: "name", Type: TypeVarChar, Length: 32}}
	if err := f.CreateQueueOptions("jobs", cols, 10000, 0); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 100; i++ {
		if _, err := f.Enqueue("jobs", []Value{IntValue(int64(i)), StringValue("job-" + intToString(i))}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := f.Count("jobs"); err != nil || n != 100 {
		t.Fatalf("count = %d (err %v)", n, err)
	}
	peek, err := f.Peek("jobs", 3)
	if err != nil || len(peek) != 3 {
		t.Fatalf("peek = %v (err %v)", peek, err)
	}
	if peek[0][0].I != 1 || peek[2][0].I != 3 {
		t.Fatalf("peek order = %v", peek)
	}
	if n, _ := f.Count("jobs"); n != 100 {
		t.Fatal("peek consumed rows")
	}
	popped, err := f.Pop("jobs", 10)
	if err != nil || len(popped) != 10 {
		t.Fatalf("pop = %v (err %v)", popped, err)
	}
	if popped[0][0].I != 1 || popped[9][0].I != 10 {
		t.Fatalf("pop order = %v", popped)
	}
	if n, _ := f.Count("jobs"); n != 90 {
		t.Fatalf("count after pop = %d", n)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	f, err = openFIFOEngine(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	peek, err = f.Peek("jobs", 1)
	if err != nil || len(peek) != 1 || peek[0][0].I != 11 {
		t.Fatalf("reopen peek = %v (err %v)", peek, err)
	}
	if n, _ := f.Count("jobs"); n != 90 {
		t.Fatalf("reopen count = %d", n)
	}
	if err := f.DropQueue("jobs"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Peek("jobs", 1); err == nil {
		t.Fatal("dropped queue still readable")
	}
}

func TestFIFOEnginePageSizeAndDBOption(t *testing.T) {
	dir := t.TempDir()
	db, err := OpenWithOptions(dir, OpenOptions{FifoPageSize: 2048})
	if err != nil {
		t.Fatal(err)
	}
	f, err := db.FIFOEngine()
	if err != nil {
		t.Fatal(err)
	}
	if f.pf.pageSize != 2048 {
		t.Fatalf("page size = %d", f.pf.pageSize)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := db.fifoPageSize(); got != 2048 {
		t.Fatalf("reopen fifo page size = %d", got)
	}
	if _, err := db.Query(t.Context(), "SELECT 1", nil); err != nil {
		t.Fatal(err)
	}
	_ = filepath.Join(dir, "main.mq")
}

// TestFIFOReadOnly covers read-only SELECT/PEEK and rejected writes.
func TestFIFOReadOnly(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := db.Exec(ctx, "CREATE FIFO TABLE q (id BIGINT, name VARCHAR(20))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO q (id,name) VALUES (1,'a')", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := OpenWithOptions(dir, OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	rs, err := ro.Query(ctx, "SELECT id, name FROM q", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 1 {
		t.Fatalf("readonly select = %v (err %v)", rs.Rows, err)
	}
	queues, err := ro.FIFOQueues()
	if err != nil || len(queues) != 1 || queues[0].Name != "q" {
		t.Fatalf("FIFOQueues = %v (err %v)", queues, err)
	}
	if _, err := ro.Exec(ctx, "INSERT INTO q (id,name) VALUES (2,'b')", nil); err == nil {
		t.Fatal("write in readonly FIFO succeeded")
	}
	if _, err := ro.Query(ctx, "FIFO POP q LIMIT 1", nil); err == nil {
		t.Fatal("POP in readonly FIFO succeeded")
	}
}

// TestFIFOEngineCapacityDelay checks capacity rejection and strict-FIFO delay.
func TestFIFOEngineCapacityDelay(t *testing.T) {
	dir := t.TempDir()
	f, err := openFIFOEngine(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cols := []fifoColumn{{Name: "id", Type: TypeBigInt}}
	if err := f.CreateQueueOptions("cap", cols, 2, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Enqueue("cap", []Value{IntValue(1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Enqueue("cap", []Value{IntValue(2)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Enqueue("cap", []Value{IntValue(3)}); err == nil || !strings.Contains(err.Error(), "full") {
		t.Fatalf("capacity err = %v", err)
	}
	if err := f.CreateQueueOptions("d", cols, 10, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Enqueue("d", []Value{IntValue(7)}); err != nil {
		t.Fatal(err)
	}
	if rows, err := f.Peek("d", 1); err != nil || len(rows) != 0 {
		t.Fatalf("delayed peek = %v (err %v)", rows, err)
	}
	if rows, err := f.Pop("d", 1); err != nil || len(rows) != 0 {
		t.Fatalf("delayed pop = %v (err %v)", rows, err)
	}
	time.Sleep(1100 * time.Millisecond)
	if rows, err := f.Peek("d", 1); err != nil || len(rows) != 1 {
		t.Fatalf("visible peek = %v (err %v)", rows, err)
	}
	if rows, err := f.Pop("d", 1); err != nil || len(rows) != 1 || rows[0][0].I != 7 {
		t.Fatalf("visible pop = %v (err %v)", rows, err)
	}
}

// TestFIFOAckStateMachine covers claim/ack/fail/retry/timeout/failed view.
func TestFIFOAckStateMachine(t *testing.T) {
	dir := t.TempDir()
	f, err := openFIFOEngine(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cols := []fifoColumn{{Name: "id", Type: TypeBigInt}}
	if err := f.CreateQueueFull("q", cols, 10, 0, 1, 1, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.EnqueueMessage("q", []Value{IntValue(1)}); err != nil {
		t.Fatal(err)
	}
	claims, err := f.Claim("q", 1, 0)
	if err != nil || len(claims) != 1 || claims[0].Token == 0 {
		t.Fatalf("claim = %v (err %v)", claims, err)
	}
	if err := f.Ack("q", claims[0].MsgID, claims[0].Token); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.Count("q"); n != 0 {
		t.Fatalf("count after ack = %d", n)
	}

	// fail 后重入队（retry 0 < Retry 1）
	if _, _, err := f.EnqueueMessage("q", []Value{IntValue(2)}); err != nil {
		t.Fatal(err)
	}
	claims, err = f.Claim("q", 1, 0)
	if err != nil || len(claims) != 1 {
		t.Fatal(err)
	}
	if err := f.Fail("q", claims[0].MsgID, claims[0].Token, 0); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.Count("q"); n != 1 {
		t.Fatalf("count after requeue = %d", n)
	}
	// 第二次失败达到 Retry=1，进失败视图
	claims, err = f.Claim("q", 1, 0)
	if err != nil || len(claims) != 1 {
		t.Fatal(err)
	}
	if err := f.Fail("q", claims[0].MsgID, claims[0].Token, 0); err != nil {
		t.Fatal(err)
	}
	failed, err := f.FailedRows("q", 10)
	if err != nil || len(failed) != 1 || failed[0].Retry != 1 {
		t.Fatalf("failed view = %v (err %v)", failed, err)
	}
	if err := f.RetryFailed("q", failed[0].MsgID); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.Count("q"); n != 1 {
		t.Fatalf("count after manual retry = %d", n)
	}
	if err := f.DropFailed("q", failed[0].MsgID); err == nil {
		t.Fatal("dropped failed message still present")
	}
	// 租约超时：1 秒租约，等 1.1 秒后 CLAIM 应回收并重投
	claims, err = f.Claim("q", 1, 0)
	if err != nil || len(claims) != 1 {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	again, err := f.Claim("q", 1, 0)
	if err != nil || len(again) != 1 || again[0].MsgID != claims[0].MsgID {
		t.Fatalf("expired reclaim = %v (err %v)", again, err)
	}
	if err := f.Ack("q", again[0].MsgID, again[0].Token); err != nil {
		t.Fatal(err)
	}
}

// TestFIFOFragmentation measures file size/free pages across enqueue/drain
// cycles. Gated: NEMO_FIFO_FRAG=1 go test ./engine -run TestFIFOFragmentation -v
func TestFIFOFragmentation(t *testing.T) {
	if os.Getenv(consts.NEMO_ENV_FIFO_FRAG) != "1" {
		t.Skip("set NEMO_FIFO_FRAG=1 to run the FIFO fragmentation probe")
	}
	dir := t.TempDir()
	f, err := openFIFOEngine(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cols := []fifoColumn{{Name: "id", Type: TypeBigInt}, {Name: "s", Type: TypeVarChar, Length: 40}}
	if err := f.CreateQueueFull("q", cols, 100000, 0, 30, 3, 0); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "main.mq")
	report := func(label string) {
		t.Helper()
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		total := f.pf.header.NextPageID
		free := uint64(len(f.pf.freePages))
		trailing := uint64(0)
		for i := total - 1; i > 0 && f.pf.freeSet[i]; i-- {
			trailing++
		}
		used := total - 1 - free
		t.Logf("%-24s bytes=%8d pages=%6d used=%6d free=%6d trailing_free=%6d count=%d",
			label, st.Size(), total, used, free, trailing, f.queues["q"].Count)
	}
	enqueue := func(n int) {
		for i := 0; i < n; i++ {
			if _, err := f.Enqueue("q", []Value{IntValue(int64(i + 1)), StringValue("row-" + intToString(i))}); err != nil {
				t.Fatal(err)
			}
		}
	}
	enqueue(20000)
	report("enqueue 20k")
	if _, err := f.Pop("q", 10000); err != nil {
		t.Fatal(err)
	}
	report("pop 10k")
	enqueue(10000)
	report("enqueue 10k again")
	if _, err := f.Pop("q", 100000); err != nil {
		t.Fatal(err)
	}
	report("drain all")
	size, err := f.pf.planTruncateFreeTail()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.pf.flushHeader(); err != nil {
		t.Fatal(err)
	}
	if size > 0 {
		if err := f.pf.file.Truncate(size); err != nil {
			t.Fatal(err)
		}
	}
	report("after tail truncate")
}
