// SPDX-License-Identifier: MIT

package engine

// DB-level access to the standalone LOG engine (main.lg).

import (
	"os"
	"path/filepath"
)

func (d *DB) LogEngine() (*logEngine, error) {
	d.logMu.Lock()
	defer d.logMu.Unlock()
	if d.logEng != nil {
		return d.logEng, nil
	}
	var eng *logEngine
	var err error
	if d.readOnly {
		eng, err = openLogEngineReadOnly(d.dir)
	} else {
		eng, err = openLogEngine(d.dir)
	}
	if err != nil {
		return nil, err
	}
	d.logEng = eng
	return eng, nil
}

func (d *DB) logEngineIfExists() *logEngine {
	d.logMu.Lock()
	eng := d.logEng
	d.logMu.Unlock()
	if eng != nil {
		return eng
	}
	if _, err := os.Stat(filepath.Join(d.dir, "main.lg")); err != nil {
		return nil
	}
	eng, err := d.LogEngine()
	if err != nil {
		return nil
	}
	return eng
}

// LogTableInfo is the management view of one LOG table.
type LogTableInfo struct {
	Name     string
	Columns  []Column
	Rows     int
	Segments int
}

func (d *DB) LogTables() ([]LogTableInfo, error) {
	eng := d.logEngineIfExists()
	if eng == nil {
		return nil, nil
	}
	eng.mu.RLock()
	defer eng.mu.RUnlock()
	names := make([]string, 0, len(eng.tables))
	for name := range eng.tables {
		names = append(names, name)
	}
	sortStrings(names)
	out := make([]LogTableInfo, 0, len(names))
	for _, name := range names {
		t := eng.tables[name]
		out = append(out, LogTableInfo{Name: name, Columns: append([]Column(nil), t.Columns...), Rows: len(t.Rows), Segments: len(t.Segments)})
	}
	return out, nil
}
