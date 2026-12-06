package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// txSavepoint records the pending-row set at the moment a savepoint was made.
type txSavepoint struct {
	name    string
	pending map[string][]int
}

// Tx is a connection-scoped transaction with read-committed visibility.
type Tx struct {
	db         *DB
	id         uint64
	mu         sync.Mutex
	pending    map[string][]int
	savepoints []txSavepoint
	done       bool
}

// Begin starts a new transaction.
func (d *DB) Begin() (*Tx, error) {
	d.mu.Lock()
	d.nextTx++
	id := d.nextTx
	d.mu.Unlock()
	if _, err := d.wal.append(walTypeTxnBegin, id, nil); err != nil {
		return nil, err
	}
	return &Tx{
		db:         d,
		id:         id,
		pending:    make(map[string][]int),
		savepoints: nil,
	}, nil
}

func (t *Tx) owns(table string, idx int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, i := range t.pending[table] {
		if i == idx {
			return true
		}
	}
	return false
}

func (t *Tx) collectRefs() []rowRef {
	t.mu.Lock()
	defer t.mu.Unlock()
	var refs []rowRef
	for table, indices := range t.pending {
		for _, i := range indices {
			refs = append(refs, rowRef{Table: table, Index: i})
		}
	}
	return refs
}

func clonePending(m map[string][]int) map[string][]int {
	out := make(map[string][]int, len(m))
	for table, indices := range m {
		out[table] = append([]int(nil), indices...)
	}
	return out
}

// Savepoint records the current pending-row set under name.
func (t *Tx) Savepoint(name string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return errors.New("transaction already finished")
	}
	t.savepoints = append(t.savepoints, txSavepoint{name: name, pending: clonePending(t.pending)})
	return nil
}

// RollbackTo hides rows created after the named savepoint and drops savepoints
// declared above it. The named savepoint remains active.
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
	sp := t.savepoints[pos]
	var refs []rowRef
	for table, indices := range t.pending {
		kept := sp.pending[table]
		if len(indices) <= len(kept) {
			continue
		}
		for _, idx := range indices[len(kept):] {
			refs = append(refs, rowRef{Table: table, Index: idx})
		}
	}
	t.pending = clonePending(sp.pending)
	// ROLLBACK TO keeps the named savepoint; only savepoints above it vanish.
	t.savepoints = t.savepoints[:pos+1]
	t.mu.Unlock()
	if len(refs) > 0 {
		t.db.mark(refs, flagDeleted)
	}
	return t.db.flushInTxn(t.id)
}

// Release forgets a savepoint without changing the pending-row set.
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

// Commit makes the transaction's rows visible and durable.
func (t *Tx) Commit() error {
	t.mu.Lock()
	if t.done {
		t.mu.Unlock()
		return errors.New("transaction already finished")
	}
	t.done = true
	t.mu.Unlock()

	refs := t.collectRefs()
	t.db.mark(refs, flagCommitted)
	if err := t.db.flushInTxn(t.id); err != nil {
		return err
	}
	if _, err := t.db.wal.append(walTypeTxnCommit, t.id, nil); err != nil {
		return err
	}
	return nil
}

// Rollback hides the transaction's rows permanently.
func (t *Tx) Rollback() error {
	t.mu.Lock()
	if t.done {
		t.mu.Unlock()
		return errors.New("transaction already finished")
	}
	t.done = true
	t.mu.Unlock()

	refs := t.collectRefs()
	t.db.mark(refs, flagDeleted)
	if _, err := t.db.wal.append(walTypeTxnAbort, t.id, nil); err != nil {
		return err
	}
	if _, err := t.db.wal.append(walTypeTxnEnd, t.id, nil); err != nil {
		return err
	}
	return nil
}
