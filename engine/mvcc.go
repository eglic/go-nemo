// SPDX-License-Identifier: MIT

package engine

// Row-level MVCC. Versions live in memory only: the on-disk record header
// keeps its C++-compatible 40-byte layout, and restart starts a new epoch in
// which every surviving row has one initial version. This is sufficient
// because no transaction can survive a process restart.

import (
	"sort"
	"sync"
	"sync/atomic"
)

// rowVersion is one committed version of a logical row.
// begin is the commit timestamp that created the version (0 = initial state).
// end is the commit timestamp that superseded or deleted it (0 = current).
// A nil row marks a disk-backed current version: its value is the row's live
// disk record, resolved on demand through the store's loader. Only unmodified
// current versions can be disk-backed; write() materializes one before it is
// closed so older snapshots keep the correct value.
type rowVersion struct {
	row   Row
	begin uint64
	end   uint64
}

func (v *rowVersion) materialize(loader func(uint64) (Row, error), id uint64) error {
	if v.row != nil {
		return nil
	}
	row, err := loader(id)
	if err != nil {
		return err
	}
	v.row = row
	return nil
}

// rowVersionStore holds the history of every logical row of one table.
type rowVersionStore struct {
	mu     sync.RWMutex
	nextID uint64
	chains map[uint64][]*rowVersion
	// loader resolves a disk-backed current version by logical row id. It is
	// bound by the shared table; private views share the store and therefore
	// share the loader.
	loader func(uint64) (Row, error)
}

func newRowVersionStore() *rowVersionStore {
	return &rowVersionStore{chains: make(map[uint64][]*rowVersion)}
}

func (s *rowVersionStore) bindLoader(loader func(uint64) (Row, error)) {
	s.mu.Lock()
	s.loader = loader
	s.mu.Unlock()
}

// seed creates the initial version of a row loaded from disk.
func (s *rowVersionStore) seed(id uint64, row Row) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chains[id] = []*rowVersion{{row: cloneRow(row), begin: 0, end: 0}}
	if id > s.nextID {
		s.nextID = id
	}
}

// seedDisk creates a disk-backed initial version. The row value stays on its
// disk page until read or updated, so opening a large table loads no rows.
func (s *rowVersionStore) seedDisk(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chains[id] = []*rowVersion{{row: nil, begin: 0, end: 0}}
	if id > s.nextID {
		s.nextID = id
	}
}

// reset drops every version. It is used by TRUNCATE, which requires that no
// transaction snapshot can still observe the old rows.
func (s *rowVersionStore) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chains = make(map[uint64][]*rowVersion)
	s.nextID = 0
}

// allocID hands out a process-unique logical row id.
func (s *rowVersionStore) allocID() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	return s.nextID
}

// resolveRow returns a usable copy of a version's value, loading a disk-backed
// version through the store's loader on first use. The caller holds s.mu.
func (s *rowVersionStore) resolveRow(v *rowVersion, id uint64) (Row, bool) {
	if v.row != nil {
		return cloneRow(v.row), true
	}
	if s.loader == nil {
		return nil, false
	}
	row, err := s.loader(id)
	if err != nil {
		return nil, false
	}
	return row, true
}

// visible returns the version of row id visible to a snapshot taken at ts.
func (s *rowVersionStore) visible(id uint64, ts uint64) (Row, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	chain := s.chains[id]
	for i := len(chain) - 1; i >= 0; i-- {
		v := chain[i]
		if v.begin > ts {
			continue
		}
		if v.end != 0 && v.end <= ts {
			return nil, false
		}
		return s.resolveRow(v, id)
	}
	return nil, false
}

// visibleIDs returns the logical row ids visible at ts without materializing
// values. Used to build lazy transaction snapshots.
func (s *rowVersionStore) visibleIDs(ts uint64) []uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]uint64, 0, len(s.chains))
	for id, chain := range s.chains {
		for i := len(chain) - 1; i >= 0; i-- {
			v := chain[i]
			if v.begin > ts {
				continue
			}
			if v.end != 0 && v.end <= ts {
				break
			}
			ids = append(ids, id)
			break
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// visibleRows returns every logical row visible at ts, sorted by row id.
// It includes rows that have since been deleted from the shared table, which
// a snapshot taken before the delete must still observe.
func (s *rowVersionStore) visibleRows(ts uint64) []struct {
	ID  uint64
	Row Row
} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]uint64, 0, len(s.chains))
	for id := range s.chains {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]struct {
		ID  uint64
		Row Row
	}, 0, len(ids))
	for _, id := range ids {
		chain := s.chains[id]
		for i := len(chain) - 1; i >= 0; i-- {
			v := chain[i]
			if v.begin > ts {
				continue
			}
			if v.end != 0 && v.end <= ts {
				break
			}
			row, ok := s.resolveRow(v, id)
			if !ok {
				break
			}
			out = append(out, struct {
				ID  uint64
				Row Row
			}{ID: id, Row: row})
			break
		}
	}
	return out
}

// latest returns the current (uncommitted-snapshot-independent) value.
func (s *rowVersionStore) latest(id uint64) (Row, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	chain := s.chains[id]
	if len(chain) == 0 {
		return nil, false
	}
	v := chain[len(chain)-1]
	if v.end != 0 {
		return nil, false
	}
	return s.resolveRow(v, id)
}

// materializeCurrent loads a disk-backed current version into memory. It must
// run before persist rewrites the row's disk page, so old snapshots keep the
// superseded value after commit.
func (s *rowVersionStore) materializeCurrent(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chain := s.chains[id]
	if len(chain) == 0 {
		return
	}
	last := chain[len(chain)-1]
	if last.end == 0 && last.row == nil && s.loader != nil {
		if row, err := s.loader(id); err == nil {
			last.row = row
		}
	}
}

// write closes the current version at ts and installs a new value. The
// superseded value is materialized by materializeCurrent before the commit
// persists new pages; see commitViews for the ordering.
func (s *rowVersionStore) write(id uint64, row Row, ts uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chain := s.chains[id]
	if len(chain) > 0 {
		last := chain[len(chain)-1]
		if last.end == 0 {
			last.end = ts
		}
	}
	s.chains[id] = append(chain, &rowVersion{row: cloneRow(row), begin: ts, end: 0})
}

// erase closes the current version at ts without installing a successor.
func (s *rowVersionStore) erase(id uint64, ts uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chain := s.chains[id]
	if len(chain) > 0 {
		last := chain[len(chain)-1]
		if last.end == 0 {
			last.end = ts
		}
	}
}

// changedAfter reports whether the row was written by a commit newer than ts.
func (s *rowVersionStore) changedAfter(id uint64, ts uint64) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	chain := s.chains[id]
	for _, v := range chain {
		if v.begin > ts || (v.end != 0 && v.end > ts) {
			return true
		}
	}
	return false
}

// gc drops versions no active snapshot can observe. A version whose end is
// at or before the oldest active snapshot cannot be seen by any transaction,
// so it is removed. When every version of a chain has ended, the whole chain
// is deleted: the row is gone and its old identity can never be written again.
func (s *rowVersionStore) gc(minSnapshot uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, chain := range s.chains {
		kept := make([]*rowVersion, 0, len(chain))
		for _, v := range chain {
			if v.end == 0 || v.end > minSnapshot {
				kept = append(kept, v)
			}
		}
		if len(kept) == 0 {
			delete(s.chains, id)
			continue
		}
		s.chains[id] = kept
	}
}

// countChains reports the number of live version chains. It is used by GC
// regression tests to verify deleted rows are actually reclaimed.
func (s *rowVersionStore) countChains() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.chains)
}

// rowIDs mirrors Table.Rows by logical row id. It is cloned into private
// transaction views so a row keeps its identity across UPDATE and DELETE.
func (t *Table) ensureRowIDs() {
	if len(t.RowIDs) != len(t.Rows) {
		t.RowIDs = make([]uint64, len(t.Rows))
	}
	store := t.versionStore()
	for _, id := range t.RowIDs {
		if id > store.nextID {
			store.nextID = id
		}
	}
	for i, id := range t.RowIDs {
		if id == 0 {
			id = store.allocID()
			t.RowIDs[i] = id
			store.seed(id, t.Rows[i])
		}
	}
}

// ensureRowIDsDisk assigns logical ids using the physical handle array and
// seeds one disk-backed version per row. Unlike ensureRowIDs it never reads or
// clones row values, so Open stays O(handles) rather than O(rows).
func (t *Table) ensureRowIDsDisk() {
	if len(t.RowIDs) != len(t.RecordIDs) {
		t.RowIDs = make([]uint64, len(t.RecordIDs))
	}
	store := t.versionStore()
	for _, id := range t.RowIDs {
		if id > store.nextID {
			store.nextID = id
		}
	}
	for i, id := range t.RowIDs {
		if id == 0 {
			id = store.allocID()
			t.RowIDs[i] = id
		}
		store.seedDisk(id)
	}
}

// versionStore returns the table's version chain store, creating it lazily.
func (t *Table) versionStore() *rowVersionStore {
	if t.mvcc == nil {
		t.mvcc = newRowVersionStore()
	}
	return t.mvcc
}

// rowIDAt returns the logical id of table row i.
func (t *Table) rowIDAt(i int) uint64 {
	if i < 0 || i >= len(t.RowIDs) {
		return 0
	}
	return t.RowIDs[i]
}

// markDirty records a row changed by this view. Callers hold the view lock.
func (t *Table) markDirty(id uint64) {
	if id == 0 {
		return
	}
	if t.dirty == nil {
		t.dirty = make(map[uint64]bool)
	}
	t.dirty[id] = true
}

// lazySnapshotView captures visible row ids at ts but defers row values until
// rowAt is called. It is the transaction-private snapshot used by DML and
// explicit reads.
func lazySnapshotView(shared *Table, ts uint64) *Table {
	shared.mu.RLock()
	store := shared.versionStore()
	ids := store.visibleIDs(ts)
	v := &Table{
		Name:        shared.Name,
		Cols:        append([]Column(nil), shared.Cols...),
		Rows:        make([]Row, len(ids)),
		Flags:       make([]uint8, len(ids)),
		RowIDs:      ids,
		base:        shared,
		snapshotTS:  ts,
		mvcc:        store,
		RootPage:    shared.RootPage,
		AutoColIdx:  shared.AutoColIdx,
		AutoSeqName: shared.AutoSeqName,
	}
	for i := range v.Flags {
		v.Flags[i] = flagCommitted
	}
	shared.mu.RUnlock()
	return v
}

// snapshotTable materializes the rows of t visible at commit timestamp ts.
// The returned table is detached from shared state; its index cache is built
// on demand against exactly these rows.
func snapshotTable(t *Table, ts uint64) *Table {
	t.mu.RLock()
	defer t.mu.RUnlock()
	// Initialize the store before copying the pointer: a freshly created
	// table has no versions yet, and both the snapshot and its private views
	// must share the same row-id allocator.
	store := t.versionStore()
	out := &Table{
		Name:        t.Name,
		Cols:        append([]Column(nil), t.Cols...),
		RootPage:    t.RootPage,
		AutoColIdx:  t.AutoColIdx,
		AutoSeqName: t.AutoSeqName,
		mvcc:        store,
	}
	for _, item := range store.visibleRows(ts) {
		out.Rows = append(out.Rows, item.Row)
		out.Flags = append(out.Flags, flagCommitted)
		out.RowIDs = append(out.RowIDs, item.ID)
	}
	return out
}

// rowEqual compares two row values using SQL value equality.
func rowEqual(a, b Row) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].IsNull() || !b[i].IsNull() {
			if a[i].IsNull() || b[i].IsNull() || !equalValues(a[i], b[i]) {
				return false
			}
		}
	}
	return true
}

// rowDelta describes one logical row changed by a transaction.
type rowDelta struct {
	rowID uint64
	row   Row
	op    byte // 'i' insert, 'u' update, 'd' delete
}

// diffRows derives the write set from the rows the DML layer explicitly
// marked dirty. Comparing every row of a snapshot view against shared state
// would treat another transaction's commit as this transaction's write and
// silently revert it, so the explicit mark is essential.
func diffRows(shared, view *Table) []rowDelta {
	view.mu.RLock()
	defer view.mu.RUnlock()
	shared.mu.RLock()
	defer shared.mu.RUnlock()

	sharedPos := make(map[uint64]int, len(shared.RowIDs))
	for i, id := range shared.RowIDs {
		if id != 0 {
			sharedPos[id] = i
		}
	}
	// Preserve view row order so multi-row INSERT ... RETURNING maps its row
	// indices onto the published rows in the original statement order.
	remaining := copyDirty(view.dirty)
	out := make([]rowDelta, 0, len(view.dirty))
	for vi, id := range view.RowIDs {
		if id == 0 || !view.dirty[id] {
			continue
		}
		delete(remaining, id)
		si, inShared := sharedPos[id]
		if view.Flags[vi]&flagDeleted != 0 {
			out = append(out, rowDelta{rowID: id, op: 'd'})
			continue
		}
		if !inShared || si < 0 {
			out = append(out, rowDelta{rowID: id, row: cloneRow(view.Rows[vi]), op: 'i'})
			continue
		}
		// A shared table may be sparse; resolve the committed value through
		// the row window before comparing it with the private view.
		committed, err := shared.rowAt(si)
		if err != nil || !rowEqual(committed, view.Rows[vi]) {
			out = append(out, rowDelta{rowID: id, row: cloneRow(view.Rows[vi]), op: 'u'})
		}
	}
	for id := range remaining {
		out = append(out, rowDelta{rowID: id, op: 'd'})
	}
	return out
}

// applyRowDeltas mutates t according to an ordered row delta list. The table
// must be a private copy or a shared table whose lock is already held.
func applyRowDeltas(t *Table, deltas []rowDelta) {
	for _, delta := range deltas {
		switch delta.op {
		case 'i':
			t.Rows = append(t.Rows, cloneRow(delta.row))
			t.Flags = append(t.Flags, flagCommitted)
			t.RowIDs = append(t.RowIDs, delta.rowID)
			t.RecordIDs = append(t.RecordIDs, RecordID{})
		case 'u':
			for i, id := range t.RowIDs {
				if id == delta.rowID {
					t.Rows[i] = cloneRow(delta.row)
					break
				}
			}
		case 'd':
			for i, id := range t.RowIDs {
				if id == delta.rowID {
					t.Rows = append(t.Rows[:i], t.Rows[i+1:]...)
					t.Flags = append(t.Flags[:i], t.Flags[i+1:]...)
					t.RowIDs = append(t.RowIDs[:i], t.RowIDs[i+1:]...)
					t.RecordIDs = append(t.RecordIDs[:i], t.RecordIDs[i+1:]...)
					break
				}
			}
		}
	}
}

// applyDeltasToTable returns a detached copy of base with deltas applied. It
// is used as the persistence overlay while a commit is still uncommitted, so
// shared tables never contain rows that are not yet visible to readers.
func applyDeltasToTable(base *Table, deltas []rowDelta) *Table {
	base.mu.RLock()
	out := &Table{
		Name:        base.Name,
		Cols:        append([]Column(nil), base.Cols...),
		RootPage:    base.RootPage,
		AutoColIdx:  base.AutoColIdx,
		AutoSeqName: base.AutoSeqName,
		mvcc:        base.mvcc,
		db:          base.db,
		Flags:       append([]uint8(nil), base.Flags...),
		RowIDs:      append([]uint64(nil), base.RowIDs...),
		RecordIDs:   append([]RecordID(nil), base.RecordIDs...),
	}
	// A shared table keeps a sparse Rows slice; resolve each value through
	// the row window so the persistence overlay always holds real rows.
	rows := make([]Row, len(out.Flags))
	for i := range out.Flags {
		row, err := base.rowAt(i)
		if err == nil {
			rows[i] = row
		}
	}
	out.Rows = rows
	base.mu.RUnlock()
	applyRowDeltas(out, deltas)
	return out
}

// installDeltasLocked applies already-committed deltas to shared tables and
// their version chains. d.mu must be held, and the timestamp must already be
// durable in the WAL.
func (d *DB) installDeltasLocked(deltas map[string][]rowDelta, ts uint64) {
	for name, ds := range deltas {
		if len(ds) == 0 {
			continue
		}
		shared := d.tables[name]
		if shared == nil {
			continue
		}
		store := shared.versionStore()
		shared.mu.Lock()
		applyRowDeltas(shared, ds)
		for _, delta := range ds {
			switch delta.op {
			case 'i', 'u':
				store.write(delta.rowID, delta.row, ts)
			case 'd':
				store.erase(delta.rowID, ts)
			}
		}
		shared.indexCache = nil
		shared.mu.Unlock()
	}
}

// activeSnapshots tracks transaction snapshots for version garbage collection.
type activeSnapshots struct {
	mu   sync.Mutex
	txns map[uint64]uint64
}

func newActiveSnapshots() *activeSnapshots {
	return &activeSnapshots{txns: make(map[uint64]uint64)}
}

func (a *activeSnapshots) add(txID, ts uint64) {
	a.mu.Lock()
	a.txns[txID] = ts
	a.mu.Unlock()
}

func (a *activeSnapshots) remove(txID uint64) {
	a.mu.Lock()
	delete(a.txns, txID)
	a.mu.Unlock()
}

func (a *activeSnapshots) minimum(current uint64) uint64 {
	return a.minimumExcept(current, 0)
}

// minimumExcept computes the oldest snapshot while ignoring one transaction.
// A committing transaction passes its own id: its snapshot is no longer a
// reader once the commit decision is made, so holding the watermark back for
// it would keep every row it deleted alive until the next commit.
func (a *activeSnapshots) minimumExcept(current, except uint64) uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	min := current
	for id, ts := range a.txns {
		if id == except {
			continue
		}
		if ts < min {
			min = ts
		}
	}
	return min
}

func (a *activeSnapshots) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.txns)
}

// commitTime is the monotonic publish clock. atomic ops keep it independent
// of DB.mu so readers can take a snapshot without blocking a writer.
func loadCommitTS(d *DB) uint64 {
	return atomic.LoadUint64(&d.commitTS)
}
