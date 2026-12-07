// SPDX-License-Identifier: MIT

package engine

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
	// Index roots are built from the full committed table. Keep indexed
	// tables on the existing path until index maintenance is incremental.
	for _, idx := range d.indexes {
		if idx.Table == name {
			return false
		}
	}
	return true
}

// fastAppendLocked appends insert deltas to shared's page chain. d.mu must be
// held by the caller; shared.mu is taken here. It returns a sparse overlay
// carrying the new row handles and page root for state serialization. The
// shared table is updated only after the WAL commit by installDeltasLocked.
func (d *DB) fastAppendLocked(shared *Table, ds []rowDelta) (*Table, error) {
	shared.mu.Lock()
	defer shared.mu.Unlock()

	layout := newTupleLayout(columnTypes(shared.Cols))
	chain, err := d.loadTableChainLocked(shared.RootPage)
	if err != nil {
		return nil, err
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
			cv, err := v.CastTo(shared.Cols[i].Type)
			if err != nil {
				return nil, err
			}
			normalized[i] = cv
		}
		b, err := serializeRecord(normalized, layout)
		if err != nil {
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

		id, p, err := d.pf.allocatePage()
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
			h.PayloadSize = uint32(pageSize - pageHeaderSize)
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
		h.PayloadSize = uint32(pageSize - pageHeaderSize)
		p.setHeader(h)
		if err := d.pf.writePageDirty(id, p); err != nil {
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
		RootPage:    root,
		AutoColIdx:  shared.AutoColIdx,
		AutoSeqName: shared.AutoSeqName,
	}, nil
}

func (d *DB) loadTableChainLocked(root uint64) ([]Page, error) {
	if root == 0 {
		return nil, nil
	}
	var ids []uint64
	for id := root; validPageID(id); {
		p, err := d.pf.readPage(id)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
		id = asTablePage(p).next()
	}
	chain := make([]Page, 0, len(ids))
	for _, id := range ids {
		p, err := d.pf.readPage(id)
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
		RootPage:    shared.RootPage,
		AutoColIdx:  shared.AutoColIdx,
		AutoSeqName: shared.AutoSeqName,
		dirty:       make(map[uint64]bool),
	}
	shared.mu.RUnlock()
	tx.views[shared.Name] = v
	return v
}
