// SPDX-License-Identifier: MIT

package engine

// Phase 1 of the multi-space architecture: the logical table/space lookup
// layer. Engines are still single-file at this stage; every future read/write
// path must resolve a TableRef through this router instead of guessing an
// engine instance directly.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// SpaceRef is the logical/physical tablespace descriptor.
type SpaceRef struct {
	ID       uint64
	Engine   string
	Name     string
	File     string
	PageSize int
	Builtin  bool
	State    string
	Comment  string
}

// TableRef is the master's logical table descriptor.
type TableRef struct {
	ObjectID uint64
	Schema   string
	Name     string
	Engine   string
	Space    string
	Version  uint64
	State    string
}

// SpaceManager resolves and validates logical spaces. Engine opening is added
// in Phase 2; Phase 1 only exposes the catalog view.
type SpaceManager struct{ db *DB }

func (d *DB) Spaces() *SpaceManager { return &SpaceManager{db: d} }

func (m *SpaceManager) Get(engine, name string) (SpaceRef, bool) {
	for _, sp := range m.db.MasterSpaces() {
		if sp.Engine == engine && sp.Name == name {
			return SpaceRef{ID: sp.ID, Engine: sp.Engine, Name: sp.Name, File: sp.File, PageSize: sp.PageSize, Builtin: sp.Builtin, State: sp.State, Comment: sp.Comment}, true
		}
	}
	return SpaceRef{}, false
}

// masterSpaceFromRef converts a SpaceRef into the master record shape the
// per-space engine openers take.
func masterSpaceFromRef(sp SpaceRef) MasterSpace {
	return MasterSpace{ID: sp.ID, Engine: sp.Engine, Name: sp.Name, File: sp.File, PageSize: sp.PageSize, Builtin: sp.Builtin, State: sp.State, Comment: sp.Comment}
}

// pagesOf returns the PagedFile that owns a table's pages. Tables loaded from
// a NEMO space carry their own file; synthetic tables fall back to the
// default space so callers without a space context keep working.
func (d *DB) pagesOf(t *Table) *PagedFile {
	if t != nil && t.pf != nil {
		return t.pf
	}
	return d.nemo.pf
}

func (m *SpaceManager) Path(sp SpaceRef) string {
	return filepath.Join(m.db.dir, sp.File)
}

// ResolveTable finds a table through master.ms, never through an engine-local
// name scan. Tables created before master registration are intentionally not
// resolved here.
func (d *DB) ResolveTable(schema, name string) (TableRef, bool) {
	schema = strings.ToLower(schema)
	name = strings.ToLower(name)
	for _, t := range d.MasterTables() {
		if t.Schema == schema && t.Name == name {
			return TableRef{ObjectID: t.ObjectID, Schema: t.Schema, Name: t.Name, Engine: t.Engine, Space: t.Space, Version: t.Version, State: t.State}, true
		}
	}
	return TableRef{}, false
}

// ResolveQualifiedTable accepts either "name" (main schema) or "schema.name".
func (d *DB) ResolveQualifiedTable(qualified string) (TableRef, bool) {
	schema, name := "main", qualified
	if i := strings.IndexByte(qualified, '.'); i > 0 {
		schema, name = qualified[:i], qualified[i+1:]
	}
	return d.ResolveTable(schema, name)
}

func (m *SpaceManager) ValidateTable(ref TableRef) error {
	sp, ok := m.Get(ref.Engine, ref.Space)
	if !ok {
		return fmt.Errorf("space %s.%s does not exist", ref.Engine, ref.Space)
	}
	if sp.State != "active" && sp.State != "empty" {
		return fmt.Errorf("space %s.%s is not active", ref.Engine, ref.Space)
	}
	return nil
}

// EnsureSpaceFile materializes the physical file for an empty space. NEMO and
// LOG files get a valid empty header; JSON/FIFO still rely on their engine open
// path and are not created here yet.
func (d *DB) EnsureSpaceFile(engine, name string) error {
	defer d.invalidateFileCache()
	sp, ok := d.Spaces().Get(engine, name)
	if !ok {
		return fmt.Errorf("space %s.%s does not exist", engine, name)
	}
	path := d.Spaces().Path(sp)
	if engine == "nemo" {
		if st, err := os.Stat(path); err == nil {
			if st.Size() > 0 {
				pf, err := openPagedFile(path)
				if err != nil {
					return err
				}
				if pf.pageSize != sp.PageSize {
					_ = pf.close()
					return fmt.Errorf("space %s page size %d does not match master %d", path, pf.pageSize, sp.PageSize)
				}
				return pf.close()
			}
		}
		pf, err := createPagedFileSized(path, sp.PageSize)
		if err != nil {
			return err
		}
		return pf.close()
	}
	if engine == "json" || engine == "fifo" {
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			pf, err := openPagedFile(path)
			if err != nil {
				return err
			}
			if pf.pageSize != sp.PageSize {
				_ = pf.close()
				return fmt.Errorf("space %s page size %d does not match master %d", path, pf.pageSize, sp.PageSize)
			}
			return pf.close()
		}
		pf, err := createPagedFileSized(path, sp.PageSize)
		if err != nil {
			return err
		}
		return pf.close()
	}
	if engine == "log" {
		le, err := d.logEngineAt(path)
		if err != nil {
			return err
		}
		_ = le
	}
	return nil
}

// OpenNemoSpace opens a registered NEMO space, materializing an empty file
// for spaces that were just created.
func (m *SpaceManager) OpenNemoSpace(name string) (*nemoSpace, error) {
	if ns := m.db.nemoSpaces[name]; ns != nil {
		return ns, nil
	}
	for _, sp := range m.db.MasterSpaces() {
		if sp.Engine == "nemo" && sp.Name == name {
			return m.db.openNemoSpace(sp)
		}
	}
	return nil, fmt.Errorf("space nemo.%s does not exist", name)
}

// openNemoSpaces opens every NEMO space registered in master so recovery,
// state loading and table routing can address the whole database.
func (d *DB) openNemoSpaces() error {
	for _, sp := range d.MasterSpaces() {
		if sp.Engine != "nemo" {
			continue
		}
		if _, err := d.openNemoSpace(sp); err != nil {
			return err
		}
	}
	return nil
}

// openNemoSpace opens one registry space (or returns the cached handle).
func (d *DB) openNemoSpace(sp MasterSpace) (*nemoSpace, error) {
	if ns := d.nemoSpaces[sp.Name]; ns != nil {
		return ns, nil
	}
	path := filepath.Join(d.dir, sp.File)
	var pf *PagedFile
	var err error
	if d.readOnly {
		pf, err = openPagedFileReadOnly(path)
	} else {
		pf, err = openPagedFile(path)
	}
	if err != nil {
		return nil, fmt.Errorf("space nemo.%s: %w", sp.Name, err)
	}
	if pf.pageSize != sp.PageSize {
		_ = pf.close()
		return nil, fmt.Errorf("space nemo.%s page size %d does not match master %d", sp.Name, pf.pageSize, sp.PageSize)
	}
	if err := pf.initFreePages(); err != nil {
		_ = pf.close()
		return nil, err
	}
	configurePageCache(pf, "nemo")
	ns := &nemoSpace{id: sp.ID, name: sp.Name, file: sp.File, pageSize: pf.pageSize, pf: pf}
	if d.wal != nil {
		ns.pf.setWALHook(func(id uint64, before, after Page) (uint64, error) {
			return d.logPageWriteFor(ns, id, before, after)
		})
	}
	d.nemoSpaces[sp.Name] = ns
	return ns, nil
}

// nemoSpaceList returns the default space first, then custom spaces in name
// order so state serialization and flush stay deterministic.
func (d *DB) nemoSpaceList() []*nemoSpace {
	out := []*nemoSpace{d.nemo}
	names := make([]string, 0, len(d.nemoSpaces))
	for name := range d.nemoSpaces {
		if name != d.nemo.name {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		out = append(out, d.nemoSpaces[name])
	}
	return out
}

// closeSpaceEnginesForDrop closes cached JSON/FIFO engine instances so the
// space file can be removed (Windows cannot unlink an open file).
func (d *DB) closeSpaceEnginesForDrop(engine, name string) {
	sp, ok := d.Spaces().Get(engine, name)
	if !ok {
		return
	}
	switch engine {
	case "json":
		d.jsonMu.Lock()
		eng := d.jsonSpaceEngs[sp.ID]
		delete(d.jsonSpaceEngs, sp.ID)
		d.jsonMu.Unlock()
		if eng != nil {
			_ = eng.Close()
		}
	case "fifo":
		d.fifoMu.Lock()
		eng := d.fifoSpaceEngs[sp.ID]
		delete(d.fifoSpaceEngs, sp.ID)
		d.fifoMu.Unlock()
		if eng != nil {
			_ = eng.Close()
		}
	}
}

// closeNemoSpaceForDrop closes a cached custom NEMO space before its file is
// removed (Windows cannot unlink an open file).
func (d *DB) closeNemoSpaceForDrop(name string) {
	d.mu.Lock()
	sp := d.nemoSpaces[name]
	delete(d.nemoSpaces, name)
	d.mu.Unlock()
	if sp != nil && sp != d.nemo && sp.pf != nil {
		_ = sp.pf.close()
	}
}
