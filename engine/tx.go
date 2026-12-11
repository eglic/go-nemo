// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
)

// txSavepoint snapshots the complete private write set. This covers INSERT,
// UPDATE and DELETE, unlike the old implementation which only tracked inserts.
type txSavepoint struct {
	name  string
	views map[string]*Table
}

// Tx is a connection-scoped transaction using snapshot isolation.
//
// A transaction captures a commit timestamp at Begin. Scans materialize rows
// visible at that timestamp from per-row version chains, so a concurrent
// commit is never observed halfway through. Writes go to private views keyed
// by logical row id; commit detects write/write conflicts per row and merges
// only the changed rows into shared state.
type Tx struct {
	db         *DB
	id         uint64
	mu         sync.Mutex
	views      map[string]*Table
	ctes       map[string]*Table // statement-scoped CTE relations, never persisted
	savepoints []txSavepoint
	snapshotTS uint64
	commitTS   uint64
	done       bool
	implicit   bool
}

func newTx(db *DB, id uint64, implicit bool, snapshotTS uint64) *Tx {
	return &Tx{
		db:         db,
		id:         id,
		implicit:   implicit,
		snapshotTS: snapshotTS,
		views:      make(map[string]*Table),
		ctes:       make(map[string]*Table),
	}
}

// viewFor returns the transaction-private view of a table, created from the
// transaction's snapshot on first use. The returned Table is never shared
// with other transactions, so its rows may be modified without holding d.mu.
func (t *Tx) viewFor(name string, shared *Table) *Table {
	t.mu.Lock()
	defer t.mu.Unlock()
	if v := t.views[name]; v != nil {
		return v
	}
	v := lazySnapshotView(shared, t.snapshotTS)
	t.views[name] = v
	return v
}

func copyDirty(d map[uint64]bool) map[uint64]bool {
	if d == nil {
		return nil
	}
	out := make(map[uint64]bool, len(d))
	for id := range d {
		out[id] = true
	}
	return out
}

func cloneRows(rows []Row) []Row {
	out := make([]Row, len(rows))
	for i, r := range rows {
		out[i] = cloneRow(r)
	}
	return out
}

// cloneViews copies private views for savepoints, preserving row identities.
func cloneViews(views map[string]*Table) map[string]*Table {
	out := make(map[string]*Table, len(views))
	for name, v := range views {
		v.mu.RLock()
		out[name] = &Table{
			Name:        v.Name,
			Cols:        append([]Column(nil), v.Cols...),
			Rows:        cloneRows(v.Rows),
			Flags:       append([]uint8(nil), v.Flags...),
			RowIDs:      append([]uint64(nil), v.RowIDs...),
			dirty:       copyDirty(v.dirty),
			mvcc:        v.mvcc,
			pf:          v.pf,
			SpaceID:     v.SpaceID,
			RootPage:    v.RootPage,
			AutoColIdx:  v.AutoColIdx,
			AutoSeqName: v.AutoSeqName,
			base:        v.base,
			snapshotTS:  v.snapshotTS,
		}
		v.mu.RUnlock()
	}
	return out
}

// Begin starts a new transaction with a globally unique id and a stable
// snapshot of all committed rows.
func (d *DB) Begin() (*Tx, error) {
	if d.readOnly {
		return nil, wrapError(ErrorReadOnly, ErrReadOnly, "database is read-only")
	}
	id := d.allocTxID()
	ts := loadCommitTS(d)
	if _, err := d.wal.append(walTypeTxnBegin, id, nil); err != nil {
		return nil, err
	}
	d.active.add(id, ts)
	return newTx(d, id, false, ts), nil
}

// statementTx returns a read-only, autocommit statement snapshot. It pins one
// commit timestamp for the lifetime of a single statement so FROM, index
// probes, JOINs and derived tables all observe the same committed state. It is
// registered with activeSnapshots so concurrent commits cannot GC a version
// the statement still needs. It writes no WAL records and must be released
// with release() when the statement finishes.
func (d *DB) statementTx() *Tx {
	id := d.allocTxID()
	ts := loadCommitTS(d)
	d.active.add(id, ts)
	return newTx(d, id, true, ts)
}

func (t *Tx) release() {
	t.done = true
	t.db.active.remove(t.id)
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

// Commit persists and publishes the private write set. Publish happens only
// after the WAL commit record is durable, and the whole sequence holds d.mu
// so no other transaction can flush or checkpoint an intermediate state.
func (t *Tx) Commit() error {
	return t.finish(false)
}

// commitImplicit commits an autocommit DML statement's private write set.
func (t *Tx) commitImplicit() error {
	return t.finish(true)
}

func (t *Tx) finish(implicit bool) error {
	t.mu.Lock()
	if t.done {
		t.mu.Unlock()
		return errors.New("transaction already finished")
	}
	t.done = true
	views := t.views
	t.views = nil
	t.mu.Unlock()
	defer t.db.active.remove(t.id)

	ts, err := t.db.commitViews(t.id, views, t.snapshotTS, implicit)
	if err == nil {
		t.commitTS = ts
	}
	return err
}

// abortTxnLocked emits the WAL records that close a failed transaction. d.mu
// must be held; no in-memory versions were installed for this transaction.
func (d *DB) abortTxnLocked(txID uint64) {
	d.discardIndexRoots()
	d.pendingVersionEntries = nil
	d.pendingVersionRoot = 0
	if _, err := d.wal.append(walTypeTxnAbort, txID, nil); err != nil {
		return
	}
	_, _ = d.wal.append(walTypeTxnEnd, txID, nil)
}

// commitViews is the single commit critical section. The write set is first
// persisted through a private overlay, then the WAL commit record is appended,
// and only then are row versions installed and the visibility watermark moved.
// d.mu remains held throughout, so a concurrent commit, checkpoint or Close
// can never observe or persist rows from an uncommitted transaction.
func (d *DB) commitViews(txID uint64, views map[string]*Table, snapshotTS uint64, implicit bool) (uint64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, wrapError(ErrorInvalid, ErrInvalid, "database is closed")
	}
	if d.readOnly {
		return 0, wrapError(ErrorReadOnly, ErrReadOnly, "database is read-only")
	}
	deltas, err := d.computeDeltasLocked(views, snapshotTS, true)
	if err != nil {
		return 0, err
	}
	// A statement can mark a row dirty without changing its values (e.g.
	// UPDATE setting the same value). Drop empty write sets so a no-op commit
	// does not rewrite the whole table.
	for name, ds := range deltas {
		if len(ds) == 0 {
			delete(deltas, name)
		}
	}
	ts := atomic.LoadUint64(&d.publishTS) + 1
	if len(deltas) == 0 {
		if implicit {
			if _, err := d.wal.append(walTypeTxnBegin, txID, nil); err != nil {
				return 0, err
			}
		}
		if _, err := d.wal.append(walTypeTxnCommit, txID, nil); err != nil {
			return 0, err
		}
		atomic.StoreUint64(&d.publishTS, ts)
		advanceCommitTS(d, ts)
		return ts, nil
	}

	// Materialize every superseded disk-backed version now, before persist
	// rewrites the underlying pages. Otherwise an older snapshot would see
	// the new value after commit.
	for name, ds := range deltas {
		if shared := d.tables[name]; shared != nil {
			store := shared.versionStore()
			for _, delta := range ds {
				store.materializeCurrent(delta.rowID)
			}
		}
	}

	overrides := make(map[string]*Table, len(deltas))
	fast := make(map[string]bool)
	for name, ds := range deltas {
		if len(ds) == 0 {
			continue
		}
		shared := d.tables[name]
		if shared == nil {
			continue
		}
		if d.canFastAppendLocked(name, ds) {
			fast[name] = true
			continue
		}
		if d.canFastMutateLocked(name, ds) {
			fast[name] = true
			continue
		}
		overrides[name] = applyDeltasToTable(shared, ds)
	}
	if implicit {
		if _, err := d.wal.append(walTypeTxnBegin, txID, nil); err != nil {
			return 0, err
		}
	}
	// Encode a full version-chain snapshot for the persistent log. The log
	// is rewritten inside persistPagesWith so its pages share this WAL txn
	// and the page chain stays bounded across commits.
	if d.persistVersions {
		d.pendingVersionEntries = d.snapshotVersionEntries(deltas, ts)
	}
	old := d.walTxn
	d.walTxn = txID
	// Fast table writes bypass the B+ tree rebuild. Invalidate affected roots
	// before state is written; queries fall back to the hash index cache until
	// the next checkpoint rebuild.
	oldRoots := make(map[string]uint64)
	d.skipIndexRebuild = false
	d.pendingIndexOps = nil
	d.incrementalIndexes = false
	fastIndexed := false
	for name := range fast {
		for _, idx := range d.indexes {
			if idx.Table == name {
				fastIndexed = true
				break
			}
		}
	}
	// Small write sets maintain the B+ trees incrementally; larger ones keep
	// the historical invalidate/rebuild behaviour (batch inserts would pay a
	// tree update per row).
	deltasOnIndexed := 0
	for name, ds := range deltas {
		for _, idx := range d.indexes {
			if idx.Table == name {
				deltasOnIndexed += len(ds)
				break
			}
		}
	}
	if deltasOnIndexed > 0 && deltasOnIndexed <= incrementalIndexMaxDeltas {
		if ops, ok := d.buildIndexDeltaOps(deltas); ok {
			d.pendingIndexOps = ops
			d.incrementalIndexes = true
			d.skipIndexRebuild = true
		}
	}
	if !d.incrementalIndexes && fastIndexed {
		// A fast table with an index cannot reuse the B+ tree root. Invalidate
		// every changed indexed table in this commit so no reader sees a stale
		// tree; queries use the in-memory hash cache until checkpoint rebuilds.
		for name := range deltas {
			for idxName, idx := range d.indexes {
				if idx.Table == name && idx.RootPage != 0 {
					oldRoots[idxName] = idx.RootPage
					idx.RootPage = 0
				}
			}
		}
		d.skipIndexRebuild = true
	}
	restoreRoots := func() {
		for name, root := range oldRoots {
			if idx := d.indexes[name]; idx != nil {
				idx.RootPage = root
			}
		}
	}
	for name := range fast {
		var overlay *Table
		var appendErr error
		if d.canFastAppendLocked(name, deltas[name]) {
			overlay, appendErr = d.fastAppendLocked(d.tables[name], deltas[name])
		} else {
			overlay, appendErr = d.fastMutateLocked(d.tables[name], deltas[name])
		}
		if appendErr != nil {
			if errors.Is(appendErr, errFastPathUnavailable) {
				overrides[name] = applyDeltasToTable(d.tables[name], deltas[name])
				delete(fast, name)
				continue
			}
			restoreRoots()
			d.skipIndexRebuild = false
			d.walTxn = old
			d.abortTxnLocked(txID)
			return 0, appendErr
		}
		overrides[name] = overlay
	}
	err = d.persistPagesWithOptions(overrides, fast, false)
	d.walTxn = old
	if err != nil {
		restoreRoots()
		d.skipIndexRebuild = false
		d.abortTxnLocked(txID)
		return 0, err
	}
	d.skipIndexRebuild = false
	if _, err := d.wal.append(walTypeTxnCommit, txID, nil); err != nil {
		d.abortTxnLocked(txID)
		return 0, err
	}
	if err := d.bumpContentVersion(); err != nil {
		return 0, err
	}

	d.installDeltasLocked(deltas, ts)
	// persistPagesWith resolved real page slots into the overlay. Installing
	// deltas appends placeholder RecordIDs, so restore the persisted layout.
	for name, overlay := range overrides {
		shared := d.tables[name]
		if shared == nil {
			continue
		}
		shared.mu.Lock()
		shared.RecordIDs = append([]RecordID(nil), overlay.RecordIDs...)
		shared.RootPage = overlay.RootPage
		shared.pageCacheCurrent = true
		// Re-sparsify the shared table. Committed values now live in version
		// chains and on disk; keeping the overlay's full row copies resident
		// would make memory grow with table size after the first write.
		shared.Rows = make([]Row, len(shared.Flags))
		shared.mu.Unlock()
		// The window may hold values decoded before this commit. Drop them so
		// the next rowAt sees the newly persisted pages.
		d.rows.dropTable(name)
	}
	// Sidecars are written after in-memory installation so they capture the
	// committed row identities and B+ tree roots.
	if d.pendingVersionRoot != 0 {
		d.versionLogRoot = d.pendingVersionRoot
	}
	d.pendingVersionEntries = nil
	d.pendingVersionRoot = 0
	if err := d.publishIndexRoots(); err != nil {
		return 0, err
	}
	for name, root := range oldRoots {
		if idx := d.indexes[name]; idx != nil {
			if t := d.tables[idx.Table]; t != nil {
				d.pagesOf(t).btreeReleaseTree(root)
				continue
			}
		}
		d.nemo.pf.btreeReleaseTree(root)
	}
	atomic.StoreUint64(&d.publishTS, ts)
	advanceCommitTS(d, ts)
	// Exclude the committing transaction: its snapshot ended at the commit
	// decision, so the rows it deleted can be reclaimed in this same commit.
	min := d.active.minimumExcept(ts, txID)
	for name := range deltas {
		d.tables[name].versionStore().gc(min)
	}
	return ts, nil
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
	defer t.db.active.remove(t.id)

	if _, err := t.db.wal.append(walTypeTxnAbort, t.id, nil); err != nil {
		return err
	}
	if _, err := t.db.wal.append(walTypeTxnEnd, t.id, nil); err != nil {
		return err
	}
	return nil
}

// publishViews installs a transaction's row deltas under DB.mu. Conflict
// checking and publication share one critical section, so two transactions
// writing different rows may commit in either order while two writers of the
// same row are serialized by the version chain.
//
// checkConflicts is false for the crash-recovery test hook, which publishes a
// view without a WAL commit record to simulate a process death.
// computeDeltasLocked derives and validates every table's write set. d.mu
// must be held by the caller.
func (d *DB) computeDeltasLocked(views map[string]*Table, snapshotTS uint64, checkConflicts bool) (map[string][]rowDelta, error) {
	deltas := make(map[string][]rowDelta, len(views))
	for name, v := range views {
		shared := d.tables[name]
		if shared == nil {
			continue
		}
		deltas[name] = diffRows(shared, v)
	}
	if checkConflicts && snapshotTS > 0 {
		for name, ds := range deltas {
			store := d.tables[name].versionStore()
			for _, delta := range ds {
				if store.changedAfter(delta.rowID, snapshotTS) {
					return nil, wrapError(ErrorConflict, ErrWriteConflict, "write conflict: row %d in table %q was modified by another transaction", delta.rowID, name)
				}
			}
		}
	}
	return deltas, nil
}

// advanceCommitTS marks a timestamp committed and moves the visibility
// watermark across the contiguous committed prefix. Commits that finish out
// of order cannot expose a still-open transaction's row versions.
func advanceCommitTS(d *DB, ts uint64) {
	d.visMu.Lock()
	d.completed[ts] = true
	for {
		next := atomic.LoadUint64(&d.commitTS) + 1
		if !d.completed[next] {
			break
		}
		delete(d.completed, next)
		atomic.StoreUint64(&d.commitTS, next)
	}
	d.visMu.Unlock()
}
