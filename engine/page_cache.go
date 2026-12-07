// SPDX-License-Identifier: MIT

package engine

// Read-through page cache for PagedFile. This is a small, self-contained
// skeleton: callers still hand whole pages in and out, and Table.Rows remains
// fully resident. Its only job is to avoid redundant ReadAt + CRC32C work and
// to make the hit rate observable. It does NOT change the engine's memory
// model — see the separate coarse-grained storage work for that.

import (
	"container/list"
	"sync"
)

const defaultPageCacheCapacity = 256

type pageCacheStats struct {
	Hits    uint64 // readPage lookups served from the cache
	Misses  uint64 // readPage lookups that reached the disk
	ReadAt  uint64 // physical page reads (readPage misses + before images)
	WriteAt uint64 // physical page writes
	CRC     uint64 // page checksum verifications performed
	Evict   uint64 // LRU evictions
}

type cacheEntry struct {
	id   uint64
	page Page // sealed on-disk image, safe to hand out as a copy
}

type pageCache struct {
	mu       sync.Mutex
	capacity int
	entries  map[uint64]*list.Element
	lru      *list.List // front = most recently used
	stats    pageCacheStats
}

func newPageCache(capacity int) *pageCache {
	if capacity <= 0 {
		capacity = defaultPageCacheCapacity
	}
	return &pageCache{
		capacity: capacity,
		entries:  make(map[uint64]*list.Element, capacity),
		lru:      list.New(),
	}
}

// get returns a defensive copy. Callers mutate the pages they read (table page
// init/insert, header rewrites), so the cached image must never be aliased.
func (c *pageCache) get(id uint64) (Page, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[id]
	if !ok {
		c.stats.Misses++
		return nil, false
	}
	c.stats.Hits++
	c.lru.MoveToFront(el)
	page := append(Page(nil), el.Value.(*cacheEntry).page...)
	return page, true
}

// borrow returns the cached page without copying. Callers must treat it as
// immutable; it is used by read-only decoders such as rowAt.
func (c *pageCache) borrow(id uint64) (Page, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[id]
	if !ok {
		c.stats.Misses++
		return nil, false
	}
	c.stats.Hits++
	c.lru.MoveToFront(el)
	return el.Value.(*cacheEntry).page, true
}

// peek is the before-image path: it must see exactly what is on disk. The
// cache is write-through and always holds the sealed image, so a hit is safe.
func (c *pageCache) peek(id uint64) (Page, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[id]
	if !ok {
		return nil, false
	}
	c.lru.MoveToFront(el)
	page := append(Page(nil), el.Value.(*cacheEntry).page...)
	return page, true
}

// put stores the sealed on-disk image after a successful write.
func (c *pageCache) put(id uint64, page Page) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[id]; ok {
		el.Value.(*cacheEntry).page = append(Page(nil), page...)
		c.lru.MoveToFront(el)
		return
	}
	c.entries[id] = c.lru.PushFront(&cacheEntry{id: id, page: append(Page(nil), page...)})
	for c.lru.Len() > c.capacity {
		old := c.lru.Back()
		c.lru.Remove(old)
		delete(c.entries, old.Value.(*cacheEntry).id)
		c.stats.Evict++
	}
}

// drop removes a page when its on-disk image is no longer meaningful.
func (c *pageCache) drop(id uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[id]; ok {
		c.lru.Remove(el)
		delete(c.entries, id)
	}
}

func (c *pageCache) snapshot() pageCacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

func (c *pageCache) setCapacity(n int) {
	if n <= 0 {
		n = 1
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.capacity = n
	for c.lru.Len() > c.capacity {
		old := c.lru.Back()
		c.lru.Remove(old)
		delete(c.entries, old.Value.(*cacheEntry).id)
		c.stats.Evict++
	}
}

func (c *pageCache) resetStats() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stats = pageCacheStats{}
}
