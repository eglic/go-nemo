// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
)

// ColumnInfo is a catalog snapshot of one column.
type ColumnInfo struct {
	Name          string
	Type          string
	Nullable      bool
	PrimaryKey    bool
	Unique        bool
	AutoIncrement bool
	HasDefault    bool
	Default       string
	Length        int
	Comment       string
	EnumName      string
	CaseMode      string
	// ElemType is the ARRAY element subtype name (empty for non-array columns).
	ElemType string
}

// TableInfo is a catalog snapshot of one table.
type TableInfo struct {
	Name         string
	Space        string
	Columns      []ColumnInfo
	External     bool
	Comment      string
	PrimaryKey   []string
	UniqueGroups [][]string
}

// IndexInfo describes a declared index.
type IndexInfo struct {
	Name    string
	Table   string
	Column  string
	Columns []string
	Unique  bool
}

// SequenceInfo describes a sequence.
type SequenceInfo struct {
	Name        string
	CurrentVal  int64
	StartWith   int64
	IncrementBy int64
	MinVal      int64
	MaxVal      int64
	IsCycle     bool
	IsCalled    bool
}

// Catalog is an immutable snapshot of database metadata.
type Catalog struct {
	Schemas         []string
	ExternalSchemas []string
	Tables          []TableInfo
	Views           map[string]string
	Indexes         []IndexInfo
	Sequences       []SequenceInfo
	Enums           []EnumInfo
}

type EnumInfo struct {
	Name     string
	CaseMode string
	Comment  string
	Values   []EnumValueInfo
}

// EnumValueInfo is one enum label and its optional comment.
type EnumValueInfo struct {
	Value   string
	Comment string
}

// JSONIndexInfo describes one JSON path index.
type JSONIndexInfo struct {
	Name string
	Path string
}

// JSONCollectionInfo is a snapshot of one JSON collection.
type JSONCollectionInfo struct {
	Name      string
	Space     string
	Prototype string
	Def       JSONTableDef
	Indexes   []JSONIndexInfo
}

// Path returns the database directory.
func (d *DB) Path() string { return d.dir }

// Catalog returns a deep snapshot of all metadata. Callers may freely mutate
// the returned value without affecting the database.
func (d *DB) Catalog(ctx context.Context) (Catalog, error) {
	if err := ctx.Err(); err != nil {
		return Catalog{}, wrapError(ErrorCancelled, ErrCancelled, "%v", err)
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	c := Catalog{
		Schemas:         make([]string, 0, len(d.schemas)),
		ExternalSchemas: make([]string, 0, len(d.externalSchemas)),
		Views:           make(map[string]string, len(d.views)),
		Indexes:         make([]IndexInfo, 0, len(d.indexes)),
		Sequences:       make([]SequenceInfo, 0, len(d.sequences)),
	}
	for name := range d.schemas {
		c.Schemas = append(c.Schemas, name)
	}
	for name := range d.externalSchemas {
		c.ExternalSchemas = append(c.ExternalSchemas, name)
	}
	for name, sql := range d.views {
		c.Views[name] = sql
	}
	for name, e := range d.enums {
		info := EnumInfo{Name: name, CaseMode: e.CaseMode, Comment: e.Comment, Values: make([]EnumValueInfo, 0, len(e.Values))}
		for i, v := range e.Values {
			comment := ""
			if i < len(e.Comments) {
				comment = e.Comments[i]
			}
			info.Values = append(info.Values, EnumValueInfo{Value: v, Comment: comment})
		}
		c.Enums = append(c.Enums, info)
	}
	for name, idx := range d.indexes {
		if strings.HasPrefix(name, hiddenUniquePrefix) {
			continue
		}
		cols := idx.columns()
		c.Indexes = append(c.Indexes, IndexInfo{Name: idx.Name, Table: idx.Table, Column: idx.Column, Columns: append([]string(nil), cols...), Unique: idx.Unique})
	}
	for _, seq := range d.sequences {
		c.Sequences = append(c.Sequences, SequenceInfo{
			Name: seq.Name, CurrentVal: seq.CurrentVal, StartWith: seq.StartWith,
			IncrementBy: seq.IncrementBy, MinVal: seq.MinVal, MaxVal: seq.MaxVal,
			IsCycle: seq.IsCycle, IsCalled: seq.IsCalled,
		})
	}
	names := make([]string, 0, len(d.tables))
	for name := range d.tables {
		names = append(names, name)
	}
	sortStrings(names)
	for _, name := range names {
		t := d.tables[name]
		t.mu.RLock()
		info := TableInfo{Name: name, Space: d.masterSpaceName("nemo", t.SpaceID), External: t.External, Comment: t.Comment,
			PrimaryKey: append([]string(nil), t.PrimaryKey...), UniqueGroups: append([][]string(nil), t.UniqueGroups...),
			Columns: make([]ColumnInfo, 0, len(t.Cols))}
		for _, col := range t.Cols {
			info.Columns = append(info.Columns, ColumnInfo{
				Name: col.Name, Type: col.Type.String(), Nullable: col.Nullable,
				PrimaryKey: col.PrimaryKey, Unique: col.Unique,
				AutoIncrement: col.AutoIncrement, HasDefault: col.HasDefault,
				Default: col.Default.String(), Length: col.Length, Comment: col.Comment, EnumName: col.EnumName, CaseMode: col.CaseMode,
				ElemType: arrayElemName(col),
			})
		}
		t.mu.RUnlock()
		c.Tables = append(c.Tables, info)
	}
	sortStrings(c.Schemas)
	sortStrings(c.ExternalSchemas)
	sort.Slice(c.Enums, func(i, j int) bool { return c.Enums[i].Name < c.Enums[j].Name })
	return c, nil
}

// arrayElemName renders the declared ARRAY element subtype, or "".
func arrayElemName(c Column) string {
	if c.ElemType == TypeInvalid || c.ElemType == TypeNull {
		return ""
	}
	return c.ElemType.Name()
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// Scanner yields deep copies of committed rows. It is safe to retain a Row
// after Next returns: neither the slice nor its values alias engine state.
type Scanner struct {
	ctx  context.Context
	cols []Column
	rows []Row
	pos  int
}

func (s *Scanner) Columns() []string {
	out := make([]string, len(s.cols))
	for i, c := range s.cols {
		out[i] = c.Name
	}
	return out
}

func (s *Scanner) Next() (Row, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, wrapError(ErrorCancelled, ErrCancelled, "%v", err)
	}
	if s.pos >= len(s.rows) {
		return nil, io.EOF
	}
	row := s.rows[s.pos]
	s.pos++
	return row, nil
}

func (s *Scanner) Close() error {
	s.rows = nil
	return nil
}

// Scan opens a streaming scan over one table. All rows are deep-copied up
// front so the iterator never exposes internal mutable slices.
func (d *DB) Scan(ctx context.Context, name string) (*Scanner, error) {
	if err := ctx.Err(); err != nil {
		return nil, wrapError(ErrorCancelled, ErrCancelled, "%v", err)
	}
	// readTable resolves NEMO tables, views and JSON collections alike; hidden
	// engine columns (JSON __id/__version) are excluded from the scan.
	t, err := d.readTable(name, nil)
	if err != nil {
		return nil, err
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	visible := make([]int, 0, len(t.Cols))
	cols := make([]Column, 0, len(t.Cols))
	for i, c := range t.Cols {
		if c.Hidden {
			continue
		}
		visible = append(visible, i)
		cols = append(cols, c)
	}
	rows := make([]Row, 0, len(t.Rows))
	for i := range t.Rows {
		if !isRowVisible(t.Flags, i) {
			continue
		}
		row, err := t.rowAt(i)
		if err != nil {
			return nil, err
		}
		out := make(Row, 0, len(visible))
		for _, idx := range visible {
			if idx < len(row) {
				out = append(out, cloneValue(row[idx]))
			} else {
				out = append(out, NullValue())
			}
		}
		rows = append(rows, out)
	}
	return &Scanner{ctx: ctx, cols: cols, rows: rows}, nil
}

// InsertRows inserts a batch atomically. Either every row is inserted or
// none is; column names are matched case-insensitively.
func (d *DB) InsertRows(ctx context.Context, table string, cols []string, rows []Row) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, wrapError(ErrorCancelled, ErrCancelled, "%v", err)
	}
	if len(rows) == 0 {
		return Result{}, nil
	}
	s := &xinsert{Table: table, Cols: append([]string(nil), cols...)}
	for _, row := range rows {
		values := make([]xexpr, len(row))
		for i, v := range row {
			values[i] = &litExpr{V: v}
		}
		s.Values = append(s.Values, values)
	}
	return d.insertX(s, nil, nil)
}

// SplitStatements splits a SQL script into individual statements, honouring
// quoted strings, quoted identifiers, line/block comments and dollar quotes.
// Trailing semicolons are removed and empty fragments are skipped.
func SplitStatements(sql string) ([]string, error) {
	var out []string
	var b strings.Builder
	runes := []rune(sql)
	flush := func() {
		s := strings.TrimSpace(b.String())
		b.Reset()
		if s != "" {
			out = append(out, s)
		}
	}
	for i := 0; i < len(runes); {
		r := runes[i]
		switch {
		case r == '\'' || r == '"' || r == '`':
			quote := r
			b.WriteRune(r)
			i++
			for i < len(runes) {
				b.WriteRune(runes[i])
				if runes[i] == quote {
					if i+1 < len(runes) && runes[i+1] == quote {
						b.WriteRune(runes[i+1])
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
		case r == '-' && i+1 < len(runes) && runes[i+1] == '-':
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
		case r == '/' && i+1 < len(runes) && runes[i+1] == '*':
			i += 2
			for i+1 < len(runes) && !(runes[i] == '*' && runes[i+1] == '/') {
				i++
			}
			if i+1 >= len(runes) {
				return nil, fmt.Errorf("unterminated block comment")
			}
			i += 2
		case r == '$':
			end := i + 1
			for end < len(runes) && (runes[end] == '_' || isAlphaNum(runes[end])) {
				end++
			}
			if end < len(runes) && runes[end] == '$' {
				tag := string(runes[i : end+1])
				j := end + 1
				for j < len(runes) && string(runes[j:j+len(tag)]) != tag {
					j++
				}
				if j+len(tag) > len(runes) {
					return nil, fmt.Errorf("unterminated dollar quote %s", tag)
				}
				b.WriteString(string(runes[i : j+len(tag)]))
				i = j + len(tag)
			} else {
				b.WriteRune(r)
				i++
			}
		case r == ';':
			flush()
			i++
		default:
			b.WriteRune(r)
			i++
		}
	}
	flush()
	return out, nil
}

func isAlphaNum(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}
