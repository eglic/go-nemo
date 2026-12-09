// SPDX-License-Identifier: MIT

package engine

// Lazy JSON engine access from the DB handle plus catalog exposure helpers.

import (
	"os"
)

// JSONEngine opens (once) and returns the JSON engine for this database.
// Read-only opens are unsupported: recovery rebuilds pages from J*.wal.
func (d *DB) JSONEngine() (*jsonEngine, error) {
	if d.readOnly {
		return nil, wrapError(ErrorReadOnly, ErrReadOnly, "JSON engine requires a read-write database")
	}
	d.jsonMu.Lock()
	defer d.jsonMu.Unlock()
	if d.jsonEng != nil {
		return d.jsonEng, nil
	}
	eng, err := openJSONEngine(d.dir)
	if err != nil {
		return nil, err
	}
	d.jsonEng = eng
	return eng, nil
}

// jsonCollectionsIfAny returns the JSON collections without creating json.nm
// on databases that never used the JSON engine. read-only opens skip it.
func (d *DB) jsonCollectionsIfAny() []*jsonCollection {
	if d.readOnly {
		return nil
	}
	d.jsonMu.Lock()
	eng := d.jsonEng
	d.jsonMu.Unlock()
	if eng == nil {
		if _, err := os.Stat(jsonEnginePath(d.dir)); err != nil {
			return nil
		}
		var err error
		eng, err = d.JSONEngine()
		if err != nil {
			return nil
		}
	}
	eng.readMu.RLock()
	names := sortedKeys(eng.collections)
	clones := make([]*jsonCollection, 0, len(names))
	for _, name := range names {
		clones = append(clones, eng.collections[name])
	}
	eng.readMu.RUnlock()
	return clones
}

// hasNemoTable reports whether name belongs to the NEMO table engine.
func (d *DB) hasNemoTable(name string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	_, ok := d.tables[name]
	return ok
}

// JSONCollections returns every JSON collection with its prototype, indexes and
// document count. Read-only opens report none (the JSON engine needs recovery).
func (d *DB) JSONCollections() ([]JSONCollectionInfo, error) {
	if d.readOnly {
		return nil, nil
	}
	eng := d.jsonEngineIfExists()
	if eng == nil {
		return nil, nil
	}
	eng.readMu.RLock()
	defer eng.readMu.RUnlock()
	names := sortedKeys(eng.collections)
	out := make([]JSONCollectionInfo, 0, len(names))
	for _, name := range names {
		c := eng.collections[name]
		def, err := parseJSONPrototype(c.Prototype)
		if err != nil {
			return nil, err
		}
		info := JSONCollectionInfo{Name: name, Prototype: c.Prototype, Def: *def}
		for _, idx := range c.Indexes {
			info.Indexes = append(info.Indexes, JSONIndexInfo{Name: idx.Name, Path: idx.Path})
		}
		out = append(out, info)
	}
	return out, nil
}

// CompactJSON rebuilds JSON collection trees (no-op when the engine is unused).
func (d *DB) CompactJSON() error {
	eng := d.jsonEngineIfExists()
	if eng == nil {
		return nil
	}
	return eng.Compact()
}
