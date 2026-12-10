// SPDX-License-Identifier: MIT

package engine

// B+ tree roots are part of the state payload. A commit rebuilds the trees
// before the state is serialized and publishes the roots only after the WAL
// commit record is durable.

import (
	"strings"
)

// rebuildIndexTrees builds a fresh B+ tree for every declared index from the
// given table views, releases the old trees, and returns the new roots.
// Callers hold d.mu; trees must be rebuilt before the commit is durable so a
// crash never leaves a root pointing at an uncommitted tree.
func (d *DB) rebuildIndexTrees(overrides map[string]*Table) (map[string]uint64, error) {
	names := sortedKeys(d.indexes)
	roots := make(map[string]uint64, len(names))
	// Build every new tree before freeing any old one. Freeing first would
	// return old pages to the allocator, which could immediately reuse them
	// for a later tree and corrupt the roots already installed.
	type oldRoot struct {
		pf   *PagedFile
		root uint64
	}
	var oldRoots []oldRoot
	for _, name := range names {
		idx := d.indexes[name]
		t := d.tables[idx.Table]
		if overlay := overrides[idx.Table]; overlay != nil {
			t = overlay
		}
		if t == nil {
			continue
		}
		ci := -1
		for i, c := range t.Cols {
			if strings.EqualFold(c.Name, idx.Column) {
				ci = i
				break
			}
		}
		if ci < 0 {
			continue
		}
		inputs := make([]btreeBuildInput, 0)
		t.mu.RLock()
		for row := range t.Rows {
			if !isRowVisible(t.Flags, row) {
				continue
			}
			id := t.rowIDAt(row)
			if id == 0 {
				continue
			}
			values, err := t.rowAt(row)
			if err != nil || ci >= len(values) || values[ci].IsNull() {
				continue
			}
			inputs = append(inputs, btreeBuildInput{key: indexValueKey(values[ci]), rowID: id})
		}
		t.mu.RUnlock()
		pf := d.pagesOf(t)
		root, _, err := pf.btreeBuild(inputs)
		if err != nil {
			return nil, err
		}
		roots[name] = root
		if idx.RootPage != 0 {
			oldRoots = append(oldRoots, oldRoot{pf: pf, root: idx.RootPage})
		}
	}
	for _, r := range oldRoots {
		r.pf.btreeReleaseTree(r.root)
	}
	return roots, nil
}

// publishIndexRoots installs roots built by the current commit. The roots
// were already serialized into the state payload; d.mu must be held and the
// WAL commit record must be durable.
func (d *DB) publishIndexRoots() error {
	if len(d.pendingIndexRoots) == 0 {
		return nil
	}
	for name, root := range d.pendingIndexRoots {
		if idx := d.indexes[name]; idx != nil {
			idx.RootPage = root
		}
	}
	d.pendingIndexRoots = make(map[string]uint64)
	return nil
}

// discardIndexRoots drops roots from a failed commit. The pages are still
// covered by the transaction's WAL abort/end records and are reclaimed by the
// bitmap on the next flush.
func (d *DB) discardIndexRoots() {
	d.pendingIndexRoots = make(map[string]uint64)
}
