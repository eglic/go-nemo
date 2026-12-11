// SPDX-License-Identifier: MIT

package engine

// DB-level access to standalone LOG engines (one .lg file per space).

import (
	"path/filepath"
)

func (d *DB) logEngineAt(path string) (*logEngine, error) {
	d.logMu.Lock()
	defer d.logMu.Unlock()
	if eng := d.logEngs[path]; eng != nil {
		return eng, nil
	}
	var eng *logEngine
	var err error
	if d.readOnly {
		eng, err = openLogEngineAt(path, true)
	} else {
		eng, err = openLogEngineAt(path, false)
	}
	if err != nil {
		return nil, err
	}
	d.logEngs[path] = eng
	d.markFileExists(path)
	return eng, nil
}

func (d *DB) LogEngine() (*logEngine, error) {
	eng, err := d.logEngineAt(logEnginePath(d.dir))
	if err != nil {
		return nil, err
	}
	d.logMu.Lock()
	d.logEng = eng
	d.logMu.Unlock()
	return eng, nil
}

func (d *DB) logEngineIfExists() *logEngine {
	path := logEnginePath(d.dir)
	if !d.fileExistsCached(path) {
		return nil
	}
	eng, err := d.logEngineAt(path)
	if err != nil {
		return nil
	}
	return eng
}

// logArchiveByName resolves an archive table through master.ms.
func (d *DB) logArchiveByName(name string) (MasterLogArchive, bool) {
	for _, a := range d.LogArchives("") {
		if a.Archive == name {
			return a, true
		}
	}
	return MasterLogArchive{}, false
}

func (d *DB) logFileForSpace(space string) (string, error) {
	for _, sp := range d.MasterSpaces() {
		if sp.Engine == "log" && sp.Name == space {
			return filepath.Join(d.dir, sp.File), nil
		}
	}
	return "", wrapError(ErrorNotFound, ErrNotFound, "log space %q does not exist", space)
}

// LogTableInfo is the management view of one LOG table.
type LogTableInfo struct {
	Name        string
	Columns     []Column
	Rows        int
	Segments    int
	SegmentRows int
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
		out = append(out, LogTableInfo{Name: name, Columns: append([]Column(nil), t.Columns...), Rows: len(t.Rows), Segments: len(t.Segments), SegmentRows: t.SegmentRows})
	}
	return out, nil
}
