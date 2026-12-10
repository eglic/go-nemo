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
}

// TableRef is the master's logical table descriptor.
type TableRef struct {
	ObjectID uint64
	Schema   string
	Name     string
	Engine   string
	Space    string
	LocalID  uint64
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
			return SpaceRef{ID: sp.ID, Engine: sp.Engine, Name: sp.Name, File: sp.File, PageSize: sp.PageSize, Builtin: sp.Builtin, State: sp.State}, true
		}
	}
	return SpaceRef{}, false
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
			return TableRef{ObjectID: t.ObjectID, Schema: t.Schema, Name: t.Name, Engine: t.Engine, Space: t.Space, LocalID: t.ObjectID, Version: t.Version, State: t.State}, true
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
	if engine == "log" {
		le, err := d.logEngineAt(path)
		if err != nil {
			return err
		}
		_ = le
	}
	return nil
}

// OpenNemoSpace opens or creates an empty NEMO space. Only spaces without a
// local catalog are accepted until Phase 3 table routing lands.
func (m *SpaceManager) OpenNemoSpace(name string) (*nemoSpace, error) {
	sp, ok := m.Get("nemo", name)
	if !ok {
		return nil, fmt.Errorf("space nemo.%s does not exist", name)
	}
	m.db.mu.RLock()
	if ns := m.db.nemoSpaces[name]; ns != nil {
		m.db.mu.RUnlock()
		return ns, nil
	}
	m.db.mu.RUnlock()
	path := m.Path(sp)
	pf, err := openPagedFile(path)
	if err != nil {
		return nil, err
	}
	if err := pf.initFreePages(); err != nil {
		_ = pf.close()
		return nil, err
	}
	if pf.header.MetadataRootPage != 0 {
		_ = pf.close()
		return nil, fmt.Errorf("NEMO space %s already contains tables; routing not implemented", name)
	}
	ns := &nemoSpace{id: sp.ID, name: name, file: sp.File, pageSize: pf.pageSize, pf: pf}
	m.db.mu.Lock()
	m.db.nemoSpaces[name] = ns
	m.db.mu.Unlock()
	return ns, nil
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
