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
type rowVersion struct {
	row   Row
	begin uint64
	end   uint64
}

// rowVersionStore holds the history of every logical row of one table.
type rowVersionStore struct {
	mu     sync.RWMutex
	nextID uint64
	chains map[uint64][]*rowVersion
}

func newRowVersionStore() *rowVersionStore {
	return &rowVersionStore{chains: make(map[uint64][]*rowVersion)}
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

// allocID hands out a process-unique logical row id.
func (s *rowVersionStore) allocID() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	return s.nextID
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
		return cloneRow(v.row), true
	}
	return nil, false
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
			out = append(out, struct {
				ID  uint64
				Row Row
			}{ID: id, Row: cloneRow(v.row)})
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
	return cloneRow(v.row), true
}

// write closes the current version at ts and installs a new value.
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

// gc drops versions no active snapshot can observe. The last version of a
// chain is kept so changedAfter can still detect later writes.
func (s *rowVersionStore) gc(minSnapshot uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, chain := range s.chains {
		if len(chain) < 2 {
			continue
		}
		kept := chain[:1]
		for _, v := range chain[1:] {
			if v.end == 0 || v.end > minSnapshot {
				kept = append(kept, v)
			}
		}
		if len(kept) == 0 {
			kept = chain[len(chain)-1:]
		}
		s.chains[id] = kept
	}
}

// rowIDs mirrors Table.Rows by logical row id. It is cloned into private
// transaction views so a row keeps its identity across UPDATE and DELETE.
func (t *Table) ensureRowIDs() {
	if len(t.RowIDs) != len(t.Rows) {
		t.RowIDs = make([]uint64, len(t.Rows))
	}
	store := t.versionStore()
	for i, id := range t.RowIDs {
		if id == 0 {
			id = store.allocID()
			t.RowIDs[i] = id
			store.seed(id, t.Rows[i])
		}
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
		if !rowEqual(shared.Rows[si], view.Rows[vi]) {
			out = append(out, rowDelta{rowID: id, row: cloneRow(view.Rows[vi]), op: 'u'})
		}
	}
	for id := range remaining {
		out = append(out, rowDelta{rowID: id, op: 'd'})
	}
	return out
}

// activeSnapshots tracks transaction snapshots for version garbage collection.
type activeSnapshots struct {
	mu    sync.Mutex
	txns  map[uint64]uint64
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
	a.mu.Lock()
	defer a.mu.Unlock()
	min := current
	for _, ts := range a.txns {
		if ts < min {
			min = ts
		}
	}
	return min
}

// commitTime is the monotonic publish clock. atomic ops keep it independent
// of DB.mu so readers can take a snapshot without blocking a writer.
func loadCommitTS(d *DB) uint64 {
	return atomic.LoadUint64(&d.commitTS)
}
