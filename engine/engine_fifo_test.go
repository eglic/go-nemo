// SPDX-License-Identifier: MIT

package engine

import (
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
	_ = filepath.Join(dir, "fifo.nm")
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
