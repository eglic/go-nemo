// SPDX-License-Identifier: MIT

package engine

import (
	"path/filepath"
	"testing"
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
	if err := f.CreateQueue("jobs", cols); err != nil {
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
