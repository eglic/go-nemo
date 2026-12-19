// SPDX-License-Identifier: MIT

package engine

import (
	"errors"
	"fmt"
)

// Incremental append path. It is the first half of the write-path work: an
// insert-only commit appends rows to the existing table page chain instead of
// rebuilding every page. Updates, deletes, indexed tables and checkpoints keep
// using the full persist path until the lazy overlay lands.

func (d *DB) canFastAppendLocked(name string, ds []rowDelta) bool {
	if len(ds) == 0 {
		return false
	}
	for _, delta := range ds {
		if delta.op != 'i' {
			return false
		}
	}
	return true
}

// fastAppendLocked appends insert deltas to shared's page chain. d.mu must be
// held by the caller; shared.mu is taken here. It returns a sparse overlay
// carrying the new row handles and page root for state serialization. The
// shared table is updated only after the WAL commit by installDeltasLocked.
var errFastPathUnavailable = errors.New("fast path unavailable")

func liveRecordCount(chain []Page) int {
	n := 0
	for _, p := range chain {
		n += int(asTablePage(p).live())
	}
	return n
}

func (d *DB) fastAppendLocked(shared *Table, ds []rowDelta) (*Table, error) {
	shared.mu.Lock()
	defer shared.mu.Unlock()
	pf := d.pagesOf(shared)

	layout := newTupleLayout(columnTypes(shared.Cols))
	chain, err := loadTableChainLocked(pf, shared.RootPage)
	if err != nil {
		return nil, err
	}
	if liveRecordCount(chain) != len(shared.RecordIDs) {
		return nil, errFastPathUnavailable
	}
	modified := make(map[uint64]Page)
	recordIDs := append([]RecordID(nil), shared.RecordIDs...)
	flags := append([]uint8(nil), shared.Flags...)
	rowIDs := append([]uint64(nil), shared.RowIDs...)
	last := Page(nil)
	if len(chain) > 0 {
		last = chain[len(chain)-1]
	}

	for _, delta := range ds {
		normalized := make([]Value, len(delta.row))
		for i, v := range delta.row {
			cv, err := d.castValueInLocation(v, shared.Cols[i].Type)
			if err != nil {
				return nil, err
			}
			normalized[i] = cv
		}
		b, err := serializeRecordWithID(normalized, layout, delta.rowID)
		if err != nil {
			return nil, err
		}
		if err := checkRecordSize(pf.pageSize, b); err != nil {
			return nil, err
		}
		placed := false
		for _, p := range chain {
			id, err := asTablePage(p).insert(b)
			if err == nil {
				recordIDs = append(recordIDs, id)
				modified[p.header().PageID] = p
				placed = true
				break
			}
		}
		if placed {
			flags = append(flags, flagCommitted)
			rowIDs = append(rowIDs, delta.rowID)
			continue
		}

		id, p, err := pf.allocatePage()
		if err != nil {
			return nil, err
		}
		tp := asTablePage(p)
		h := p.header()
		h.PageType = PageTable
		p.setHeader(h)
		tp.init()
		if last != nil {
			asTablePage(last).setNext(id)
			h = last.header()
			h.PayloadSize = uint32(pf.pageSize - pageHeaderSize)
			last.setHeader(h)
			modified[last.header().PageID] = last
			tp.setPrev(last.header().PageID)
		}
		rid, err := tp.insert(b)
		if err != nil {
			return nil, err
		}
		chain = append(chain, p)
		last = p
		modified[id] = p
		recordIDs = append(recordIDs, rid)
		flags = append(flags, flagCommitted)
		rowIDs = append(rowIDs, delta.rowID)
	}

	for id, p := range modified {
		h := p.header()
		h.PayloadSize = uint32(pf.pageSize - pageHeaderSize)
		p.setHeader(h)
		if err := pf.writePageDirty(id, p); err != nil {
			return nil, err
		}
	}

	root := shared.RootPage
	if len(chain) > 0 {
		root = chain[0].header().PageID
	}
	return &Table{
		Name:        shared.Name,
		Cols:        append([]Column(nil), shared.Cols...),
		Rows:        make([]Row, len(flags)),
		Flags:       flags,
		RowIDs:      rowIDs,
		RecordIDs:   recordIDs,
		mvcc:        shared.mvcc,
		pf:          shared.pf,
		SpaceID:     shared.SpaceID,
		RootPage:    root,
		AutoColIdx:  shared.AutoColIdx,
		AutoSeqName: shared.AutoSeqName,
	}, nil
}

func loadTableChainLocked(pf *PagedFile, root uint64) ([]Page, error) {
	if root == 0 {
		return nil, nil
	}
	var ids []uint64
	for id := root; validPageID(id); {
		p, err := pf.readPage(id)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
		id = asTablePage(p).next()
	}
	chain := make([]Page, 0, len(ids))
	for _, id := range ids {
		p, err := pf.readPage(id)
		if err != nil {
			return nil, err
		}
		chain = append(chain, p)
	}
	return chain, nil
}

// canSparseInsert reports whether an autocommit INSERT can use a view that
// contains only the new rows. Tables with uniqueness constraints, indexes,
// CHECK/FK constraints or ON CONFLICT need an existing-row scan and keep the
// full snapshot path.
func (d *DB) canSparseInsert(s *xinsert) bool {
	if s.Select != nil || s.Conflict != "" || len(s.ConflictCols) > 0 {
		return false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, idx := range d.indexes {
		if idx.Table == s.Table {
			return false
		}
	}
	if len(d.constraints[s.Table]) > 0 {
		return false
	}
	t := d.tables[s.Table]
	if t == nil {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if len(t.UniqueGroups) > 0 || len(t.PrimaryKey) > 0 {
		return false
	}
	for _, c := range t.Cols {
		if c.PrimaryKey || c.Unique {
			return false
		}
	}
	return true
}

func (d *DB) sparseInsertView(tx *Tx, shared *Table) *Table {
	shared.mu.RLock()
	v := &Table{
		Name:        shared.Name,
		Cols:        append([]Column(nil), shared.Cols...),
		mvcc:        shared.mvcc,
		pf:          shared.pf,
		SpaceID:     shared.SpaceID,
		RootPage:    shared.RootPage,
		AutoColIdx:  shared.AutoColIdx,
		AutoSeqName: shared.AutoSeqName,
		dirty:       make(map[uint64]bool),
	}
	shared.mu.RUnlock()
	tx.views[shared.Name] = v
	return v
}

// canSparseMutate is the update/delete analogue of canSparseInsert. It keeps
// tables with indexes or column constraints on the full snapshot path, where
// unique validation and constraint diagnostics already have all rows.
func (d *DB) canSparseMutate(name string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, idx := range d.indexes {
		if idx.Table == name {
			return false
		}
	}
	if len(d.constraints[name]) > 0 {
		return false
	}
	t := d.tables[name]
	if t == nil {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if len(t.UniqueGroups) > 0 || len(t.PrimaryKey) > 0 {
		return false
	}
	for _, c := range t.Cols {
		if c.PrimaryKey || c.Unique {
			return false
		}
	}
	return true
}

// sparseMutableView copies row handles and flags, but not row values. Reads
// fall back to base.rowAt through the bounded row window.
func (d *DB) sparseMutableView(tx *Tx, shared *Table) *Table {
	shared.mu.RLock()
	v := &Table{
		Name:        shared.Name,
		Cols:        append([]Column(nil), shared.Cols...),
		Rows:        make([]Row, len(shared.Flags)),
		Flags:       append([]uint8(nil), shared.Flags...),
		RecordIDs:   append([]RecordID(nil), shared.RecordIDs...),
		RowIDs:      append([]uint64(nil), shared.RowIDs...),
		base:        shared,
		snapshotTS:  tx.snapshotTS,
		mvcc:        shared.mvcc,
		pf:          shared.pf,
		SpaceID:     shared.SpaceID,
		RootPage:    shared.RootPage,
		AutoColIdx:  shared.AutoColIdx,
		AutoSeqName: shared.AutoSeqName,
		dirty:       make(map[uint64]bool),
	}
	shared.mu.RUnlock()
	tx.views[shared.Name] = v
	return v
}

// canFastMutateLocked extends the incremental path to update/delete deltas on
// tables without indexes. Indexed tables still rebuild their B+ tree from the
// full table, so they stay on the full path until index maintenance is delta
// aware.
func (d *DB) canFastMutateLocked(name string, ds []rowDelta) bool {
	if len(ds) == 0 {
		return false
	}
	for _, delta := range ds {
		switch delta.op {
		case 'i', 'u', 'd':
		default:
			return false
		}
	}
	return true
}

// fastMutateLocked applies insert/update/delete deltas to the existing page
// chain in place. Existing record slots are never compacted or renumbered, so
// snapshots that still reference old RecordIDs remain valid.
func (d *DB) fastMutateLocked(shared *Table, ds []rowDelta) (*Table, error) {
	shared.mu.Lock()
	defer shared.mu.Unlock()
	pf := d.pagesOf(shared)
	layout := newTupleLayout(columnTypes(shared.Cols))
	chain, err := loadTableChainLocked(pf, shared.RootPage)
	if err != nil {
		return nil, err
	}
	if liveRecordCount(chain) != len(shared.RecordIDs) {
		return nil, errFastPathUnavailable
	}
	recordIDs := append([]RecordID(nil), shared.RecordIDs...)
	flags := append([]uint8(nil), shared.Flags...)
	rowIDs := append([]uint64(nil), shared.RowIDs...)
	indexByID := make(map[uint64]int, len(rowIDs))
	for i, id := range rowIDs {
		if id != 0 {
			indexByID[id] = i
		}
	}
	modified := make(map[uint64]Page)
	last := Page(nil)
	if len(chain) > 0 {
		last = chain[len(chain)-1]
	}

	appendRow := func(row Row, rowID uint64) (RecordID, error) {
		normalized := make([]Value, len(row))
		for i, v := range row {
			cv, err := d.castValueInLocation(v, shared.Cols[i].Type)
			if err != nil {
				return RecordID{}, err
			}
			normalized[i] = cv
		}
		b, err := serializeRecordWithID(normalized, layout, rowID)
		if err != nil {
			return RecordID{}, err
		}
		if err := checkRecordSize(pf.pageSize, b); err != nil {
			return RecordID{}, err
		}
		for _, p := range chain {
			id, err := asTablePage(p).insert(b)
			if err == nil {
				modified[p.header().PageID] = p
				return id, nil
			}
		}
		id, p, err := pf.allocatePage()
		if err != nil {
			return RecordID{}, err
		}
		tp := asTablePage(p)
		h := p.header()
		h.PageType = PageTable
		p.setHeader(h)
		tp.init()
		if last != nil {
			asTablePage(last).setNext(id)
			modified[last.header().PageID] = last
			tp.setPrev(last.header().PageID)
		}
		rid, err := tp.insert(b)
		if err != nil {
			return RecordID{}, err
		}
		chain = append(chain, p)
		last = p
		modified[id] = p
		return rid, nil
	}
	eraseRow := func(id RecordID) error {
		var p Page
		for _, candidate := range chain {
			if candidate.header().PageID == id.Page {
				p = candidate
				break
			}
		}
		if p == nil {
			var err error
			p, err = pf.readPage(id.Page)
			if err != nil {
				return err
			}
		}
		if err := asTablePage(p).erase(id); err != nil {
			return err
		}
		modified[id.Page] = p
		return nil
	}

	for _, delta := range ds {
		switch delta.op {
		case 'i':
			rid, err := appendRow(delta.row, delta.rowID)
			if err != nil {
				return nil, err
			}
			recordIDs = append(recordIDs, rid)
			flags = append(flags, flagCommitted)
			rowIDs = append(rowIDs, delta.rowID)
			indexByID[delta.rowID] = len(rowIDs) - 1
		case 'u':
			idx, ok := indexByID[delta.rowID]
			if !ok {
				return nil, fmt.Errorf("update row %d not found in table", delta.rowID)
			}
			rid, err := appendRow(delta.row, delta.rowID)
			if err != nil {
				return nil, err
			}
			if err := eraseRow(recordIDs[idx]); err != nil {
				return nil, err
			}
			recordIDs[idx] = rid
			flags[idx] = flagCommitted
		case 'd':
			idx, ok := indexByID[delta.rowID]
			if !ok {
				return nil, fmt.Errorf("delete row %d not found in table", delta.rowID)
			}
			if err := eraseRow(recordIDs[idx]); err != nil {
				return nil, err
			}
			recordIDs = append(recordIDs[:idx], recordIDs[idx+1:]...)
			flags = append(flags[:idx], flags[idx+1:]...)
			rowIDs = append(rowIDs[:idx], rowIDs[idx+1:]...)
			indexByID = make(map[uint64]int, len(rowIDs))
			for i, id := range rowIDs {
				if id != 0 {
					indexByID[id] = i
				}
			}
		}
	}
	for id, p := range modified {
		h := p.header()
		h.PayloadSize = uint32(pf.pageSize - pageHeaderSize)
		p.setHeader(h)
		if err := pf.writePageDirty(id, p); err != nil {
			return nil, err
		}
	}
	root := shared.RootPage
	if len(chain) > 0 {
		root = chain[0].header().PageID
	}
	return &Table{
		Name:        shared.Name,
		Cols:        append([]Column(nil), shared.Cols...),
		Rows:        make([]Row, len(flags)),
		Flags:       flags,
		RowIDs:      rowIDs,
		RecordIDs:   recordIDs,
		mvcc:        shared.mvcc,
		pf:          shared.pf,
		SpaceID:     shared.SpaceID,
		RootPage:    root,
		AutoColIdx:  shared.AutoColIdx,
		AutoSeqName: shared.AutoSeqName,
	}, nil
}

// sparseMutationViewFor creates the implicit transaction and sparse view used
// by unindexed autocommit UPDATE/DELETE and their RETURNING variants.
func (d *DB) sparseMutationViewFor(table string, tx **Tx) (*Table, error) {
	shared, err := d.table(table)
	if err != nil {
		return nil, err
	}
	id := d.allocTxID()
	ts := loadCommitTS(d)
	d.active.add(id, ts)
	*tx = newTx(d, id, true, ts)
	return d.sparseMutableView(*tx, shared), nil
}

// loadTableHandles scans a table page chain and rebuilds RecordID/RowID in
// slot order. Records are the source of truth for logical row identity; state
// only carries the root page.
func (d *DB) loadTableHandles(t *Table) error {
	if t.RootPage == 0 {
		return nil
	}
	pf := d.pagesOf(t)
	var ids []RecordID
	var rowIDs []uint64
	for pageID := t.RootPage; validPageID(pageID); {
		p, err := pf.readPage(pageID)
		if err != nil {
			return err
		}
		tp := asTablePage(p)
		for slot := uint32(0); slot < tp.slotCount(); slot++ {
			base := tp.slotBase(slot)
			if getU16(tp, base+8)&slotFlagLive == 0 {
				continue
			}
			rid := RecordID{Page: pageID, Slot: slot}
			b, err := tp.get(rid)
			if err != nil {
				return err
			}
			rowID := getU64(b, 8)
			if rowID == 0 {
				return fmt.Errorf("record %d:%d has no logical row id", pageID, slot)
			}
			ids = append(ids, rid)
			rowIDs = append(rowIDs, rowID)
		}
		pageID = tp.next()
	}
	t.RecordIDs = ids
	t.RowIDs = rowIDs
	return nil
}
