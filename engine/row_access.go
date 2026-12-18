// SPDX-License-Identifier: MIT

package engine

// Row access for the coarse-grained storage model. Shared tables keep a
// sparse Rows slice (one nil slot per logical row) plus stable RecordID
// handles; rowAt decodes a row from its disk page on a window miss. Private
// transaction views keep fully materialized Rows and never reach the window.

import "fmt"

// loadRowAt decodes row i of t from the disk record named by its RecordID.
func (d *DB) loadRowAt(t *Table, i int) (Row, error) {
	if i < 0 || i >= len(t.RecordIDs) {
		return nil, fmt.Errorf("row index %d out of range", i)
	}
	rid := t.RecordIDs[i]
	if !rid.valid() {
		return nil, fmt.Errorf("row %d has no disk handle", i)
	}
	p, err := d.pagesOf(t).readPageReadOnly(rid.Page)
	if err != nil {
		return nil, err
	}
	if p.header().PageType != PageTable {
		return nil, fmt.Errorf("record %d:%d refers to a non-table page", rid.Page, rid.Slot)
	}
	b, err := TablePage(p).get(rid)
	if err != nil {
		return nil, err
	}
	layout := newTupleLayout(columnTypes(t.Cols))
	return deserializeRecord(b, layout, t.Cols, d.enums)
}

// rowAt returns row i of t. Rows already materialized (private views, or rows
// previously loaded by a DML write) return directly; shared-table rows resolve
// through the bounded window and are decoded from disk on a miss.
func (t *Table) rowAt(i int) (Row, error) {
	if i < 0 || i >= len(t.Flags) {
		return nil, fmt.Errorf("row index %d out of range", i)
	}
	if i < len(t.Rows) && t.Rows[i] != nil {
		return t.Rows[i], nil
	}
	if t.base != nil {
		id := t.RowIDs[i]
		if row, ok := t.base.versionStore().visible(id, t.snapshotTS); ok {
			return row, nil
		}
		return nil, fmt.Errorf("row %d/%d is not visible at snapshot %d", i, id, t.snapshotTS)
	}
	if t.db == nil {
		return nil, fmt.Errorf("row %d is not resident and table has no disk handle", i)
	}
	key := rowKey{table: t.Name, index: i}
	if row, ok := t.db.rows.get(key); ok {
		return row, nil
	}
	row, err := t.db.loadRowAt(t, i)
	if err != nil {
		return nil, err
	}
	t.db.rows.recordLoad()
	t.db.rows.put(key, row)
	return row, nil
}

// bindTableLoader wires a shared table's row-id allocator and disk loader.
// Called on Open for loaded tables and on CREATE TABLE for new ones.
func (d *DB) bindTableLoader(t *Table) {
	t.db = d
	shared := t
	t.versionStore().bindLoader(func(id uint64) (Row, error) {
		for i, rid := range shared.RowIDs {
			if rid == id {
				return shared.rowAt(i)
			}
		}
		return nil, fmt.Errorf("row id %d has no handle", id)
	})
}

// materializeAll loads every row of t into its Rows slice. Used by commit
// overlays and snapshots, which need a detached full copy; the window keeps
// the shared table sparse between commits.
func (d *DB) materializeAll(t *Table) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	rows := make([]Row, len(t.Flags))
	for i := range t.Flags {
		row, err := t.rowAt(i)
		if err != nil {
			return err
		}
		rows[i] = row
	}
	t.Rows = rows
	return nil
}

// RowWindowStats reports row-window counters for the coarse-grained storage
// model. Readers can verify that resident rows stay bounded by the configured
// window capacity regardless of table size.
type RowWindowStats struct {
	Capacity  int
	Resident  int
	Hits      uint64
	Misses    uint64
	Loads     uint64
	Evictions uint64
}

// RowWindowStats returns a snapshot of the row-window counters.
func (d *DB) RowWindowStats() RowWindowStats {
	s := d.rows.snapshotStats()
	return RowWindowStats{
		Capacity:  d.rows.capacity,
		Resident:  d.rows.residentRows(),
		Hits:      s.Hits,
		Misses:    s.Misses,
		Loads:     s.Loads,
		Evictions: s.Evict,
	}
}

// ResetRowWindowStats clears the row-window counters for measurement.
func (d *DB) ResetRowWindowStats() { d.rows.resetStats() }

// SetRowWindowCapacity resizes the bounded row window at runtime.
func (d *DB) SetRowWindowCapacity(n int) { d.rows.resize(n) }
