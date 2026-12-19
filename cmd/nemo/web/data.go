// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

// Spaces returns the master spaces, external spaces and KV space for the
// /ui/space management page.
func (s *Server) Spaces() ([]spaceView, []archiveView, error) {
	spaces := s.cfg.DB.MasterSpaces()
	schemas := s.cfg.DB.MasterSchemas()
	tables := s.cfg.DB.MasterTables()
	external := s.cfg.DB.ExternalSpaces()
	out := make([]spaceView, 0, len(spaces)+len(external))
	for _, sp := range spaces {
		v := spaceView{Engine: sp.Engine, Name: sp.Name, File: sp.File, PageSize: sp.PageSize, State: sp.State}
		for _, sc := range schemas {
			if sc.Defaults[sp.Engine] == sp.Name {
				v.Schemas = append(v.Schemas, sc.Name)
			}
		}
		for _, t := range tables {
			if t.Engine == sp.Engine && t.Space == sp.Name {
				v.Tables++
			}
		}
		v.Size = HumanBytes(s.cfg.DB.SpaceFileSize(sp.Engine, sp.Name))
		out = append(out, v)
	}
	for _, sp := range external {
		v := spaceView{Engine: sp.Engine, Name: sp.Name, File: sp.File, PageSize: sp.PageSize, State: sp.State, Schemas: []string{sp.Name}, Size: "read-only", External: true}
		out = append(out, v)
	}
	if defs := s.cfg.DB.KVTableDefs(); len(defs) > 0 {
		size := "0 B"
		if fi, err := os.Stat(filepath.Join(s.cfg.Dir, "main.kv")); err == nil {
			size = HumanBytes(fi.Size())
		}
		out = append(out, spaceView{Engine: "kv", Name: "main", File: "main.kv", State: "active", Tables: len(defs), Size: size})
	}
	var archives []archiveView
	for _, a := range s.cfg.DB.LogArchives("") {
		cutoff := "-"
		if a.Cutoff > 0 {
			cutoff = time.Unix(0, a.Cutoff).Format("2006-01-02 15:04")
		}
		archives = append(archives, archiveView{Source: a.Source, Archive: a.Archive, Space: a.Space, File: a.File, Cutoff: cutoff})
	}
	return out, archives, nil
}

// FindTable resolves a table by schema/name across all schemas, returning the
// schema it belongs to and the matching table summary.
func (s *Server) FindTable(schemaName, name string) (*schemaView, *tableSummary) {
	schemas, _, err := s.schemas()
	if err != nil {
		return nil, nil
	}
	lookup := name
	if schemaName != "" && schemaName != "main" {
		lookup = schemaName + "." + name
	}
	for i := range schemas {
		sv := &schemas[i]
		if schemaName != "" && sv.Name != schemaName {
			continue
		}
		for j := range sv.Tables {
			t := &sv.Tables[j]
			if strings.EqualFold(t.FullName, lookup) || (schemaName == "main" && strings.EqualFold(t.Name, lookup)) {
				return sv, t
			}
		}
	}
	return nil, nil
}

// Enums returns all global enum types.
func (s *Server) Enums() ([]engine.EnumInfo, error) {
	cat, err := s.cfg.DB.Catalog(context.Background())
	if err != nil {
		return nil, err
	}
	return cat.Enums, nil
}

// FolderEntries lists one directory under the DocRoot (database directory).
// The path is already validated by CleanFolderPath.
func (s *Server) FolderEntries(rel string) ([]folderView, string, string, error) {
	full := filepath.Join(s.cfg.Dir, filepath.FromSlash(rel))
	entries, err := os.ReadDir(full)
	if err != nil {
		return nil, "", "", err
	}
	parent := ""
	if rel != "" {
		parent = path.Dir(rel)
		if parent == "." {
			parent = ""
		}
	}
	out := make([]folderView, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		entryPath := e.Name()
		if rel != "" {
			entryPath = rel + "/" + e.Name()
		}
		item := folderView{Name: e.Name(), Path: entryPath, Dir: e.IsDir(), ModTime: info.ModTime().Format("2006-01-02 15:04")}
		if e.IsDir() {
			item.Icon = "fa-folder"
			item.Size = "-"
		} else {
			item.Ext = filepath.Ext(e.Name())
			item.Icon = FileIcon(e.Name())
			item.Size = HumanBytes(info.Size())
		}
		out = append(out, item)
	}
	return out, rel, parent, nil
}
