// SPDX-License-Identifier: MIT

package engine

// Coarse-grained row storage. The shared table keeps only lightweight handles
// (RecordIDs, RowIDs, flags) resident; row values are loaded from their disk
// pages on demand through a bounded LRU window. This is what makes resident
// memory O(buffer pool) instead of O(table rows).
//
// This file is the foundation: it introduces the window and the rowAt accessor
// without changing default behavior. Read paths are switched over in later
// steps, and shared tables are only unloaded once every reader uses rowAt.

import (
	"container/list"
	"sync"
)

const defaultRowWindowCapacity = 1024

type rowKey struct {
	table string
	index int
}

type rowWindowStats struct {
	Hits   uint64
	Misses uint64
	Loads  uint64 // rows deserialized from a disk page
	Evict  uint64
}

type rowWindowEntry struct {
	key rowKey
	row Row
}

// rowWindow is a bounded LRU of decoded rows. Keys are (table, row index);
// callers keep the handle arrays stable while a table is unloaded.
type rowWindow struct {
	mu       sync.Mutex
	capacity int
	entries  map[rowKey]*list.Element
	lru      *list.List // front = most recently used
	stats    rowWindowStats
}

func newRowWindow(capacity int) *rowWindow {
	if capacity <= 0 {
		capacity = defaultRowWindowCapacity
	}
	return &rowWindow{
		capacity: capacity,
		entries:  make(map[rowKey]*list.Element, capacity),
		lru:      list.New(),
	}
}

func (w *rowWindow) get(key rowKey) (Row, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	el, ok := w.entries[key]
	if !ok {
		w.stats.Misses++
		return nil, false
	}
	w.stats.Hits++
	w.lru.MoveToFront(el)
	return el.Value.(*rowWindowEntry).row, true
}

func (w *rowWindow) recordLoad() {
	w.mu.Lock()
	w.stats.Loads++
	w.mu.Unlock()
}

func (w *rowWindow) put(key rowKey, row Row) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if el, ok := w.entries[key]; ok {
		el.Value.(*rowWindowEntry).row = row
		w.lru.MoveToFront(el)
		return
	}
	w.entries[key] = w.lru.PushFront(&rowWindowEntry{key: key, row: row})
	for w.lru.Len() > w.capacity {
		old := w.lru.Back()
		w.lru.Remove(old)
		delete(w.entries, old.Value.(*rowWindowEntry).key)
		w.stats.Evict++
	}
}

func (w *rowWindow) dropTable(table string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for key, el := range w.entries {
		if key.table == table {
			w.lru.Remove(el)
			delete(w.entries, key)
		}
	}
}

func (w *rowWindow) dropRow(key rowKey) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if el, ok := w.entries[key]; ok {
		w.lru.Remove(el)
		delete(w.entries, key)
	}
}

func (w *rowWindow) snapshotStats() rowWindowStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

func (w *rowWindow) resetStats() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stats = rowWindowStats{}
}

func (w *rowWindow) resize(n int) {
	if n <= 0 {
		n = 1
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.capacity = n
	for w.lru.Len() > w.capacity {
		old := w.lru.Back()
		w.lru.Remove(old)
		delete(w.entries, old.Value.(*rowWindowEntry).key)
		w.stats.Evict++
	}
}

// residentRows reports how many decoded rows are currently held in the window.
func (w *rowWindow) residentRows() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lru.Len()
}
