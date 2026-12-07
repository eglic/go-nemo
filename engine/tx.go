package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// txSavepoint snapshots the complete private write set. This covers INSERT,
// UPDATE and DELETE, unlike the old implementation which only tracked inserts.
type txSavepoint struct {
	name  string
	views map[string]*Table
}

// Tx is a connection-scoped transaction.
//
// Writes are applied to private copy-on-write table views. Other readers keep
// seeing the shared, committed tables until Commit publishes the views in one
// critical section. This gives read-committed visibility, real rollback for
// every DML kind, and avoids mutating rows that a concurrent scan may hold.
type Tx struct {
	db         *DB
	id         uint64
	mu         sync.Mutex
	views      map[string]*Table
	savepoints []txSavepoint
	done       bool
	implicit   bool
	holdsWrite bool
}

func newTx(db *DB, id uint64, implicit bool) *Tx {
	return &Tx{db: db, id: id, implicit: implicit, views: make(map[string]*Table)}
}

// acquireWrite serializes a write transaction from its first table view until
// publish. Explicit transactions hold the lock for their whole lifetime.
func (t *Tx) acquireWrite() {
	if !t.holdsWrite {
		t.db.writeMu.Lock()
		t.holdsWrite = true
	}
}

func (t *Tx) releaseWrite() {
	if t.holdsWrite {
		t.holdsWrite = false
		t.db.writeMu.Unlock()
	}
}

// viewFor returns the transaction-private view of a table, creating it from
// the shared table on first use. The returned Table is never shared with other
// transactions, so its rows may be modified without holding d.mu.
func (t *Tx) viewFor(name string, shared *Table) *Table {
	t.acquireWrite()
	t.mu.Lock()
	defer t.mu.Unlock()
	if v := t.views[name]; v != nil {
		return v
	}
	shared.mu.RLock()
	v := &Table{
		Name:        shared.Name,
		Cols:        append([]Column(nil), shared.Cols...),
		Rows:        cloneRows(shared.Rows),
		Flags:       append([]uint8(nil), shared.Flags...),
		RecordIDs:   append([]RecordID(nil), shared.RecordIDs...),
		RootPage:    shared.RootPage,
		AutoColIdx:  shared.AutoColIdx,
		AutoSeqName: shared.AutoSeqName,
	}
	shared.mu.RUnlock()
	t.views[name] = v
	return v
}

func cloneRows(rows []Row) []Row {
	out := make([]Row, len(rows))
	for i, r := range rows {
		out[i] = cloneRow(r)
	}
	return out
}

func cloneViews(views map[string]*Table) map[string]*Table {
	out := make(map[string]*Table, len(views))
	for name, v := range views {
		v.mu.RLock()
		out[name] = &Table{
			Name:        v.Name,
			Cols:        append([]Column(nil), v.Cols...),
			Rows:        cloneRows(v.Rows),
			Flags:       append([]uint8(nil), v.Flags...),
			RecordIDs:   append([]RecordID(nil), v.RecordIDs...),
			RootPage:    v.RootPage,
			AutoColIdx:  v.AutoColIdx,
			AutoSeqName: v.AutoSeqName,
		}
		v.mu.RUnlock()
	}
	return out
}

// Begin starts a new transaction with a globally unique id.
func (d *DB) Begin() (*Tx, error) {
	id := d.allocTxID()
	if _, err := d.wal.append(walTypeTxnBegin, id, nil); err != nil {
		return nil, err
	}
	return newTx(d, id, false), nil
}

// Savepoint records the complete write set under name.
func (t *Tx) Savepoint(name string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return errors.New("transaction already finished")
	}
	t.savepoints = append(t.savepoints, txSavepoint{
		name:  name,
		views: cloneViews(t.views),
	})
	return nil
}

// RollbackTo restores the write set captured at the named savepoint.
func (t *Tx) RollbackTo(name string) error {
	t.mu.Lock()
	if t.done {
		t.mu.Unlock()
		return errors.New("transaction already finished")
	}
	pos := -1
	for i := len(t.savepoints) - 1; i >= 0; i-- {
		if strings.EqualFold(t.savepoints[i].name, name) {
			pos = i
			break
		}
	}
	if pos < 0 {
		t.mu.Unlock()
		return fmt.Errorf("savepoint %q does not exist", name)
	}
	t.views = cloneViews(t.savepoints[pos].views)
	t.savepoints = t.savepoints[:pos+1]
	t.mu.Unlock()
	return nil
}

// Release forgets a savepoint without changing the write set.
func (t *Tx) Release(name string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return errors.New("transaction already finished")
	}
	pos := -1
	for i := len(t.savepoints) - 1; i >= 0; i-- {
		if strings.EqualFold(t.savepoints[i].name, name) {
			pos = i
			break
		}
	}
	if pos < 0 {
		return fmt.Errorf("savepoint %q does not exist", name)
	}
	t.savepoints = append(t.savepoints[:pos], t.savepoints[pos+1:]...)
	return nil
}

// Exec executes a statement inside the transaction.
func (t *Tx) Exec(ctx context.Context, query string, args []any) (Result, error) {
	return t.db.exec(ctx, query, args, t)
}

// Query executes a SELECT inside the transaction.
func (t *Tx) Query(ctx context.Context, query string, args []any) (ResultSet, error) {
	return t.db.query(ctx, query, args, t)
}

// Commit publishes all private views, persists them and logs the commit.
func (t *Tx) Commit() error {
	t.mu.Lock()
	if t.done {
		t.mu.Unlock()
		return errors.New("transaction already finished")
	}
	t.done = true
	views := t.views
	t.views = nil
	t.mu.Unlock()
	defer t.releaseWrite()

	d := t.db
	if err := d.applyViews(views); err != nil {
		return err
	}
	if err := d.flushInTxn(t.id); err != nil {
		return err
	}
	if _, err := d.wal.append(walTypeTxnCommit, t.id, nil); err != nil {
		return err
	}
	return nil
}

// commitImplicit publishes the write set without a separate WAL transaction;
// Flush creates the implicit autocommit transaction.
func (t *Tx) commitImplicit() error {
	t.mu.Lock()
	if t.done {
		t.mu.Unlock()
		return errors.New("transaction already finished")
	}
	t.done = true
	views := t.views
	t.views = nil
	t.mu.Unlock()
	defer t.releaseWrite()
	if err := t.db.applyViews(views); err != nil {
		return err
	}
	return t.db.Flush()
}

// Rollback discards the private write set. Nothing was ever published, so no
// data page needs to be restored.
func (t *Tx) Rollback() error {
	t.mu.Lock()
	if t.done {
		t.mu.Unlock()
		return errors.New("transaction already finished")
	}
	t.done = true
	t.views = nil
	t.mu.Unlock()
	defer t.releaseWrite()

	if _, err := t.db.wal.append(walTypeTxnAbort, t.id, nil); err != nil {
		return err
	}
	if _, err := t.db.wal.append(walTypeTxnEnd, t.id, nil); err != nil {
		return err
	}
	return nil
}

// applyViews replaces table contents in one critical section. Row slices are
// swapped wholesale rather than mutated, so concurrent readers keep a stable
// snapshot of the rows they captured.
func (d *DB) applyViews(views map[string]*Table) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fmt.Errorf("database is closed")
	}
	for name, v := range views {
		shared := d.tables[name]
		if shared == nil {
			continue
		}
		// Take the table lock as well: scans hold t.mu.RLock while iterating
		// rows. d.mu alone does not protect the row slice header.
		shared.mu.Lock()
		v.mu.RLock()
		shared.Rows = v.Rows
		shared.Flags = v.Flags
		shared.RecordIDs = v.RecordIDs
		shared.RootPage = v.RootPage
		shared.AutoColIdx = v.AutoColIdx
		shared.AutoSeqName = v.AutoSeqName
		shared.indexCache = nil
		v.mu.RUnlock()
		shared.mu.Unlock()
	}
	return nil
}
