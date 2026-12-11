// SPDX-License-Identifier: MIT

package engine

import "os"

// engine-file existence is probed on the read path to decide which engine a
// relation belongs to. os.Stat is far too expensive per query, so cache the
// answer until DDL creates/removes a space file.

func (d *DB) fileExistsCached(path string) bool {
	d.statMu.Lock()
	defer d.statMu.Unlock()
	if d.statCache == nil {
		d.statCache = make(map[string]bool)
	}
	if ok, hit := d.statCache[path]; hit {
		return ok
	}
	_, err := os.Stat(path)
	ok := err == nil
	d.statCache[path] = ok
	return ok
}

func (d *DB) markFileExists(path string) {
	d.statMu.Lock()
	defer d.statMu.Unlock()
	if d.statCache == nil {
		d.statCache = make(map[string]bool)
	}
	d.statCache[path] = true
}

func (d *DB) invalidateFileCache() {
	d.statMu.Lock()
	d.statCache = nil
	d.statMu.Unlock()
}
