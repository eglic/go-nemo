// SPDX-License-Identifier: MIT

package engine

// Phase 1 of the multi-space architecture: the logical table/space lookup
// layer. Engines are still single-file at this stage; every future read/write
// path must resolve a TableRef through this router instead of guessing an
// engine instance directly.

import (
	"fmt"
	"path/filepath"
	"strings"
)

// SpaceRef is the logical/physical tablespace descriptor.
type SpaceRef struct {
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
			return SpaceRef{Engine: sp.Engine, Name: sp.Name, File: sp.File, PageSize: sp.PageSize, Builtin: sp.Builtin, State: sp.State}, true
		}
	}
	return SpaceRef{}, false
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
