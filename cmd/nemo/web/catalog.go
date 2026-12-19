// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"fmt"
	"strings"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

type schemaView struct {
	Name      string
	External  bool
	Tables    []tableSummary
	Enums     []engine.EnumInfo
	Sequences []engine.SequenceInfo
	Spaces    []spaceUseView
}

// spaceUseView is one engine/space pair relevant to a schema: a configured
// default and/or a space that already holds tables.
type spaceUseView struct {
	Engine  string
	Space   string
	Default bool
	Tables  int
}

type tableSummary struct {
	Name        string
	FullName    string
	Columns     []engine.ColumnInfo
	External    bool
	Engine      string
	Space       string
	Comment     string
	JSONIndexes []engine.JSONIndexInfo
}

type tableView struct {
	tableSummary
	Rows             [][]string
	Total            int
	Offset           int
	Prev             int
	Next             int
	HasPrev, HasNext bool
}

type queryResult struct {
	Columns  []string
	Rows     [][]string
	Affected int64
}

type folderView struct {
	Name, Path, Ext, Size, ModTime, Icon string
	Dir                                  bool
}

// archiveView is one master log_archives record on the space page.
type archiveView struct {
	Source  string
	Archive string
	Space   string
	File    string
	Cutoff  string
}

type spaceView struct {
	Engine   string
	Name     string
	File     string
	PageSize int
	State    string
	Schemas  []string
	Tables   int
	Size     string
	External bool
}

func (s *Server) schemas() ([]schemaView, int, error) {
	cat, err := s.cfg.DB.Catalog(context.Background())
	if err != nil {
		return nil, 0, err
	}
	external := make(map[string]bool, len(cat.ExternalSchemas))
	for _, name := range cat.ExternalSchemas {
		external[name] = true
	}
	byName := make(map[string]*schemaView, len(cat.Schemas))
	for _, name := range cat.Schemas {
		byName[name] = &schemaView{Name: name, External: external[name]}
	}
	for _, t := range cat.Tables {
		schema := "main"
		if i := strings.IndexByte(t.Name, '.'); i > 0 {
			schema = t.Name[:i]
		}
		v := byName[schema]
		if v == nil {
			v = &schemaView{Name: schema}
			byName[schema] = v
		}
		base := t.Name
		if i := strings.IndexByte(base, '.'); i > 0 {
			base = base[i+1:]
		}
		space := t.Space
		if space == "" {
			space = schema
		}
		v.Tables = append(v.Tables, tableSummary{Name: base, FullName: t.Name, Columns: t.Columns, External: t.External, Engine: "nemo", Space: space, Comment: t.Comment})
	}
	// JSON collections share the schema.name convention; prototype fields are
	// projected as columns and `$` is the full document.
	jsonCols, err := s.cfg.DB.JSONCollections()
	if err != nil {
		return nil, 0, err
	}
	for _, c := range jsonCols {
		schema, base := "main", c.Name
		if i := strings.IndexByte(c.Name, '.'); i > 0 {
			schema, base = c.Name[:i], c.Name[i+1:]
		}
		v := byName[schema]
		if v == nil {
			v = &schemaView{Name: schema}
			byName[schema] = v
		}
		cols := make([]engine.ColumnInfo, 0, len(c.Def.Fields)+1)
		for _, f := range c.Def.Fields {
			cols = append(cols, jsonFieldColumn(f))
		}
		cols = append(cols, engine.ColumnInfo{Name: "$", Type: "JSONB", Nullable: true})
		v.Tables = append(v.Tables, tableSummary{Name: base, FullName: c.Name, Columns: cols, Engine: "json", Space: c.Space, Comment: c.Def.Comment, JSONIndexes: c.Indexes})
	}
	// FIFO queues also belong to main.
	fifoQueues, err := s.cfg.DB.FIFOQueues()
	if err != nil {
		return nil, 0, err
	}
	for _, q := range fifoQueues {
		v := byName["main"]
		if v == nil {
			v = &schemaView{Name: "main"}
			byName["main"] = v
		}
		comment := fmt.Sprintf("FIFO 容量 %d 条，delay %d 秒，lease %d 秒，retry %d，%s",
			q.Capacity, q.DelaySeconds, q.LeaseSeconds, q.Retry, q.FailAction)
		v.Tables = append(v.Tables, tableSummary{Name: q.Name, FullName: q.Name, Columns: q.Columns, Engine: "fifo", Space: q.Space, Comment: comment})
	}
	// LOG tables (including archives) are attached to main.
	logTables, err := s.cfg.DB.LogTables()
	if err != nil {
		return nil, 0, err
	}
	for _, l := range logTables {
		schema, base := "main", l.Name
		if i := strings.IndexByte(l.Name, '.'); i > 0 {
			schema, base = l.Name[:i], l.Name[i+1:]
		}
		v := byName[schema]
		if v == nil {
			v = &schemaView{Name: schema}
			byName[schema] = v
		}
		comment := fmt.Sprintf("LOG 表：%d 行 / %d 段，SEGMENT %d 行", l.Rows, l.Segments, l.SegmentRows)
		v.Tables = append(v.Tables, tableSummary{Name: base, FullName: l.Name, Columns: logColumnInfos(l.Columns), Engine: "log", Space: "main", Comment: comment})
	}
	// KV tables share main.kv but are separate modeled tables.
	for _, d := range s.cfg.DB.KVTableDefs() {
		v := byName[d.Schema]
		if v == nil {
			v = &schemaView{Name: d.Schema}
			byName[d.Schema] = v
		}
		cols := make([]engine.ColumnInfo, 0, len(d.Columns)+3)
		cols = append(cols, engine.ColumnInfo{Name: "__key", Type: "TEXT", Nullable: false})
		cols = append(cols, engine.ColumnInfo{Name: "__val", Type: "DICT", Nullable: true})
		cols = append(cols, engine.ColumnInfo{Name: "__ttl", Type: "TIMESTAMP", Nullable: true})
		for _, c := range d.Columns {
			cols = append(cols, engine.ColumnInfo{Name: c.Name, Type: c.Type.Name(), Nullable: c.Nullable, Length: c.Length})
		}
		name := d.Name
		if d.Schema != "main" {
			name = d.Schema + "." + d.Name
		}
		v.Tables = append(v.Tables, tableSummary{Name: d.Name, FullName: name, Columns: cols, Engine: "kv", Space: "main", Comment: "KV table"})
	}
	out := make([]schemaView, 0, len(byName))
	for _, v := range byName {
		out = append(out, *v)
	}
	defaults := make(map[string]map[string]string)
	for _, ms := range s.cfg.DB.MasterSchemas() {
		defaults[ms.Name] = ms.Defaults
	}
	for i := range out {
		out[i].Spaces = schemaSpaces(out[i], defaults[out[i].Name])
		sortSchemas(&out[i])
		if out[i].Name == "main" {
			out[i].Enums = cat.Enums
			out[i].Sequences = cat.Sequences
		}
	}
	sortSchemaList(out)
	return out, len(cat.Tables) + len(jsonCols) + len(fifoQueues) + len(logTables) + len(s.cfg.DB.KVTableDefs()), nil
}

// Schemas exposes the catalog view to /ui and /api subpackages.
func (s *Server) Schemas() ([]schemaView, int, error) { return s.schemas() }

// Sequences returns all sequences in the catalog.
func (s *Server) Sequences() ([]engine.SequenceInfo, error) {
	cat, err := s.cfg.DB.Catalog(context.Background())
	if err != nil {
		return nil, err
	}
	return cat.Sequences, nil
}

// tablePageRows fetches one page of rows. JSON collections use SQL LIMIT/OFFSET
// so large collections are never materialised in full.
func (s *Server) tablePageRows(ctx context.Context, t *tableSummary, offset, limit int) ([][]string, int, error) {
	if t.Engine == "kv" {
		for _, def := range s.cfg.DB.KVTableDefs() {
			name := def.Name
			if def.Schema != "main" {
				name = def.Schema + "." + def.Name
			}
			if name != t.FullName {
				continue
			}
			st, err := s.cfg.DB.KVTableStore()
			if err != nil {
				return nil, 0, err
			}
			rows, err := st.Scan(def, "", 0)
			if err != nil {
				return nil, 0, err
			}
			total := len(rows)
			if offset > total {
				offset = total
			}
			end := offset + limit
			if end > total {
				end = total
			}
			out := make([][]string, 0, end-offset)
			for _, row := range rows[offset:end] {
				vals := make([]string, 0, len(row.Values)+3)
				vals = append(vals, row.Key)
				val := engine.Value{Kind: engine.TypeDict, Extra: map[string]engine.Value{}}
				for i, c := range def.Columns {
					val.Extra.(map[string]engine.Value)[c.Name] = row.Values[i]
				}
				vals = append(vals, val.String())
				if row.ExpireAt == 0 {
					vals = append(vals, "NULL")
				} else {
					vals = append(vals, time.Unix(0, row.ExpireAt).Format("2006-01-02 15:04:05"))
				}
				for _, v := range row.Values {
					if v.IsNull() {
						vals = append(vals, "NULL")
					} else {
						vals = append(vals, s.cfg.DB.DisplayString(v))
					}
				}
				out = append(out, vals)
			}
			return out, total, nil
		}
		return nil, 0, fmt.Errorf("KV table %q not found", t.FullName)
	}
	if t.Engine == "log" {
		cols := make([]string, len(t.Columns))
		for i, c := range t.Columns {
			cols[i] = QuoteSQLName(c.Name)
		}
		sel := strings.Join(cols, ", ")
		rs, err := s.cfg.DB.Query(ctx, fmt.Sprintf("SELECT %s FROM %s ORDER BY __seq LIMIT %d OFFSET %d", sel, QuoteSQLName(t.FullName), limit, offset), nil)
		if err != nil {
			return nil, 0, err
		}
		rows := make([][]string, 0, len(rs.Rows))
		for _, row := range rs.Rows {
			cells := make([]string, len(row))
			for i, v := range row {
				if v.IsNull() {
					cells[i] = "NULL"
				} else {
					cells[i] = s.cfg.DB.DisplayString(v)
				}
			}
			rows = append(rows, cells)
		}
		countRS, err := s.cfg.DB.Query(ctx, "SELECT count(*) FROM "+QuoteSQLName(t.FullName), nil)
		if err != nil {
			return nil, 0, err
		}
		var total int
		if len(countRS.Rows) > 0 && len(countRS.Rows[0]) > 0 {
			total = int(countRS.Rows[0][0].I)
		}
		return rows, total, nil
	}
	if t.Engine == "json" {
		sc, total, err := s.cfg.DB.JSONTablePage(ctx, t.FullName, offset, limit)
		if err != nil {
			return nil, 0, err
		}
		defer sc.Close()
		rows := make([][]string, 0, limit)
		for {
			row, err := sc.Next()
			if err != nil {
				break
			}
			cells := make([]string, len(row))
			for i, v := range row {
				if v.IsNull() {
					cells[i] = "NULL"
				} else {
					cells[i] = s.cfg.DB.DisplayString(v)
				}
			}
			rows = append(rows, cells)
		}
		return rows, total, nil
	}
	sc, err := s.cfg.DB.Scan(ctx, t.FullName)
	if err != nil {
		return nil, 0, err
	}
	defer sc.Close()
	var all [][]string
	for {
		row, err := sc.Next()
		if err != nil {
			break
		}
		cells := make([]string, len(row))
		for i, v := range row {
			if v.IsNull() {
				cells[i] = "NULL"
			} else {
				cells[i] = s.cfg.DB.DisplayString(v)
			}
		}
		all = append(all, cells)
	}
	total := len(all)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return all[offset:end], total, nil
}

// TablePageRows exposes one page of table data to subpackages.
func (s *Server) TablePageRows(ctx context.Context, t *tableSummary, offset, limit int) ([][]string, int, error) {
	return s.tablePageRows(ctx, t, offset, limit)
}

// NewTableView wraps a table summary for the structure-only detail page.
func NewTableView(t tableSummary) *tableView {
	return &tableView{tableSummary: t}
}

// ---- metadata projections ----

func jsonFieldColumn(f engine.JSONFieldDef) engine.ColumnInfo {
	typ := f.Spec
	if typ == "" {
		if f.ObjectArray || len(f.Children) > 0 {
			typ = "JSONB"
		} else {
			typ = f.Type.Name()
			if f.Type == engine.TypeEnum && f.EnumName != "" {
				typ = f.EnumName
			}
		}
	}
	return engine.ColumnInfo{Name: f.Name, Type: typ, Length: f.Length, Nullable: !f.Required, PrimaryKey: f.Key, Comment: f.Comment}
}

func logColumnInfos(cols []engine.Column) []engine.ColumnInfo {
	out := make([]engine.ColumnInfo, len(cols))
	for i, c := range cols {
		info := engine.ColumnInfo{
			Name: c.Name, Type: c.Type.String(), Nullable: c.Nullable,
			PrimaryKey: c.PrimaryKey, Unique: c.Unique,
			AutoIncrement: c.AutoIncrement, HasDefault: c.HasDefault,
			Length: c.Length, Comment: c.Comment, EnumName: c.EnumName,
			CaseMode: c.CaseMode,
		}
		if c.HasDefault {
			info.Default = c.Default.String()
		}
		out[i] = info
	}
	return out
}

func schemaSpaces(v schemaView, defaults map[string]string) []spaceUseView {
	type key struct{ engine, space string }
	counts := map[key]int{}
	for _, t := range v.Tables {
		engineName := t.Engine
		if t.External {
			engineName = "sqlite"
		}
		space := t.Space
		if space == "" {
			space = v.Name
		}
		counts[key{engineName, space}]++
	}
	seen := map[key]bool{}
	var out []spaceUseView
	for engineName, space := range defaults {
		if space == "" {
			continue
		}
		k := key{engineName, space}
		seen[k] = true
		out = append(out, spaceUseView{Engine: engineName, Space: space, Default: true, Tables: counts[k]})
	}
	for k, n := range counts {
		if seen[k] || n == 0 {
			continue
		}
		out = append(out, spaceUseView{Engine: k.engine, Space: k.space, Tables: n})
	}
	sortSpaces(out)
	return out
}
