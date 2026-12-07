// SPDX-License-Identifier: MIT

package engine

// B+ tree roots live in a sidecar so NST1/NCAT1 stay byte-compatible with the
// C++ engine. The sidecar is rewritten atomically on every commit that changes
// an index tree, alongside constraints.json.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const indexRootsFileName = "index_roots.json"

func indexRootsPath(dir string) string { return filepath.Join(dir, indexRootsFileName) }

func (d *DB) loadIndexRoots() error {
	b, err := os.ReadFile(indexRootsPath(d.dir))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	var stored map[string]uint64
	if err := json.Unmarshal(b, &stored); err != nil {
		return fmt.Errorf("read %s: %w", indexRootsFileName, err)
	}
	for name, root := range stored {
		if idx := d.indexes[name]; idx != nil {
			idx.RootPage = root
		}
	}
	return nil
}

func (d *DB) saveIndexRoots() error {
	stored := make(map[string]uint64)
	for name, idx := range d.indexes {
		if idx.RootPage != 0 {
			stored[name] = idx.RootPage
		}
	}
	if len(stored) == 0 {
		_ = os.Remove(indexRootsPath(d.dir))
		return nil
	}
	b, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return err
	}
	tmp := indexRootsPath(d.dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, indexRootsPath(d.dir))
}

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
	var oldRoots []uint64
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
		root, _, err := d.pf.btreeBuild(inputs)
		if err != nil {
			return nil, err
		}
		roots[name] = root
		if idx.RootPage != 0 {
			oldRoots = append(oldRoots, idx.RootPage)
		}
	}
	for _, root := range oldRoots {
		d.pf.btreeReleaseTree(root)
	}
	return roots, nil
}

// publishIndexRoots installs roots built by the current commit and persists
// the sidecar. d.mu must be held and the WAL commit record must be durable.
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
	if err := d.saveRowIDs(); err != nil {
		return err
	}
	return d.saveIndexRoots()
}

// discardIndexRoots drops roots from a failed commit. The pages are still
// covered by the transaction's WAL abort/end records and are reclaimed by the
// bitmap on the next flush.
func (d *DB) discardIndexRoots() {
	d.pendingIndexRoots = make(map[string]uint64)
}

const rowIDsFileName = "row_ids.json"

func rowIDsPath(dir string) string { return filepath.Join(dir, rowIDsFileName) }

// loadRowIDs restores logical row identities from the sidecar. Without this,
// Open would reallocate ids and a persisted B+ tree would point at rows that
// no longer exist under the same id.
func (d *DB) loadRowIDs() error {
	b, err := os.ReadFile(rowIDsPath(d.dir))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	var stored map[string][]uint64
	if err := json.Unmarshal(b, &stored); err != nil {
		return fmt.Errorf("read %s: %w", rowIDsFileName, err)
	}
	for name, ids := range stored {
		t := d.tables[name]
		if t == nil || len(ids) != len(t.Rows) {
			continue
		}
		t.RowIDs = append([]uint64(nil), ids...)
		store := t.versionStore()
		for _, id := range ids {
			if id > store.nextID {
				store.nextID = id
			}
		}
	}
	return nil
}

// saveRowIDs persists one row id per visible row, in row order.
func (d *DB) saveRowIDs() error {
	stored := make(map[string][]uint64, len(d.tables))
	for name, t := range d.tables {
		if len(t.RowIDs) == 0 {
			continue
		}
		stored[name] = append([]uint64(nil), t.RowIDs...)
	}
	if len(stored) == 0 {
		_ = os.Remove(rowIDsPath(d.dir))
		return nil
	}
	b, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return err
	}
	tmp := rowIDsPath(d.dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, rowIDsPath(d.dir))
}
