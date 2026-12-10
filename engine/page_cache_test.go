// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func openCacheTestDB(t *testing.T) (*DB, *PagedFile) {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(context.Background(), `CREATE TABLE cache_t (id INTEGER PRIMARY KEY, v VARCHAR(1024))`, nil); err != nil {
		t.Fatalf("create table: %v", err)
	}
	return db, db.nemo.pf
}

func TestPageCacheReadHitAvoidsDisk(t *testing.T) {
	_, pf := openCacheTestDB(t)
	root := uint64(2)
	pf.cache.drop(root)
	pf.ResetCacheStats()
	first, err := pf.readPage(root)
	if err != nil {
		t.Fatalf("first read: %v", err)
	}
	before := pf.CacheStats()
	if before.Misses != 1 || before.ReadAt != 1 || before.CRC != 1 {
		t.Fatalf("first read should miss: %+v", before)
	}
	second, err := pf.readPage(root)
	if err != nil {
		t.Fatalf("second read: %v", err)
	}
	after := pf.CacheStats()
	if after.Hits != 1 || after.Misses != 1 || after.ReadAt != 1 || after.CRC != 1 {
		t.Fatalf("second read should hit cache: %+v", after)
	}
	if string(first) != string(second) {
		t.Fatal("cached page differs from disk page")
	}
	// Callers mutate pages in place; the cached image must not be aliased.
	first[100] ^= 0xff
	third, err := pf.readPage(root)
	if err != nil {
		t.Fatalf("third read: %v", err)
	}
	if third[100] == first[100] {
		t.Fatal("cache returned an aliased page image")
	}
}

func TestPageCacheEvictionAndFlush(t *testing.T) {
	db, pf := openCacheTestDB(t)
	for i := 0; i < 40; i++ {
		if _, err := db.Exec(context.Background(), "INSERT INTO cache_t VALUES (?, ?)", []any{int64(i), "value"}); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}

	// Shrink the pool so a full scan of the table must evict pages.
	pf.cache.setCapacity(2)
	pf.ResetCacheStats()
	root := db.tables["cache_t"].RootPage
	for id := root; validPageID(id); {
		p, err := pf.readPage(id)
		if err != nil {
			t.Fatalf("read page %d: %v", id, err)
		}
		id = asTablePage(p).next()
	}
	stats := pf.CacheStats()
	if stats.Evict == 0 {
		t.Fatalf("expected evictions with a 2-page pool: %+v", stats)
	}
	if stats.ReadAt == 0 {
		t.Fatalf("expected physical reads after eviction: %+v", stats)
	}

	// Idempotent flush must not hit main.nm for unchanged pages.
	if err := db.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	pf.ResetCacheStats()
	if err := db.Flush(); err != nil {
		t.Fatalf("second flush: %v", err)
	}
	after := pf.CacheStats()
	if after.WriteAt != 0 {
		t.Fatalf("steady flush wrote pages: %+v", after)
	}
}

func TestPageCacheBeforeImageMatchesDisk(t *testing.T) {
	_, pf := openCacheTestDB(t)
	root := uint64(2)

	cached, err := pf.readPage(root)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	before, err := pf.pageBeforeImage(root)
	if err != nil {
		t.Fatalf("before image: %v", err)
	}
	if !pageImageEqual(cached, before) {
		t.Fatal("cached image must equal the on-disk before image")
	}

	// After a write the cache holds the sealed after image, so the next
	// before image must reflect the write rather than the old page.
	changed := append(Page(nil), cached...)
	asTablePage(changed).setLive(7)
	if err := pf.writePage(root, changed); err != nil {
		t.Fatalf("write: %v", err)
	}
	before2, err := pf.pageBeforeImage(root)
	if err != nil {
		t.Fatalf("second before image: %v", err)
	}
	if asTablePage(before2).live() != 7 {
		t.Fatal("before image was not refreshed after write")
	}
}
