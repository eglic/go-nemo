// SPDX-License-Identifier: MIT

package engine

// 0.4 acceptance: concurrent readers, writers and checkpoints.

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrentReadersWritersCheckpoint(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE conc (id INTEGER PRIMARY KEY, v INTEGER)", nil); err != nil {
		t.Fatal(err)
	}

	const writers = 3
	const perWriter = 400
	var failures atomic.Int64
	stop := make(chan struct{})
	var readersWg sync.WaitGroup
	for r := 0; r < 2; r++ {
		r := r
		readersWg.Add(1)
		go func() {
			defer readersWg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				id := int64(r*1000000 + 1)
				if _, err := db.Query(ctx, "SELECT v FROM conc WHERE id = ?", []any{id}); err != nil {
					failures.Add(1)
					t.Logf("reader %d query: %v", r, err)
					return
				}
			}
		}()
	}
	readersWg.Add(1)
	go func() {
		defer readersWg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := db.Checkpoint(); err != nil && !strings.Contains(err.Error(), "blocked by") {
				failures.Add(1)
				t.Logf("checkpoint: %v", err)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	var writersWg sync.WaitGroup
	for w := 0; w < writers; w++ {
		w := w
		writersWg.Add(1)
		go func() {
			defer writersWg.Done()
			for i := 0; i < perWriter; i++ {
				id := int64(w*1000000 + i + 1)
				if _, err := db.Exec(ctx, "INSERT INTO conc VALUES (?, ?)", []any{id, id * 2}); err != nil {
					failures.Add(1)
					t.Logf("writer %d insert %d: %v", w, id, err)
					return
				}
			}
		}()
	}

	done := make(chan struct{})
	go func() { writersWg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(120 * time.Second):
		close(stop)
		readersWg.Wait()
		t.Fatal("writers timed out")
	}
	close(stop)
	readersDone := make(chan struct{})
	go func() { readersWg.Wait(); close(readersDone) }()
	select {
	case <-readersDone:
	case <-time.After(30 * time.Second):
		t.Fatal("readers/checkpointer did not stop")
	}

	if n := failures.Load(); n != 0 {
		t.Fatalf("%d concurrent operations failed", n)
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatalf("final checkpoint: %v", err)
	}
	want := int64(writers * perWriter)
	if got := countRows(t, db, "SELECT id FROM conc"); got != int(want) {
		t.Fatalf("row count = %d, want %d", got, want)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := countRows(t, db, "SELECT id FROM conc"); got != int(want) {
		t.Fatalf("row count after reopen = %d, want %d", got, want)
	}
	for _, id := range []int64{1, 1000001, 2000001} {
		rs, err := db.Query(ctx, "SELECT v FROM conc WHERE id = ?", []any{id})
		if err != nil || len(rs.Rows) != 1 {
			t.Fatalf("lookup %d = %v (err %v)", id, rs.Rows, err)
		}
	}
}
