// SPDX-License-Identifier: MIT

package engine

import "testing"

func TestParseCacheSize(t *testing.T) {
	cases := map[string]int{
		"16777216": 16 << 20,
		"16MiB":    16 << 20,
		"16m":      16 << 20,
		"8 MB":     8 << 20,
		"512KiB":   512 << 10,
		"2G":       2 << 30,
	}
	for in, want := range cases {
		got, ok := parseCacheSize(in)
		if !ok || got != want {
			t.Fatalf("parseCacheSize(%q) = %d,%v want %d", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "abc", "0", "-4M"} {
		if _, ok := parseCacheSize(bad); ok {
			t.Fatalf("parseCacheSize(%q) accepted", bad)
		}
	}
}

func TestPageCacheEngineBudgets(t *testing.T) {
	oldN, oldJ, oldF := NemoCacheBytes, JSONCacheBytes, FIFOCacheBytes
	defer func() { NemoCacheBytes, JSONCacheBytes, FIFOCacheBytes = oldN, oldJ, oldF }()
	NemoCacheBytes = 1 << 20
	JSONCacheBytes = 2 << 20
	FIFOCacheBytes = 1 << 20

	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got, want := db.nemo.pf.cache.capacity, (1<<20)/8192; got != want {
		t.Fatalf("nemo cache pages = %d want %d", got, want)
	}
	j, err := db.JSONEngine()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := j.pf.cache.capacity, (2<<20)/jsonDefaultPageSize; got != want {
		t.Fatalf("json cache pages = %d want %d", got, want)
	}
	f, err := db.FIFOEngine()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := f.pf.cache.capacity, (1<<20)/fifoDefaultPageSize; got != want {
		t.Fatalf("fifo cache pages = %d want %d", got, want)
	}
	// Large budgets clamp to maxCachePages.
	if got := cachePagesFor(1<<30, 8192); got != maxCachePages {
		t.Fatalf("clamped pages = %d want %d", got, maxCachePages)
	}
	if got := cachePagesFor(1, 8192); got != minCachePages {
		t.Fatalf("min pages = %d want %d", got, minCachePages)
	}
}
