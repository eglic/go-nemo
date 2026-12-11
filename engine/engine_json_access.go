// SPDX-License-Identifier: MIT

package engine

// Lazy JSON engine access from the DB handle plus catalog exposure helpers.

import (
	"fmt"
	"os"
	"path/filepath"
)

// JSONEngine opens (once) and returns the JSON engine for this database. In
// read-only mode it opens json.nm read-only and refuses databases whose J WAL
// still needs recovery.
func (d *DB) JSONEngine() (*jsonEngine, error) {
	d.jsonMu.Lock()
	defer d.jsonMu.Unlock()
	if d.jsonEng != nil {
		return d.jsonEng, nil
	}
	var eng *jsonEngine
	var err error
	if d.readOnly {
		eng, err = openJSONEngineReadOnly(d.dir)
	} else {
		size := d.jsonPageSizeOption
		if size == 0 {
			size = jsonDefaultPageSize
		}
		eng, err = openJSONEngineWithPageSize(d.dir, size)
	}
	if err != nil {
		return nil, err
	}
	eng.spaceID = d.masterSpaceID("json", "main")
	d.jsonEng = eng
	d.markFileExists(jsonEnginePath(d.dir))
	return eng, nil
}

// jsonSpaceEngine opens (once) the engine for a JSON space. The builtin main
// space keeps using JSONEngine so its single-file behavior is unchanged.
func (d *DB) jsonSpaceEngine(sp MasterSpace) (*jsonEngine, error) {
	if sp.Engine != "json" {
		return nil, fmt.Errorf("space %s.%s is not a JSON space", sp.Engine, sp.Name)
	}
	if mainID := d.masterSpaceID("json", "main"); mainID != 0 && sp.ID == mainID {
		return d.JSONEngine()
	}
	d.jsonMu.Lock()
	defer d.jsonMu.Unlock()
	if eng := d.jsonSpaceEngs[sp.ID]; eng != nil {
		return eng, nil
	}
	path := filepath.Join(d.dir, sp.File)
	walDir := filepath.Join(d.dir, "wal", fmt.Sprintf("json-%d", sp.ID))
	var eng *jsonEngine
	var err error
	if d.readOnly {
		eng, err = openJSONEngineReadOnlyAt(d.dir, path, walDir)
	} else {
		eng, err = openJSONEngineAt(d.dir, path, walDir, sp.PageSize)
	}
	if err != nil {
		return nil, err
	}
	eng.spaceID = sp.ID
	d.jsonSpaceEngs[sp.ID] = eng
	return eng, nil
}

// jsonEngineForTable routes a JSON table to the engine that owns its space.
func (d *DB) jsonEngineForTable(name string) (*jsonEngine, error) {
	if sp, ok := d.masterSpaceForTable("json", name); ok {
		return d.jsonSpaceEngine(sp)
	}
	// Not a registered JSON table: never create json.nm just to look up a name.
	return d.jsonEngineOpen()
}

// jsonEnginesForList opens every JSON space that already has a file.
func (d *DB) jsonEnginesForList() []*jsonEngine {
	var out []*jsonEngine
	if eng := d.jsonEngineIfExists(); eng != nil {
		out = append(out, eng)
	}
	mainID := d.masterSpaceID("json", "main")
	for _, sp := range d.MasterSpaces() {
		if sp.Engine != "json" || sp.ID == mainID {
			continue
		}
		if _, err := os.Stat(filepath.Join(d.dir, sp.File)); err != nil {
			continue
		}
		eng, err := d.jsonSpaceEngine(sp)
		if err != nil {
			continue
		}
		out = append(out, eng)
	}
	return out
}

// jsonCollectionsIfAny returns the JSON collections without creating json.nm
// on databases that never used the JSON engine. read-only opens skip it.
func (d *DB) jsonCollectionsIfAny() []*jsonCollection {
	var clones []*jsonCollection
	for _, eng := range d.jsonEnginesForList() {
		eng.readMu.RLock()
		names := sortedKeys(eng.collections)
		for _, name := range names {
			clones = append(clones, eng.collections[name])
		}
		eng.readMu.RUnlock()
	}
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
	var out []JSONCollectionInfo
	for _, eng := range d.jsonEnginesForList() {
		space := d.masterSpaceName("json", eng.spaceID)
		eng.readMu.RLock()
		names := sortedKeys(eng.collections)
		for _, name := range names {
			c := eng.collections[name]
			def, err := parseJSONPrototype(c.Prototype)
			if err != nil {
				eng.readMu.RUnlock()
				return nil, err
			}
			info := JSONCollectionInfo{Name: name, Space: space, Prototype: c.Prototype, Def: *def}
			for _, idx := range c.Indexes {
				info.Indexes = append(info.Indexes, JSONIndexInfo{Name: idx.Name, Path: idx.Path})
			}
			out = append(out, info)
		}
		eng.readMu.RUnlock()
	}
	return out, nil
}

// CompactJSON rebuilds JSON collection trees (no-op when the engine is unused).
func (d *DB) CompactJSON() error {
	for _, eng := range d.jsonEnginesForList() {
		if err := eng.Compact(); err != nil {
			return err
		}
	}
	return nil
}

// jsonPageSize reports the JSON engine page size: live engine, existing file
// header, configured creation default, or the built-in default.
func (d *DB) jsonPageSize() int {
	d.jsonMu.Lock()
	eng, opt := d.jsonEng, d.jsonPageSizeOption
	d.jsonMu.Unlock()
	if eng != nil {
		return eng.pf.pageSize
	}
	if size, err := readPageSizeHint(jsonEnginePath(d.dir)); err == nil {
		return size
	}
	if opt > 0 {
		return opt
	}
	return jsonDefaultPageSize
}
