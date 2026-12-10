// SPDX-License-Identifier: MIT

package engine

// DB-level access to the standalone KV AOF engine.

import (
	"os"
	"path/filepath"
)

// KVEngine opens (once) kv.nm, creating it on first write in writable mode.
func (d *DB) KVEngine() (*kvEngine, error) {
	d.kvMu.Lock()
	defer d.kvMu.Unlock()
	if d.kvEng != nil {
		return d.kvEng, nil
	}
	var eng *kvEngine
	var err error
	if d.readOnly {
		eng, err = openKVEngineReadOnly(d.dir)
	} else {
		eng, err = openKVEngine(d.dir)
	}
	if err != nil {
		return nil, err
	}
	d.kvEng = eng
	return eng, nil
}

func (d *DB) kvEngineIfExists() *kvEngine {
	d.kvMu.Lock()
	eng := d.kvEng
	d.kvMu.Unlock()
	if eng != nil {
		return eng
	}
	if _, err := os.Stat(filepath.Join(d.dir, "kv.nm")); err != nil {
		return nil
	}
	eng, err := d.KVEngine()
	if err != nil {
		return nil
	}
	return eng
}

func (d *DB) kvStats() (KVStats, error) {
	if eng := d.kvEngineIfExists(); eng != nil {
		return eng.Stats()
	}
	return KVStats{}, nil
}

// KVStats returns KV key/byte counters (zero when kv.nm is absent).
func (d *DB) KVStats() (KVStats, error) { return d.kvStats() }
