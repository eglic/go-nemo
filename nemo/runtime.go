// SPDX-License-Identifier: MIT

// Package nemo is the process-level shared runtime above engine.DB.
//
// One Runtime exists per database directory. It owns the only engine.DB,
// serializes commands through a single executor, and hands out logical
// connections. Script-facing bindings and the managed database/sql driver sit
// above it; maintenance tools use the exclusive package instead.
package nemo

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

// ErrClosed is returned when the runtime or a connection is already closed.
var ErrClosed = errors.New("nemo: runtime is closed")

// Runtime is the per-directory shared runtime. Use OpenRuntime; the zero value
// is invalid.
type Runtime struct {
	dir  string
	db   *engine.DB
	cfg  engine.NemoConfig
	exec *executor
	sem  chan struct{}

	mu        sync.Mutex
	cond      *sync.Cond
	openRefs  int
	conns     int
	closing   bool
	closed    bool
	idleTimer *time.Timer
	idleGen   uint64
}

var registry = struct {
	sync.Mutex
	m map[string]*Runtime
}{m: make(map[string]*Runtime)}

// OpenRuntime opens (or reuses) the runtime for dir. Every successful call must
// be paired with Close. Options only take effect when the directory's first
// runtime is created.
func OpenRuntime(dir string, opts engine.OpenOptions) (*Runtime, error) {
	if dir == "" {
		return nil, errors.New("nemo: database directory is empty")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	registry.Lock()
	defer registry.Unlock()
	if rt := registry.m[abs]; rt != nil {
		rt.mu.Lock()
		if rt.closing || rt.closed {
			rt.mu.Unlock()
			return nil, ErrClosed
		}
		rt.cancelIdleLocked()
		rt.openRefs++
		rt.mu.Unlock()
		return rt, nil
	}
	db, err := engine.OpenWithOptions(abs, opts)
	if err != nil {
		return nil, err
	}
	cfg := db.NemoConfig()
	rt := &Runtime{dir: abs, db: db, cfg: cfg, openRefs: 1}
	rt.cond = sync.NewCond(&rt.mu)
	if cfg.MaxActive > 0 {
		rt.sem = make(chan struct{}, cfg.MaxActive)
	}
	rt.exec = newExecutor()
	registry.m[abs] = rt
	return rt, nil
}

// Path returns the absolute database directory.
func (r *Runtime) Path() string { return r.dir }

// Config returns the database configuration snapshot.
func (r *Runtime) Config() engine.NemoConfig { return r.cfg }

// Engine exposes the underlying engine for metadata/inspection bridges. It must
// not be handed to scripts or maintenance code; exclusive maintenance uses the
// exclusive package.
func (r *Runtime) Engine() *engine.DB { return r.db }

// Close releases one OpenRuntime reference. If it was the last reference, the
// engine stays open for @@engine_idle_time seconds (zero closes immediately);
// a later OpenRuntime cancels that idle timer and reuses the engine.
func (r *Runtime) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.closed || r.closing {
		r.mu.Unlock()
		return nil
	}
	if r.openRefs > 0 {
		r.openRefs--
	}
	if r.openRefs > 0 {
		r.mu.Unlock()
		return nil
	}
	if r.idleTimer != nil {
		r.mu.Unlock()
		return nil
	}
	if idle := r.db.EngineIdleTime(); idle > 0 {
		r.scheduleIdleLocked(idle)
		r.mu.Unlock()
		return nil
	}
	r.closing = true
	r.cancelIdleLocked()
	for r.conns > 0 {
		r.cond.Wait()
	}
	r.mu.Unlock()
	return r.finishClose()
}

// Shutdown closes the engine immediately, cancelling any idle timer. It is the
// explicit process/shutdown path; ordinary callers release references with
// Close.
func (r *Runtime) Shutdown() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.closed || r.closing {
		r.mu.Unlock()
		return nil
	}
	r.closing = true
	r.cancelIdleLocked()
	for r.conns > 0 {
		r.cond.Wait()
	}
	r.mu.Unlock()
	return r.finishClose()
}

func (r *Runtime) finishClose() error {
	r.exec.close()
	err := r.db.Close()

	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	registry.Lock()
	if registry.m[r.dir] == r {
		delete(registry.m, r.dir)
	}
	registry.Unlock()
	return err
}

func (r *Runtime) scheduleIdleLocked(d time.Duration) {
	r.cancelIdleLocked()
	gen := r.idleGen
	r.idleTimer = time.AfterFunc(d, func() {
		r.mu.Lock()
		if r.idleGen != gen || r.openRefs > 0 || r.closing || r.closed {
			r.mu.Unlock()
			return
		}
		r.idleTimer = nil
		r.closing = true
		for r.conns > 0 {
			r.cond.Wait()
		}
		r.mu.Unlock()
		_ = r.finishClose()
	})
}

func (r *Runtime) cancelIdleLocked() {
	r.idleGen++
	if r.idleTimer != nil {
		r.idleTimer.Stop()
		r.idleTimer = nil
	}
}

// Shutdown closes the managed runtime for dir immediately. It is used by
// hosts that want to release the engine and its directory lock on process
// shutdown instead of waiting for the idle timer.
func Shutdown(dir string) error {
	if dir == "" {
		return nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	registry.Lock()
	rt := registry.m[abs]
	registry.Unlock()
	if rt == nil {
		return nil
	}
	return rt.Shutdown()
}

// ShutdownAll closes every managed runtime immediately.
func ShutdownAll() error {
	registry.Lock()
	all := make([]*Runtime, 0, len(registry.m))
	for _, rt := range registry.m {
		all = append(all, rt)
	}
	registry.Unlock()
	var first error
	for _, rt := range all {
		if err := rt.Shutdown(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Acquire returns a logical connection. The connection must be closed.
func (r *Runtime) Acquire(ctx context.Context) (*Conn, error) {
	if r == nil {
		return nil, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	if r.closing || r.closed {
		r.mu.Unlock()
		return nil, ErrClosed
	}
	r.mu.Unlock()
	if r.sem != nil {
		select {
		case r.sem <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	r.mu.Lock()
	if r.closing || r.closed {
		r.mu.Unlock()
		if r.sem != nil {
			<-r.sem
		}
		return nil, ErrClosed
	}
	r.conns++
	r.mu.Unlock()
	return &Conn{rt: r}, nil
}

// Stats is a snapshot of runtime activity for status pages.
type Stats struct {
	OpenRefs int
	Conns    int
	Queue    int
	Executed int64
}

// Stats returns a cheap runtime snapshot.
func (r *Runtime) Stats() Stats {
	if r == nil {
		return Stats{}
	}
	r.mu.Lock()
	s := Stats{OpenRefs: r.openRefs, Conns: r.conns}
	r.mu.Unlock()
	if r.exec != nil {
		s.Queue = len(r.exec.tasks)
		s.Executed = r.exec.executed.Load()
	}
	return s
}

// Conn is one logical connection on a Runtime. It is not safe for concurrent
// use by multiple goroutines; database/sql already serializes per connection.
type Conn struct {
	rt     *Runtime
	mu     sync.Mutex
	tx     *engine.Tx
	err    error
	closed bool
}

// Close rolls back an active transaction and releases the logical connection.
func (c *Conn) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	tx := c.tx
	c.tx = nil
	c.mu.Unlock()
	if tx != nil {
		_ = c.rt.submit(context.Background(), func() { _ = tx.Rollback() })
	}
	c.rt.mu.Lock()
	c.rt.conns--
	c.rt.cond.Broadcast()
	c.rt.mu.Unlock()
	if c.rt.sem != nil {
		<-c.rt.sem
	}
	return nil
}

// Exec runs a statement on the connection (or its active transaction).
func (c *Conn) Exec(ctx context.Context, query string, args []any) (engine.Result, error) {
	var res engine.Result
	err := c.run(ctx, func() error {
		var err error
		res, err = c.execer().Exec(engine.WithSource(ctx, "runtime"), query, args)
		return err
	})
	return res, err
}

// Query runs a query on the connection (or its active transaction).
func (c *Conn) Query(ctx context.Context, query string, args []any) (engine.ResultSet, error) {
	var rs engine.ResultSet
	err := c.run(ctx, func() error {
		var err error
		rs, err = c.execer().Query(engine.WithSource(ctx, "runtime"), query, args)
		return err
	})
	return rs, err
}

// Begin starts a transaction on this logical connection.
func (c *Conn) Begin(ctx context.Context) error {
	return c.run(ctx, func() error {
		tx, err := c.rt.db.Begin()
		if err != nil {
			return err
		}
		c.mu.Lock()
		c.tx = tx
		c.mu.Unlock()
		return nil
	})
}

// Commit commits the active transaction.
func (c *Conn) Commit(ctx context.Context) error {
	c.mu.Lock()
	tx := c.tx
	c.mu.Unlock()
	if tx == nil {
		return errors.New("nemo: no active transaction")
	}
	err := c.run(ctx, func() error {
		err := tx.Commit()
		if err == nil {
			c.mu.Lock()
			c.tx = nil
			c.mu.Unlock()
		}
		return err
	})
	return err
}

// Rollback rolls back the active transaction.
func (c *Conn) Rollback(ctx context.Context) error {
	c.mu.Lock()
	tx := c.tx
	c.mu.Unlock()
	if tx == nil {
		return errors.New("nemo: no active transaction")
	}
	return c.run(ctx, func() error {
		err := tx.Rollback()
		c.mu.Lock()
		c.tx = nil
		c.mu.Unlock()
		return err
	})
}

type execer interface {
	Exec(context.Context, string, []any) (engine.Result, error)
	Query(context.Context, string, []any) (engine.ResultSet, error)
}

func (c *Conn) execer() execer {
	c.mu.Lock()
	tx := c.tx
	c.mu.Unlock()
	if tx != nil {
		return tx
	}
	return c.rt.db
}

func (c *Conn) run(ctx context.Context, fn func() error) error {
	if c == nil || c.closed {
		return ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	c.err = nil
	c.mu.Unlock()
	if err := c.rt.submit(ctx, func() { c.setErr(fn()) }); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *Conn) setErr(err error) { c.mu.Lock(); c.err = err; c.mu.Unlock() }

// executor serializes all public commands for one database.
type executor struct {
	tasks    chan task
	done     chan struct{}
	stopOnce sync.Once
	executed atomicInt64
}

type task struct {
	fn   func()
	done chan struct{}
}

type atomicInt64 struct {
	mu sync.Mutex
	n  int64
}

func (a *atomicInt64) Add(n int64) { a.mu.Lock(); a.n += n; a.mu.Unlock() }
func (a *atomicInt64) Load() int64 { a.mu.Lock(); defer a.mu.Unlock(); return a.n }

func newExecutor() *executor {
	e := &executor{tasks: make(chan task, 256), done: make(chan struct{})}
	go func() {
		for {
			select {
			case t := <-e.tasks:
				t.fn()
				e.executed.Add(1)
				close(t.done)
			case <-e.done:
				return
			}
		}
	}()
	return e
}

func (e *executor) submit(ctx context.Context, fn func()) error {
	if ctx == nil {
		ctx = context.Background()
	}
	t := task{fn: fn, done: make(chan struct{})}
	select {
	case e.tasks <- t:
	case <-ctx.Done():
		return ctx.Err()
	case <-e.done:
		return ErrClosed
	}
	select {
	case <-t.done:
		return nil
	case <-e.done:
		return ErrClosed
	}
}

func (e *executor) close() {
	e.stopOnce.Do(func() {
		close(e.done)
		for {
			select {
			case t := <-e.tasks:
				close(t.done)
			default:
				return
			}
		}
	})
}

func (r *Runtime) submit(ctx context.Context, fn func()) error {
	return r.exec.submit(ctx, fn)
}
