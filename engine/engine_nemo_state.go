// SPDX-License-Identifier: MIT

package engine

// NST1 / NCAT1 payload codecs mirroring nemo::api::state_storage and
// nemo::catalog::CatalogSerializer.

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
)

const (
	schemaSeqPrefix      = "__nemo_schema__"
	tableSchemaSeqPrefix = "__nemo_table_schema__"
)

var (
	stateMagic       = [8]byte{'N', 'E', 'M', 'O', 'S', 'T', 'A', '1'}
	pageStateMagic   = [4]byte{'N', 'S', 'T', '1'}
	catalogMagic     = [8]byte{'N', 'E', 'M', 'O', 'C', 'A', 'T', '1'}
	pageCatalogMagic = [4]byte{'N', 'C', 'A', 'T'}
)

const (
	stateFormatVersion = 12
	catalogVersion     = 2
)

// binWriter mirrors state_storage::Writer.
type binWriter struct{ b []byte }

func (w *binWriter) u8(v uint8)   { w.b = append(w.b, v) }
func (w *binWriter) u16(v uint16) { w.b = binary.LittleEndian.AppendUint16(w.b, v) }
func (w *binWriter) u32(v uint32) { w.b = binary.LittleEndian.AppendUint32(w.b, v) }
func (w *binWriter) u64(v uint64) { w.b = binary.LittleEndian.AppendUint64(w.b, v) }
func (w *binWriter) i64(v int64)  { w.u64(uint64(v)) }
func (w *binWriter) raw(b []byte) { w.b = append(w.b, b...) }

func (w *binWriter) str(s string) {
	w.u32(uint32(len(s)))
	w.raw([]byte(s))
}

func (w *binWriter) value(v Value) error {
	w.u16(uint16(v.Kind))
	if v.IsNull() {
		w.u8(1)
		w.u32(0)
		return nil
	}
	b, err := serializeValue(v)
	if err != nil {
		return err
	}
	w.u8(0)
	w.u32(uint32(len(b)))
	w.raw(b)
	return nil
}

func (w *binWriter) recordID(id RecordID) {
	w.u64(id.Page)
	w.u32(id.Slot)
}

// binReader mirrors state_storage::Reader.
type binReader struct {
	b   []byte
	off int
}

func (r *binReader) need(n int) error {
	if n < 0 || r.off+n > len(r.b) {
		return fmt.Errorf("truncated binary payload")
	}
	return nil
}

func (r *binReader) u8() uint8 {
	if r.need(1) != nil {
		return 0
	}
	v := r.b[r.off]
	r.off++
	return v
}

func (r *binReader) u16() uint16 {
	if r.need(2) != nil {
		return 0
	}
	v := binary.LittleEndian.Uint16(r.b[r.off:])
	r.off += 2
	return v
}

func (r *binReader) u32() uint32 {
	if r.need(4) != nil {
		return 0
	}
	v := binary.LittleEndian.Uint32(r.b[r.off:])
	r.off += 4
	return v
}

func (r *binReader) u64() uint64 {
	if r.need(8) != nil {
		return 0
	}
	v := binary.LittleEndian.Uint64(r.b[r.off:])
	r.off += 8
	return v
}

func (r *binReader) i64() int64  { return int64(r.u64()) }
func (r *binReader) empty() bool { return r.off == len(r.b) }

func (r *binReader) str() (string, error) {
	n := r.u32()
	if err := r.need(int(n)); err != nil {
		return "", err
	}
	s := string(r.b[r.off : r.off+int(n)])
	r.off += int(n)
	return s, nil
}

func (r *binReader) value() (Value, error) {
	t := Type(r.u16())
	nullMarker := r.u8()
	n := r.u32()
	if err := r.need(int(n)); err != nil {
		return NullValue(), err
	}
	payload := r.b[r.off : r.off+int(n)]
	r.off += int(n)
	if nullMarker > 1 || t >= TypeInvalid {
		return NullValue(), fmt.Errorf("invalid state value header")
	}
	if nullMarker != 0 {
		if n != 0 {
			return NullValue(), fmt.Errorf("null state value has payload")
		}
		return TypedNull(t), nil
	}
	return deserializeValue(payload, t)
}

func (r *binReader) recordID() (RecordID, error) {
	page, slot := r.u64(), r.u32()
	if !validPageID(page) || slot == 0xffffffff {
		return RecordID{}, fmt.Errorf("invalid record identifier")
	}
	return RecordID{Page: page, Slot: slot}, nil
}

// Sequence mirrors nemo::api::Sequence.
type Sequence struct {
	Name        string
	CurrentVal  int64
	StartWith   int64
	IncrementBy int64
	MinVal      int64
	MaxVal      int64
	IsCycle     bool
	IsCalled    bool
}

// IndexMeta mirrors nemo::api::InMemoryIndex metadata.
type IndexMeta struct {
	Name    string
	Table   string
	Column  string   // single-column spelling (kept for compatibility)
	Columns []string // composite index columns in key order
	Unique  bool
	// RootPage is the on-disk B+ tree root. It is serialized in the state
	// payload with the index metadata.
	RootPage uint64
}

func bareTableName(name string) string {
	if i := strings.IndexByte(name, '.'); i >= 0 {
		return name[i+1:]
	}
	return name
}

func isReservedSequenceName(name string) bool {
	return strings.HasPrefix(name, schemaSeqPrefix) || strings.HasPrefix(name, tableSchemaSeqPrefix)
}

func schemaNameForID(id uint32, schemas map[string]uint32) string {
	names := sortedKeys(schemas)
	sort.Slice(names, func(i, j int) bool { return schemas[names[i]] < schemas[names[j]] })
	for _, name := range names {
		if schemas[name] == id {
			return name
		}
	}
	return ""
}

func internalTableName(bare string, schemas map[string]uint32, tableSchemas map[string]uint32) string {
	id, ok := tableSchemas[bare]
	if !ok || id == 1 {
		return bare
	}
	if schema := schemaNameForID(id, schemas); schema != "" {
		return schema + "." + bare
	}
	return bare
}

func tableSchemaEntries(tables map[string]*Table, schemas map[string]uint32) map[string]uint32 {
	entries := make(map[string]uint32, len(tables))
	for name := range tables {
		schemaID, _ := resolveCatalogName(name, schemas)
		entries[bareTableName(name)] = schemaID
	}
	return entries
}

// serializeStatePayload writes the default space's NST1 payload.
func serializeStatePayload(d *DB) ([]byte, error) {
	return serializeSpaceState(d, d.nemo, nil)
}

// serializeStatePayloadWith writes the default space's payload using
// optional commit overlays.
func serializeStatePayloadWith(d *DB, overrides map[string]*Table) ([]byte, error) {
	return serializeSpaceState(d, d.nemo, overrides)
}

// serializeSpaceState writes one space's NST1 payload. Only the default
// space carries the database-wide sections (sequences, views, schemas, enums,
// salt); every space writes its own tables, indexes and constraints keyed by
// the master-assigned object id.
func serializeSpaceState(d *DB, ns *nemoSpace, overrides map[string]*Table) ([]byte, error) {
	globals := ns == d.nemo
	w := &binWriter{}
	w.raw(stateMagic[:])
	w.u32(stateFormatVersion)

	seqNames := make([]string, 0, len(d.sequences))
	for name := range d.sequences {
		if !isReservedSequenceName(name) {
			seqNames = append(seqNames, name)
		}
	}
	sort.Strings(seqNames)
	schemaNames := sortedKeys(d.schemas)
	schemaNames = filterStrings(schemaNames, func(name string) bool { return !d.externalSchemas[name] })
	tableSchemas := tableSchemaEntries(d.tables, d.schemas)
	for name := range tableSchemas {
		if d.externalSchemas[name] {
			delete(tableSchemas, name)
		}
	}
	tableSchemaNames := sortedKeys(tableSchemas)
	if !globals {
		seqNames, schemaNames, tableSchemaNames = nil, nil, nil
	}
	w.u32(uint32(len(seqNames) + len(schemaNames) + len(tableSchemaNames)))
	for _, name := range seqNames {
		s := d.sequences[name]
		w.str(s.Name)
		w.i64(s.CurrentVal)
		w.i64(s.StartWith)
		w.i64(s.IncrementBy)
		w.i64(s.MinVal)
		w.i64(s.MaxVal)
		if s.IsCycle {
			w.u8(1)
		} else {
			w.u8(0)
		}
		if s.IsCalled {
			w.u8(1)
		} else {
			w.u8(0)
		}
	}
	// Schema registry and table->schema mapping are encoded as reserved
	// sequence entries so the NST1 payload layout stays byte-identical to the
	// legacy reader's expectation. legacy indexes SQL state tables by bare name, so
	// table names are stored bare here and expanded by Go on load.
	for _, name := range schemaNames {
		w.str(schemaSeqPrefix + name)
		w.i64(int64(d.schemas[name]))
		w.i64(1)
		w.i64(1)
		w.i64(1)
		w.i64(math.MaxInt64)
		w.u8(0)
		w.u8(0)
	}
	for _, name := range tableSchemaNames {
		w.str(tableSchemaSeqPrefix + name)
		w.i64(int64(tableSchemas[name]))
		w.i64(1)
		w.i64(1)
		w.i64(1)
		w.i64(math.MaxInt64)
		w.u8(0)
		w.u8(0)
	}

	viewNames := sortedKeys(d.views)
	w.u32(uint32(len(viewNames)))
	for _, name := range viewNames {
		w.str(name)
		w.str(d.views[name])
	}

	tableNames := sortedKeys(d.tables)
	tableNames = filterStrings(tableNames, func(name string) bool {
		t := d.tables[name]
		return !t.External && t.SpaceID == ns.id
	})
	w.u32(uint32(len(tableNames)))
	for _, name := range tableNames {
		objectID := d.tables[name].ObjectID
		t := d.tables[name]
		if overlay := overrides[name]; overlay != nil {
			t = overlay
		}
		t.mu.RLock()
		w.u64(objectID)
		w.u64(t.AutoColIdx)
		w.str(t.AutoSeqName)
		w.u32(uint32(len(t.Cols)))
		for _, c := range t.Cols {
			w.str(c.Name)
			w.u32(uint32(c.Type))
			if c.Nullable {
				w.u8(1)
			} else {
				w.u8(0)
			}
			w.str(c.Name)
			if c.AutoIncrement {
				w.u8(1)
			} else {
				w.u8(0)
			}
			w.str(c.SequenceName)
			if c.PrimaryKey {
				w.u8(1)
			} else {
				w.u8(0)
			}
			if c.Unique {
				w.u8(1)
			} else {
				w.u8(0)
			}
			if c.HasDefault {
				w.u8(1)
				if err := w.value(c.Default); err != nil {
					t.mu.RUnlock()
					return nil, err
				}
			} else {
				w.u8(0)
			}
			w.u32(uint32(c.Length))
			w.u32(uint32(c.ElemType))
			w.str(c.Comment)
			w.str(c.EnumName)
			w.str(c.CaseMode)
		}
		w.u64(t.RootPage)
		// Records carry their logical row id in the record header. Open scans
		// the page chain to rebuild handles, so state stays O(schema), not O(rows).
		w.u32(0)
		w.str(t.Comment)
		w.u32(uint32(len(t.UniqueGroups)))
		for _, group := range t.UniqueGroups {
			w.u32(uint32(len(group)))
			for _, name := range group {
				w.str(name)
			}
		}
		w.u32(uint32(len(t.PrimaryKey)))
		for _, name := range t.PrimaryKey {
			w.str(name)
		}
		if t.JSON != nil {
			b, _ := json.Marshal(t.JSON)
			w.str(string(b))
		} else {
			w.str("")
		}
		t.mu.RUnlock()
	}

	indexNames := filterStrings(sortedKeys(d.indexes), func(name string) bool {
		t := d.tables[d.indexes[name].Table]
		return t != nil && !t.External && t.SpaceID == ns.id
	})
	w.u32(uint32(len(indexNames)))
	for _, name := range indexNames {
		idx := d.indexes[name]
		w.str(idx.Name)
		w.u64(d.tables[idx.Table].ObjectID)
		w.str(idx.Column)
		cols := idx.columns()
		w.u32(uint32(len(cols)))
		for _, c := range cols {
			w.str(c)
		}
		if idx.Unique {
			w.u8(1)
		} else {
			w.u8(0)
		}
		root := idx.RootPage
		if pending := d.pendingIndexRoots[name]; pending != 0 {
			root = pending
		}
		w.u64(root)
	}

	// Constraints used to live in constraints.json; v4 keeps them in the
	// state payload so DDL and CHECK/FK metadata share one WAL transaction.
	constraintTables := filterStrings(sortedKeys(d.constraints), func(name string) bool {
		t := d.tables[name]
		return t != nil && !t.External && t.SpaceID == ns.id
	})
	w.u32(uint32(len(constraintTables)))
	for _, table := range constraintTables {
		list := append([]columnConstraint(nil), d.constraints[table]...)
		sort.Slice(list, func(i, j int) bool { return list[i].Column < list[j].Column })
		w.u64(d.tables[table].ObjectID)
		w.u32(uint32(len(list)))
		for _, c := range list {
			w.str(c.Column)
			w.str(c.Check)
			w.str(c.RefTable)
			w.str(c.RefColumn)
		}
	}
	enumNames := sortedKeys(d.enums)
	if !globals {
		enumNames = nil
	}
	w.u32(uint32(len(enumNames)))
	for _, name := range enumNames {
		e := d.enums[name]
		w.str(e.Name)
		w.str(e.CaseMode)
		w.str(e.Comment)
		w.u32(e.NextCaseID)
		w.u32(uint32(len(e.Values)))
		for i, v := range e.Values {
			w.str(v)
			comment := ""
			if i < len(e.Comments) {
				comment = e.Comments[i]
			}
			w.str(comment)
			w.u32(e.IDByIndex(i))
		}
	}
	if globals {
		w.str(d.passwordSalt)
	} else {
		w.str("")
	}
	return w.b, nil
}

// deserializeSpaceState loads one space's NST1 payload. Table, index and
// constraint entries are keyed by object id; the master supplies the logical
// schema/name for every id. Rows still need to be read from their record
// identifiers by the caller.
func (d *DB) deserializeSpaceState(b []byte, ns *nemoSpace) (map[string]*Sequence, map[string]string, map[string]*Table, map[string]*IndexMeta, map[string]uint32, map[string][]columnConstraint, map[string]*EnumDef, string, error) {
	if len(b) < len(stateMagic) || string(b[:8]) != string(stateMagic[:]) {
		return nil, nil, nil, nil, nil, nil, nil, "", fmt.Errorf("invalid NEMOSTA1 magic")
	}
	r := &binReader{b: b[8:]}
	version := r.u32()
	if version != stateFormatVersion {
		return nil, nil, nil, nil, nil, nil, nil, "", fmt.Errorf("unsupported state version %d", version)
	}
	byObject := d.masterNemoTables()
	sequences := make(map[string]*Sequence)
	n := r.u32()
	for i := uint32(0); i < n; i++ {
		s := &Sequence{}
		var err error
		if s.Name, err = r.str(); err != nil {
			return nil, nil, nil, nil, nil, nil, nil, "", err
		}
		s.CurrentVal = r.i64()
		s.StartWith = r.i64()
		s.IncrementBy = r.i64()
		s.MinVal = r.i64()
		s.MaxVal = r.i64()
		s.IsCycle = r.u8() != 0
		s.IsCalled = r.u8() != 0
		sequences[s.Name] = s
	}

	schemas := map[string]uint32{"main": 1}
	tableSchemas := make(map[string]uint32)
	for name, seq := range sequences {
		switch {
		case strings.HasPrefix(name, schemaSeqPrefix):
			schema := strings.TrimPrefix(name, schemaSeqPrefix)
			if schema != "" && seq.CurrentVal > 0 {
				schemas[schema] = uint32(seq.CurrentVal)
			}
			delete(sequences, name)
		case strings.HasPrefix(name, tableSchemaSeqPrefix):
			table := strings.TrimPrefix(name, tableSchemaSeqPrefix)
			if table != "" && seq.CurrentVal > 0 {
				tableSchemas[table] = uint32(seq.CurrentVal)
			}
			delete(sequences, name)
		}
	}

	views := make(map[string]string)
	n = r.u32()
	for i := uint32(0); i < n; i++ {
		name, err := r.str()
		if err != nil {
			return nil, nil, nil, nil, nil, nil, nil, "", err
		}
		sql, err := r.str()
		if err != nil {
			return nil, nil, nil, nil, nil, nil, nil, "", err
		}
		views[name] = sql
	}

	tables := make(map[string]*Table)
	n = r.u32()
	for i := uint32(0); i < n; i++ {
		t := &Table{}
		var err error
		objectID := r.u64()
		t.AutoColIdx = r.u64()
		if t.AutoSeqName, err = r.str(); err != nil {
			return nil, nil, nil, nil, nil, nil, nil, "", err
		}
		cols := r.u32()
		for c := uint32(0); c < cols; c++ {
			col := Column{}
			if col.Name, err = r.str(); err != nil {
				return nil, nil, nil, nil, nil, nil, nil, "", err
			}
			col.Type = Type(r.u32())
			col.Nullable = r.u8() != 0
			if _, err = r.str(); err != nil { // column.table
				return nil, nil, nil, nil, nil, nil, nil, "", err
			}
			col.AutoIncrement = r.u8() != 0
			if col.SequenceName, err = r.str(); err != nil {
				return nil, nil, nil, nil, nil, nil, nil, "", err
			}
			if version >= 3 {
				col.PrimaryKey = r.u8() != 0
				col.Unique = r.u8() != 0
				col.HasDefault = r.u8() != 0
				if col.HasDefault {
					col.Default, err = r.value()
					if err != nil {
						return nil, nil, nil, nil, nil, nil, nil, "", err
					}
				}
			}
			if version >= 6 {
				col.Length = int(r.u32())
				if version >= 8 {
					col.ElemType = Type(r.u32())
				}
				if col.Comment, err = r.str(); err != nil {
					return nil, nil, nil, nil, nil, nil, nil, "", err
				}
				if col.EnumName, err = r.str(); err != nil {
					return nil, nil, nil, nil, nil, nil, nil, "", err
				}
				if col.CaseMode, err = r.str(); err != nil {
					return nil, nil, nil, nil, nil, nil, nil, "", err
				}
			}
			t.Cols = append(t.Cols, col)
		}
		if version == 1 {
			rows := r.u32()
			for j := uint32(0); j < rows; j++ {
				cols := r.u32()
				row := make(Row, 0, cols)
				for k := uint32(0); k < cols; k++ {
					v, err := r.value()
					if err != nil {
						return nil, nil, nil, nil, nil, nil, nil, "", err
					}
					row = append(row, v)
				}
				t.Rows = append(t.Rows, row)
				t.Flags = append(t.Flags, flagCommitted)
			}
		} else {
			t.RootPage = r.u64()
			count := r.u32()
			for j := uint32(0); j < count; j++ {
				id, err := r.recordID()
				if err != nil {
					return nil, nil, nil, nil, nil, nil, nil, "", err
				}
				t.RecordIDs = append(t.RecordIDs, id)
				if version >= 4 {
					t.RowIDs = append(t.RowIDs, r.u64())
				}
			}
			if version < 5 && (count == 0) != (t.RootPage == 0) {
				return nil, nil, nil, nil, nil, nil, nil, "", fmt.Errorf("inconsistent table page root")
			}
		}
		if version >= 6 {
			if t.Comment, err = r.str(); err != nil {
				return nil, nil, nil, nil, nil, nil, nil, "", err
			}
			ng := r.u32()
			t.UniqueGroups = make([][]string, 0, ng)
			for j := uint32(0); j < ng; j++ {
				nc := r.u32()
				group := make([]string, 0, nc)
				for k := uint32(0); k < nc; k++ {
					name, err := r.str()
					if err != nil {
						return nil, nil, nil, nil, nil, nil, nil, "", err
					}
					group = append(group, name)
				}
				t.UniqueGroups = append(t.UniqueGroups, group)
			}
			np := r.u32()
			t.PrimaryKey = make([]string, 0, np)
			for j := uint32(0); j < np; j++ {
				name, err := r.str()
				if err != nil {
					return nil, nil, nil, nil, nil, nil, nil, "", err
				}
				t.PrimaryKey = append(t.PrimaryKey, name)
			}
			if !r.empty() {
				jsonText, err := r.str()
				if err != nil {
					return nil, nil, nil, nil, nil, nil, nil, "", err
				}
				if jsonText != "" {
					t.JSON = &JSONTableDef{}
					if err := json.Unmarshal([]byte(jsonText), t.JSON); err != nil {
						return nil, nil, nil, nil, nil, nil, nil, "", err
					}
				}
			}
		}
		mt, ok := byObject[objectID]
		if !ok {
			d.orphanObjects = append(d.orphanObjects, objectID)
			continue
		}
		if mt.Space != ns.name {
			return nil, nil, nil, nil, nil, nil, nil, "", fmt.Errorf("state: table %s.%s belongs to space %s, not %s", mt.Schema, mt.Name, mt.Space, ns.name)
		}
		t.Name = masterTableInternalName(mt)
		t.ObjectID = objectID
		t.SpaceID = ns.id
		t.pf = ns.pf
		tables[t.Name] = t
	}

	indexes := make(map[string]*IndexMeta)
	n = r.u32()
	for i := uint32(0); i < n; i++ {
		idx := &IndexMeta{}
		var err error
		if idx.Name, err = r.str(); err != nil {
			return nil, nil, nil, nil, nil, nil, nil, "", err
		}
		tableID := r.u64()
		mt, ok := byObject[tableID]
		if !ok {
			continue
		}
		idx.Table = masterTableInternalName(mt)
		if idx.Column, err = r.str(); err != nil {
			return nil, nil, nil, nil, nil, nil, nil, "", err
		}
		colCount := int(r.u32())
		for i := 0; i < colCount; i++ {
			c, cerr := r.str()
			if cerr != nil {
				return nil, nil, nil, nil, nil, nil, nil, "", cerr
			}
			idx.Columns = append(idx.Columns, c)
		}
		if idx.Column == "" && len(idx.Columns) == 1 {
			idx.Column = idx.Columns[0]
		}
		idx.Unique = r.u8() != 0
		if version >= 4 {
			idx.RootPage = r.u64()
		}
		indexes[idx.Name] = idx
	}
	constraints := make(map[string][]columnConstraint)
	if version >= 4 {
		n = r.u32()
		for i := uint32(0); i < n; i++ {
			tableID := r.u64()
			mt, ok := byObject[tableID]
			if !ok {
				continue
			}
			table := masterTableInternalName(mt)
			count := r.u32()
			list := make([]columnConstraint, 0, count)
			var err error
			for j := uint32(0); j < count; j++ {
				var c columnConstraint
				if c.Column, err = r.str(); err != nil {
					return nil, nil, nil, nil, nil, nil, nil, "", err
				}
				if c.Check, err = r.str(); err != nil {
					return nil, nil, nil, nil, nil, nil, nil, "", err
				}
				if c.RefTable, err = r.str(); err != nil {
					return nil, nil, nil, nil, nil, nil, nil, "", err
				}
				if c.RefColumn, err = r.str(); err != nil {
					return nil, nil, nil, nil, nil, nil, nil, "", err
				}
				if c.Check != "" {
					c.checkExpr, err = parseExprOnly(c.Check)
					if err != nil {
						return nil, nil, nil, nil, nil, nil, nil, "", fmt.Errorf("constraint %s.%s: %w", table, c.Column, err)
					}
				}
				list = append(list, c)
			}
			constraints[table] = list
		}
	}
	enums := make(map[string]*EnumDef)
	n = r.u32()
	for i := uint32(0); i < n; i++ {
		e := &EnumDef{}
		var err error
		if e.Name, err = r.str(); err != nil {
			return nil, nil, nil, nil, nil, nil, nil, "", err
		}
		if e.CaseMode, err = r.str(); err != nil {
			return nil, nil, nil, nil, nil, nil, nil, "", err
		}
		if e.Comment, err = r.str(); err != nil {
			return nil, nil, nil, nil, nil, nil, nil, "", err
		}
		e.NextCaseID = r.u32()
		count := r.u32()
		e.Values = make([]string, 0, count)
		e.Comments = make([]string, 0, count)
		for j := uint32(0); j < count; j++ {
			v, err := r.str()
			if err != nil {
				return nil, nil, nil, nil, nil, nil, nil, "", err
			}
			e.Values = append(e.Values, v)
			comment, err := r.str()
			if err != nil {
				return nil, nil, nil, nil, nil, nil, nil, "", err
			}
			e.Comments = append(e.Comments, comment)
			id := r.u32()
			e.IDs = append(e.IDs, id)
		}
		enums[e.Name] = e
	}
	passwordSalt := ""
	if !r.empty() {
		var err error
		if passwordSalt, err = r.str(); err != nil {
			return nil, nil, nil, nil, nil, nil, nil, "", err
		}
	}
	if !r.empty() {
		return nil, nil, nil, nil, nil, nil, nil, "", fmt.Errorf("trailing bytes in state payload")
	}
	return sequences, views, tables, indexes, schemas, constraints, enums, passwordSalt, nil
}

// masterTableInternalName is the registry-side internal name: bare for the
// main schema, qualified for every other schema.
func masterTableInternalName(mt MasterTable) string {
	if mt.Schema == "" || mt.Schema == "main" {
		return mt.Name
	}
	return mt.Schema + "." + mt.Name
}

// OrphanObjects returns local object ids that master does not know about.
func (d *DB) OrphanObjects() []uint64 {
	return append([]uint64(nil), d.orphanObjects...)
}

// masterNemoTables indexes the registered NEMO tables by object id.
func (d *DB) masterNemoTables() map[uint64]MasterTable {
	out := make(map[uint64]MasterTable)
	if d.master == nil {
		return out
	}
	for _, mt := range d.master.Tables {
		if mt.Engine == "nemo" {
			out[mt.ObjectID] = mt
		}
	}
	return out
}

// Catalog serialization. The payload matches CatalogSerializer::save: IDs are
// allocated in sorted table/column order starting at 1.
func serializeCatalogPayload(tables map[string]*Table, indexes map[string]*IndexMeta, schemas map[string]uint32) ([]byte, error) {
	w := &binWriter{}
	w.raw(catalogMagic[:])
	w.u32(catalogVersion)

	names := sortedKeys(tables)
	// The catalog mirror only describes the tables it is given (the default
	// space); indexes of tables living elsewhere are not part of it.
	idxNames := make([]string, 0, len(indexes))
	for _, name := range sortedKeys(indexes) {
		if _, ok := tables[indexes[name].Table]; ok {
			idxNames = append(idxNames, name)
		}
	}

	nextTable := uint32(1)
	for range names {
		nextTable++
	}
	nextColumn := uint32(1)
	for _, name := range names {
		nextColumn += uint32(len(tables[name].Cols))
	}
	nextIndex := uint32(1)
	for range idxNames {
		nextIndex++
	}
	nextSchema := uint32(1)
	for _, id := range schemas {
		if id >= nextSchema {
			nextSchema = id + 1
		}
	}
	w.u32(nextSchema)
	w.u32(nextTable)
	w.u32(nextColumn)
	w.u32(nextIndex)
	w.u32(1) // next_constraint

	// Schemas must be ordered by id because catalog readers key by id.
	schemaNames := sortedKeys(schemas)
	sort.Slice(schemaNames, func(i, j int) bool { return schemas[schemaNames[i]] < schemas[schemaNames[j]] })
	w.u32(uint32(len(schemaNames)))
	for _, name := range schemaNames {
		w.u32(schemas[name])
		w.str(name)
	}

	w.u32(uint32(len(names)))
	tableIDs := make(map[string]uint32, len(names))
	columnIDs := make(map[string][]uint32, len(names))
	for _, name := range names {
		t := tables[name]
		id := uint32(len(tableIDs) + 1)
		w.u64(uint64(id))
		schemaID, bareName := resolveCatalogName(name, schemas)
		w.u32(schemaID)
		w.str(bareName)
		w.u32(0) // version
		w.u64(t.RootPage)
		w.u32(uint32(len(t.Cols)))
		ids := make([]uint32, 0, len(t.Cols))
		for i, c := range t.Cols {
			colID := nextColumn
			nextColumn++
			ids = append(ids, colID)
			w.u32(colID)
			w.str(c.Name)
			w.u32(uint32(c.Type))
			w.u32(uint32(i))
			if c.Nullable {
				w.u8(1)
			} else {
				w.u8(0)
			}
			w.u8(0) // optional length
			w.u8(0) // optional precision
			w.u8(0) // optional scale
			w.u8(0) // no default
		}
		tableIDs[name] = id
		columnIDs[name] = ids
	}

	w.u32(uint32(len(idxNames)))
	for i, name := range idxNames {
		idx := indexes[name]
		w.u64(uint64(i + 1))
		w.u32(1)
		w.u64(uint64(tableIDs[idx.Table]))
		w.str(name)
		cols := idx.columns()
		colIdx := make([]int, len(cols))
		for k, col := range cols {
			colIdx[k] = -1
			if t, ok := tables[idx.Table]; ok {
				for j, c := range t.Cols {
					if c.Name == col {
						colIdx[k] = j
						break
					}
				}
			}
			if colIdx[k] < 0 {
				return nil, fmt.Errorf("index %s refers to unknown column", name)
			}
		}
		w.u32(uint32(len(cols)))
		for _, ci := range colIdx {
			w.u32(columnIDs[idx.Table][ci])
		}
		w.u64(0) // root page
		w.u32(0) // tree height
		if idx.Unique {
			w.u8(1)
		} else {
			w.u8(0)
		}
		w.u8(0)  // not primary
		w.u32(0) // IndexType::BPlusTree
	}
	return w.b, nil
}

// resolveCatalogName splits an internal "schema.table" key into the catalog
// schema id and the bare table name. Unqualified names belong to main.
func resolveCatalogName(name string, schemas map[string]uint32) (uint32, string) {
	if i := strings.IndexByte(name, '.'); i >= 0 {
		schema := name[:i]
		if id, ok := schemas[schema]; ok {
			return id, name[i+1:]
		}
	}
	return 1, name
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func filterStrings(in []string, keep func(string) bool) []string {
	out := in[:0]
	for _, s := range in {
		if keep(s) {
			out = append(out, s)
		}
	}
	return out
}
