// SPDX-License-Identifier: MIT

package nemo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine"
	"git.ziima.cn/eglic/nss-nemo/exclusive"
)

func TestRuntimeSharedConnectionsAndExclusive(t *testing.T) {
	dir := t.TempDir()
	rt, err := OpenRuntime(dir, engine.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c, err := rt.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, "CREATE TABLE t (id INTEGER PRIMARY KEY, v VARCHAR(20))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, "INSERT INTO t VALUES (1, 'a')", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := c.Query(ctx, "SELECT v FROM t WHERE id = 1", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].S != "a" {
		t.Fatalf("query = %+v (err %v)", rs.Rows, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}

	// Exclusive must be refused while the managed runtime holds the directory.
	if db, err := exclusive.Open(dir, engine.OpenOptions{}); err == nil {
		_ = db.Close()
		t.Fatal("exclusive open succeeded while runtime active")
	}
	// Reuse through a second runtime reference.
	rt2, err := OpenRuntime(dir, engine.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rt2 != rt {
		t.Fatal("runtime was not shared")
	}
	if err := rt2.Close(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	// Default idle time keeps the engine alive; explicit shutdown releases it.
	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}

	db, err := exclusive.Open(dir, engine.OpenOptions{})
	if err != nil {
		t.Fatalf("exclusive after runtime close: %v", err)
	}
	if _, err := db.Engine().Query(ctx, "SELECT count(*) FROM t", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeConcurrentConnectionsSerialized(t *testing.T) {
	dir := t.TempDir()
	rt, err := OpenRuntime(dir, engine.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown()
	ctx := context.Background()
	c, err := rt.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, "CREATE TABLE t (id INTEGER PRIMARY KEY)", nil); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for w := 0; w < 8; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := rt.Acquire(ctx)
			if err != nil {
				errs <- err
				return
			}
			defer conn.Close()
			for i := 0; i < 20; i++ {
				id := int64(w*100 + i + 1)
				if _, err := conn.Exec(ctx, "INSERT INTO t VALUES (?)", []any{id}); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	c, err = rt.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	rs, err := c.Query(ctx, "SELECT count(*) FROM t", nil)
	if err != nil || rs.Rows[0][0].I != 160 {
		t.Fatalf("count = %+v (err %v)", rs.Rows, err)
	}
	if s := rt.Stats(); s.Conns != 1 || s.Executed == 0 {
		t.Fatalf("stats = %+v", s)
	}
}

func TestRuntimeMaxActiveFromConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nemo.cnf"), []byte("nemo {\n pool { max_active : 1 }\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt, err := OpenRuntime(dir, engine.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown()
	c1, err := rt.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := rt.Acquire(ctx); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("second acquire err = %v", err)
	}
	_ = c1.Close()
	c2, err := rt.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_ = c2.Close()
}

// Engine idle time is SQL-writable: default 5s keeps the runtime reusable after
// its last reference closes, while 0 closes the engine immediately.
func TestRuntimeEngineIdleTime(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = Shutdown(dir) })
	rt, err := OpenRuntime(dir, engine.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c, err := rt.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := c.Query(ctx, "SELECT @@ENGINE_IDLE_TIME", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != engine.DefaultEngineIdleTime {
		t.Fatalf("default engine idle time = %+v (err %v)", rs.Rows, err)
	}
	_ = c.Close()

	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	rt2, err := OpenRuntime(dir, engine.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rt2 != rt {
		t.Fatal("runtime was closed despite non-zero engine idle time")
	}

	c, err = rt2.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, "SET @@ENGINE_IDLE_TIME = 0", nil); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if err := rt2.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := exclusive.Open(dir, engine.OpenOptions{})
	if err != nil {
		t.Fatalf("exclusive after idle_time=0: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
