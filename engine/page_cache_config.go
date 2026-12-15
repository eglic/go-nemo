// SPDX-License-Identifier: MIT

package engine

// Page-cache sizing. Each engine gets a byte budget from its environment
// variable, converted to pages per file and clamped to [minCachePages,
// maxCachePages]. The variables are process-global and read-only at runtime:
// they are consumed when a paged file is opened, never on the hot path.

import (
	"git.ziima.cn/eglic/nss-core/consts"
	"os"
	"strconv"
	"strings"
)

const (
	cacheMinBytes = 1 << 20
	cacheMaxBytes = 64 << 20
	minCachePages = 64
	maxCachePages = 4096
)

var (
	// NemoCacheBytes is the NEMO page-cache budget (NEMO_CACHE_SIZE).
	NemoCacheBytes = cacheBytesFromEnv(consts.NEMO_ENV_CACHE_SIZE, consts.NEMO_DEFAULT_CACHE_BYTES)
	// JSONCacheBytes is the JSON page-cache budget (JSON_CACHE_SIZE).
	JSONCacheBytes = cacheBytesFromEnv(consts.NEMO_ENV_JSON_CACHE_SIZE, consts.NEMO_DEFAULT_JSON_CACHE_BYTES)
	// FIFOCacheBytes is the FIFO page-cache budget (FIFO_CACHE_SIZE).
	FIFOCacheBytes = cacheBytesFromEnv(consts.NEMO_ENV_FIFO_CACHE_SIZE, consts.NEMO_DEFAULT_FIFO_CACHE_BYTES)
)

func cacheBytesFromEnv(name string, def int) int {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	n, ok := parseCacheSize(v)
	if !ok {
		return def
	}
	return clampCacheBytes(n)
}

func clampCacheBytes(n int) int {
	if n < cacheMinBytes {
		return cacheMinBytes
	}
	if n > cacheMaxBytes {
		return cacheMaxBytes
	}
	return n
}

// parseCacheSize accepts plain bytes or KiB/MiB/GiB (and K/M/G) suffixes.
func parseCacheSize(s string) (int, bool) {
	s = strings.TrimSpace(strings.ToUpper(s))
	mult := 1
	switch {
	case strings.HasSuffix(s, "KIB"), strings.HasSuffix(s, "KB"):
		mult = 1 << 10
		s = strings.TrimSuffix(strings.TrimSuffix(s, "KIB"), "KB")
	case strings.HasSuffix(s, "MIB"), strings.HasSuffix(s, "MB"):
		mult = 1 << 20
		s = strings.TrimSuffix(strings.TrimSuffix(s, "MIB"), "MB")
	case strings.HasSuffix(s, "GIB"), strings.HasSuffix(s, "GB"):
		mult = 1 << 30
		s = strings.TrimSuffix(strings.TrimSuffix(s, "GIB"), "GB")
	case strings.HasSuffix(s, "K"):
		mult = 1 << 10
		s = strings.TrimSuffix(s, "K")
	case strings.HasSuffix(s, "M"):
		mult = 1 << 20
		s = strings.TrimSuffix(s, "M")
	case strings.HasSuffix(s, "G"):
		mult = 1 << 30
		s = strings.TrimSuffix(s, "G")
	}
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return 0, false
	}
	return n * mult, true
}

func cacheBytesFor(engine string) int {
	switch engine {
	case "nemo":
		return NemoCacheBytes
	case "json":
		return JSONCacheBytes
	case "fifo":
		return FIFOCacheBytes
	}
	return 0
}

// cachePagesFor converts a byte budget to pages for one file.
func cachePagesFor(bytes, pageSize int) int {
	if pageSize <= 0 || bytes <= 0 {
		return defaultPageCacheCapacity
	}
	pages := bytes / pageSize
	if pages < minCachePages {
		pages = minCachePages
	}
	if pages > maxCachePages {
		pages = maxCachePages
	}
	return pages
}

// configurePageCache applies the engine budget to a freshly opened file.
func configurePageCache(pf *PagedFile, engine string) {
	if pf == nil || pf.cache == nil {
		return
	}
	bytes := cacheBytesFor(engine)
	if bytes == 0 {
		return
	}
	pf.cache.setCapacity(cachePagesFor(bytes, pf.pageSize))
}
