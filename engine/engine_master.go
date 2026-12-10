// SPDX-License-Identifier: MIT

package engine

// master.ms is the database registry: tablespaces and logical schemas. The
// first version persists a small JSON catalog; DDL writes it atomically. Table
// definitions still live in the engine files until the full master engine
// lands.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

const masterFormatVersion = 1

type MasterSpace struct {
	Engine   string `json:"engine"`
	Name     string `json:"name"`
	File     string `json:"file"`
	PageSize int    `json:"page_size"`
	Builtin  bool   `json:"builtin"`
	State    string `json:"state"`
}

type MasterSchema struct {
	Name     string            `json:"name"`
	Defaults map[string]string `json:"defaults"` // engine -> space name
}

type masterCatalog struct {
	Version int            `json:"version"`
	Spaces  []MasterSpace  `json:"spaces"`
	Schemas []MasterSchema `json:"schemas"`
}

func masterPath(dir string) string { return filepath.Join(dir, "master.ms") }

func defaultMaster(opts OpenOptions) *masterCatalog {
	nemoPage := opts.NemoPageSize
	if nemoPage == 0 {
		nemoPage = 8192
	}
	jsonPage := opts.JSONPageSize
	if jsonPage == 0 {
		jsonPage = jsonDefaultPageSize
	}
	fifoPage := opts.FifoPageSize
	if fifoPage == 0 {
		fifoPage = fifoDefaultPageSize
	}
	return &masterCatalog{
		Version: masterFormatVersion,
		Spaces: []MasterSpace{
			{Engine: "nemo", Name: "main", File: "data.nm", PageSize: nemoPage, Builtin: true, State: "active"},
			{Engine: "json", Name: "main", File: "json.nm", PageSize: jsonPage, Builtin: true, State: "active"},
			{Engine: "fifo", Name: "main", File: "fifo.nm", PageSize: fifoPage, Builtin: true, State: "active"},
			{Engine: "log", Name: "main", File: "main.lg", PageSize: 8192, Builtin: true, State: "active"},
		},
		Schemas: []MasterSchema{{
			Name:     "main",
			Defaults: map[string]string{"nemo": "main", "json": "main", "fifo": "main", "log": "main"},
		}},
	}
}

func loadMaster(dir string, opts OpenOptions) (*masterCatalog, error) {
	path := masterPath(dir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			m := defaultMaster(opts)
			if opts.ReadOnly {
				return m, nil
			}
			if err := saveMaster(path, m); err != nil {
				return nil, err
			}
			return m, nil
		}
		return nil, err
	}
	var m masterCatalog
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("master.ms: %w", err)
	}
	if m.Version != masterFormatVersion {
		return nil, fmt.Errorf("master.ms: unsupported version %d", m.Version)
	}
	return &m, nil
}

func saveMaster(path string, m *masterCatalog) error {
	if m == nil {
		return fmt.Errorf("master catalog is nil")
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// MasterSpaces returns the logical tablespace registry.
func (d *DB) MasterSpaces() []MasterSpace {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	out := append([]MasterSpace(nil), d.master.Spaces...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Engine != out[j].Engine {
			return out[i].Engine < out[j].Engine
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// MasterSchemas returns the logical schemas and their per-engine defaults.
func (d *DB) MasterSchemas() []MasterSchema {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	out := make([]MasterSchema, len(d.master.Schemas))
	for i, s := range d.master.Schemas {
		out[i] = MasterSchema{Name: s.Name, Defaults: map[string]string{}}
		for k, v := range s.Defaults {
			out[i].Defaults[k] = v
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// masterSaveLocked must be called with masterMu held.
func (d *DB) masterSaveLocked() error {
	if d.readOnly {
		return wrapError(ErrorReadOnly, ErrReadOnly, "master catalog is read-only")
	}
	return saveMaster(masterPath(d.dir), d.master)
}
