// SPDX-License-Identifier: MIT

package engine

// SQL bridge for the JSON engine: prototype types (kept from the old JSON
// TABLE slice for state compatibility) and the read/write paths that expose a
// JSON collection as a table ($ document + prototype fields).

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// JSONTableDef is the persisted prototype for a CREATE JSON TABLE.
type JSONTableDef struct {
	Key        string         `json:"key"`
	AllowExtra bool           `json:"allow_extra"`
	Fields     []JSONFieldDef `json:"fields"`
}

type JSONFieldDef struct {
	Name        string         `json:"name"`
	Type        Type           `json:"type"`
	Required    bool           `json:"required"`
	HasDefault  bool           `json:"has_default"`
	Default     Value          `json:"default"`
	EnumName    string         `json:"enum_name,omitempty"`
	Key         bool           `json:"key,omitempty"`
	ObjectArray bool           `json:"object_array,omitempty"`
	Children    []JSONFieldDef `json:"children,omitempty"`
	ChildTable  string         `json:"child_table,omitempty"`
}

func parseJSONPrototype(text string) (*JSONTableDef, error) {
	def := &JSONTableDef{}
	if strings.TrimSpace(text) == "" {
		return def, nil
	}
	if err := json.Unmarshal([]byte(text), def); err != nil {
		return nil, fmt.Errorf("invalid JSON prototype: %v", err)
	}
	return def, nil
}

// jsonNodeText renders a node back to JSON text (object key order preserved by
// the node's original ord ordering).
func jsonNodeText(n *jsonNode) string {
	var b strings.Builder
	writeJSONText(&b, n)
	return b.String()
}

func writeJSONText(b *strings.Builder, n *jsonNode) {
	switch n.tag {
	case jsonTagNull:
		b.WriteString("null")
	case jsonTagTrue:
		b.WriteString("true")
	case jsonTagFalse:
		b.WriteString("false")
	case jsonTagInt:
		b.WriteString(strconv.FormatInt(n.i, 10))
	case jsonTagDouble:
		b.WriteString(strconv.FormatFloat(n.f, 'g', -1, 64))
	case jsonTagString:
		raw, _ := json.Marshal(n.s)
		b.Write(raw)
	case jsonTagArray:
		b.WriteByte('[')
		for i, item := range n.arr {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSONText(b, item)
		}
		b.WriteByte(']')
	case jsonTagObject:
		b.WriteByte('{')
		for i := range n.obj {
			if i > 0 {
				b.WriteByte(',')
			}
			raw, _ := json.Marshal(n.obj[i].key)
			b.Write(raw)
			b.WriteByte(':')
			writeJSONText(b, n.obj[i].value)
		}
		b.WriteByte('}')
	default:
		b.WriteString("null")
	}
}

// jsonValueForField maps a document field to the column value of the virtual
// table. Composite fields are exposed as JSON text.
func jsonValueForField(n *jsonNode, t Type) Value {
	if n == nil || n.tag == jsonTagNull {
		return TypedNull(t)
	}
	if n.tag == jsonTagArray || n.tag == jsonTagObject {
		return JSONBValue(n)
	}
	switch n.tag {
	case jsonTagTrue:
		return BoolValue(true)
	case jsonTagFalse:
		return BoolValue(false)
	case jsonTagInt:
		if n.i >= 0 && n.i <= 255 && t == TypeBoolean {
			return BoolValue(n.i != 0)
		}
		return IntValue(n.i)
	case jsonTagDouble:
		return FloatValue(n.f)
	case jsonTagString:
		if t == TypeJSONB || t == TypeInvalid || t == TypeNull {
			return JSONBValue(n)
		}
		return StringValue(n.s)
	}
	return NullValue()
}

// valueToJSONNode converts an SQL value to a JSON node for INSERT/UPDATE.
func valueToJSONNode(v Value, colType Type) (*jsonNode, error) {
	if v.IsNull() {
		return &jsonNode{tag: jsonTagNull}, nil
	}
	if n, ok := jsonbNode(v); ok {
		if colType != TypeJSONB {
			return nil, fmt.Errorf("cannot store JSONB in %s field", colType.Name())
		}
		return n, nil
	}
	if v.Kind == TypeJSONB {
		return parseJSONDocument([]byte(v.S))
	}
	if v.Kind == TypeJSONB {
		return parseJSONDocument([]byte(v.S))
	}
	switch v.Kind {
	case TypeBoolean:
		if v.I != 0 {
			return &jsonNode{tag: jsonTagTrue}, nil
		}
		return &jsonNode{tag: jsonTagFalse}, nil
	case TypeSmallInt, TypeInteger, TypeBigInt:
		return &jsonNode{tag: jsonTagInt, i: v.I}, nil
	case TypeReal, TypeDouble:
		return &jsonNode{tag: jsonTagDouble, f: v.F}, nil
	case TypeNumeric:
		return &jsonNode{tag: jsonTagDouble, f: numericFloat(v)}, nil
	case TypeChar, TypeVarChar, TypeText, TypeBit, TypeVarBit, TypeInet, TypeCidr, TypeMacAddr, TypeRange:
		if colType == TypeJSONB {
			if node, err := parseJSONDocument([]byte(v.S)); err == nil {
				return node, nil
			}
		}
		return &jsonNode{tag: jsonTagString, s: v.S}, nil
	case TypeUUID:
		return &jsonNode{tag: jsonTagString, s: v.String()}, nil
	case TypeDate, TypeTime, TypeTimestamp, TypeTimestampTZ:
		return &jsonNode{tag: jsonTagInt, i: v.I}, nil
	}
	return &jsonNode{tag: jsonTagString, s: v.String()}, nil
}

// jsonEngineIfExists opens the JSON engine only when json.nm already exists.
func (d *DB) jsonEngineIfExists() *jsonEngine {
	if d.readOnly {
		return nil
	}
	d.jsonMu.Lock()
	eng := d.jsonEng
	d.jsonMu.Unlock()
	if eng != nil {
		return eng
	}
	if _, err := os.Stat(jsonEnginePath(d.dir)); err != nil {
		return nil
	}
	eng, err := d.JSONEngine()
	if err != nil {
		return nil
	}
	return eng
}

// jsonCollection returns the engine and collection for name (main schema).
func (d *DB) jsonCollection(name string) (*jsonEngine, *jsonCollection, bool) {
	eng := d.jsonEngineIfExists()
	if eng == nil {
		return nil, nil, false
	}
	bare := strings.TrimPrefix(name, "main.")
	if strings.Contains(bare, ".") {
		return nil, nil, false
	}
	c, ok := eng.collections[bare]
	if !ok {
		return nil, nil, false
	}
	return eng, c, true
}

type jsonDocRow struct {
	id      uint64
	version uint64
	doc     *jsonNode
}

// jsonVirtualTable materialises a collection as a read-only table with the
// prototype fields, the raw `$` document, and an internal __id column.
func (d *DB) jsonVirtualTable(eng *jsonEngine, c *jsonCollection) (*Table, error) {
	var docs []jsonDocRow
	if err := eng.ScanDocuments(c.Name, func(id, version uint64, payload []byte) error {
		node, err := decodeJSONDocument(payload)
		if err != nil {
			return err
		}
		docs = append(docs, jsonDocRow{id: id, version: version, doc: node})
		return nil
	}); err != nil {
		return nil, err
	}
	return d.jsonTableFromDocs(c, docs)
}

// jsonVirtualTableIDs materialises only the given document ids (planner path
// index candidates).
func (d *DB) jsonVirtualTableIDs(eng *jsonEngine, c *jsonCollection, ids map[uint64]bool) (*Table, error) {
	sorted := make([]uint64, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	docs := make([]jsonDocRow, 0, len(sorted))
	for _, id := range sorted {
		ref, err := eng.lookupRef(c, id)
		if err != nil {
			continue
		}
		payload, err := eng.pf.readJSONDoc(id, ref)
		if err != nil {
			return nil, err
		}
		node, err := decodeJSONDocument(payload)
		if err != nil {
			return nil, err
		}
		docs = append(docs, jsonDocRow{id: id, version: ref.version, doc: node})
	}
	return d.jsonTableFromDocs(c, docs)
}

func (d *DB) jsonTableFromDocs(c *jsonCollection, docs []jsonDocRow) (*Table, error) {
	def, err := parseJSONPrototype(c.Prototype)
	if err != nil {
		return nil, err
	}
	cols := make([]Column, 0, len(def.Fields)+2)
	for _, f := range def.Fields {
		t := f.Type
		if len(f.Children) > 0 || f.ObjectArray || t == TypeJSONB {
			t = TypeJSONB
		}
		if t == TypeInvalid || t == TypeNull {
			t = TypeText
		}
		cols = append(cols, Column{Name: f.Name, Type: t, Nullable: !f.Required})
	}
	cols = append(cols, Column{Name: "$", Type: TypeJSONB, Nullable: true})
	cols = append(cols, Column{Name: "__version", Type: TypeBigInt, Nullable: false})
	cols = append(cols, Column{Name: "__id", Type: TypeBigInt, Nullable: false})
	table := &Table{Name: c.Name, Cols: cols}
	for _, entry := range docs {
		row := make(Row, 0, len(cols))
		for _, f := range def.Fields {
			row = append(row, jsonFieldValue(entry.doc, f))
		}
		row = append(row, JSONBValue(entry.doc))
		row = append(row, IntValue(int64(entry.version)))
		row = append(row, IntValue(int64(entry.id)))
		table.Rows = append(table.Rows, row)
		table.Flags = append(table.Flags, flagCommitted)
		table.RowIDs = append(table.RowIDs, entry.id)
		table.RecordIDs = append(table.RecordIDs, RecordID{})
	}
	return table, nil
}

func jsonFieldValue(node *jsonNode, f JSONFieldDef) Value {
	if node == nil || node.tag != jsonTagObject {
		return TypedNull(jsonColumnType(f))
	}
	for i := range node.obj {
		if node.obj[i].key == f.Name {
			return jsonValueForField(node.obj[i].value, jsonColumnType(f))
		}
	}
	return TypedNull(jsonColumnType(f))
}

func jsonColumnType(f JSONFieldDef) Type {
	t := f.Type
	if len(f.Children) > 0 || f.ObjectArray || t == TypeJSONB {
		return TypeJSONB
	}
	if t == TypeInvalid || t == TypeNull {
		return TypeText
	}
	return t
}

// jsonRowCtx builds the evaluation context for one virtual-table row.
func (d *DB) jsonRowCtx(t *Table, row Row) *rowCtx {
	return &rowCtx{values: row, names: columnNames(t.Cols), scopes: map[string]int{t.Name: 0}}
}

func (d *DB) jsonInsertSQL(eng *jsonEngine, c *jsonCollection, s *xinsert, args []any) (Result, error) {
	if s.Select != nil {
		return Result{}, fmt.Errorf("INSERT ... SELECT is not supported for JSON collections")
	}
	def, err := parseJSONPrototype(c.Prototype)
	if err != nil {
		return Result{}, err
	}
	env := &evalEnv{db: d, args: args}
	last := int64(0)
	count := 0
	for _, exprs := range s.Values {
		doc := &jsonNode{tag: jsonTagObject}
		suppliedDollar := false
		for i, col := range s.Cols {
			v, err := evalX(exprs[i], &rowCtx{}, env)
			if err != nil {
				return Result{}, err
			}
			if col == "$" {
				node, err := jsonNodeFromValue(v)
				if err != nil {
					return Result{}, err
				}
				doc = node
				suppliedDollar = true
				continue
			}
			node, err := valueToJSONNode(v, jsonTableFieldType(def, col))
			if err != nil {
				return Result{}, err
			}
			setJSONField(doc, col, node)
		}
		if !suppliedDollar {
			if err := finishJSONDoc(def, doc); err != nil {
				return Result{}, err
			}
		}
		payload, err := encodeJSONDocument(doc)
		if err != nil {
			return Result{}, err
		}
		id, err := eng.NewDocument(c.Name, payload)
		if err != nil {
			return Result{}, err
		}
		last = int64(id)
		count++
	}
	return Result{RowsAffected: int64(count), LastInsertID: last}, nil
}

func jsonTableFieldType(def *JSONTableDef, name string) Type {
	for _, f := range def.Fields {
		if strings.EqualFold(f.Name, name) {
			return jsonColumnType(f)
		}
	}
	return TypeJSONB
}

// setJSONField replaces or appends a top-level object field.
func setJSONField(doc *jsonNode, name string, value *jsonNode) {
	if doc.tag != jsonTagObject {
		doc.tag = jsonTagObject
	}
	for i := range doc.obj {
		if doc.obj[i].key == name {
			doc.obj[i].value = value
			return
		}
	}
	doc.obj = append(doc.obj, jsonField{key: name, value: value})
}

// finishJSONDoc applies prototype defaults/required checks to a document that
// was built from individual columns.
func finishJSONDoc(def *JSONTableDef, doc *jsonNode) error {
	known := make(map[string]bool, len(def.Fields))
	for _, f := range def.Fields {
		known[f.Name] = true
	}
	for _, f := range def.Fields {
		value := jsonFieldLookup(doc, f.Name)
		if value == nil {
			if f.HasDefault {
				node, err := valueToJSONNode(f.Default, jsonColumnType(f))
				if err != nil {
					return err
				}
				setJSONField(doc, f.Name, node)
				continue
			}
			if f.Required {
				return wrapError(ErrorConstraint, ErrConstraint, "JSON field %s is required", f.Name)
			}
			continue
		}
	}
	if !def.AllowExtra {
		for i := range doc.obj {
			if !known[doc.obj[i].key] {
				return wrapError(ErrorConstraint, ErrConstraint, "JSON field %s is not allowed", doc.obj[i].key)
			}
		}
	}
	return nil
}

func jsonFieldLookup(doc *jsonNode, name string) *jsonNode {
	if doc == nil || doc.tag != jsonTagObject {
		return nil
	}
	for i := range doc.obj {
		if doc.obj[i].key == name {
			return doc.obj[i].value
		}
	}
	return nil
}

// jsonUpdateSQL applies SET clauses to matching documents (top-level fields or
// the whole `$` document) and rewrites them.
func (d *DB) jsonUpdateSQL(eng *jsonEngine, c *jsonCollection, s *xupdate, args []any) (Result, error) {
	table, err := d.jsonVirtualTable(eng, c)
	if err != nil {
		return Result{}, err
	}
	env := &evalEnv{db: d, args: args}
	expectedVersion := jsonCASVersion(s.Where, env)
	idIdx := len(table.Cols) - 1
	updated := 0
	for _, row := range table.Rows {
		if s.Where != nil {
			v, err := evalX(s.Where, d.jsonRowCtx(table, row), env)
			if err != nil {
				return Result{}, err
			}
			if !truthy(v) {
				continue
			}
		}
		id := uint64(row[idIdx].I)
		// 先尝试 v2 原地补丁（标量固定 32B 槽、字符串 10% 余量）；
		// 不满足条件（变长/新字段/整文档 $ 赋值）再走解码重写。
		patchable := true
		patchMap := make(map[string]*jsonNode, len(s.Sets))
		for _, set := range s.Sets {
			if set.Col == "$" {
				patchable = false
				break
			}
			v, err := evalX(set.E, d.jsonRowCtx(table, row), env)
			if err != nil {
				return Result{}, err
			}
			node, err := valueToJSONNode(v, TypeJSONB)
			if err != nil {
				return Result{}, err
			}
			patchMap[set.Col] = node
		}
		if patchable {
			patched, declined, err := eng.PatchDocumentCAS(c.Name, id, patchMap, expectedVersion)
			if err != nil {
				return Result{}, err
			}
			if patched {
				updated++
				continue
			}
			if !declined {
				// 版本不匹配：整行放弃，不覆盖别人的新版本。
				continue
			}
		}
		payload, _, err := eng.GetDocument(c.Name, id)
		if err != nil {
			return Result{}, err
		}
		doc, err := decodeJSONDocument(payload)
		if err != nil {
			return Result{}, err
		}
		for _, set := range s.Sets {
			v, err := evalX(set.E, d.jsonRowCtx(table, row), env)
			if err != nil {
				return Result{}, err
			}
			if set.Col == "$" {
				node, err := jsonNodeFromValue(v)
				if err != nil {
					return Result{}, err
				}
				doc = node
				continue
			}
			node, err := valueToJSONNode(v, TypeJSONB)
			if err != nil {
				return Result{}, err
			}
			setJSONField(doc, set.Col, node)
		}
		newPayload, err := encodeJSONDocument(doc)
		if err != nil {
			return Result{}, err
		}
		_, applied, err := eng.PutDocumentCAS(c.Name, id, newPayload, expectedVersion)
		if err != nil {
			return Result{}, err
		}
		if !applied {
			continue
		}
		updated++
	}
	return Result{RowsAffected: int64(updated)}, nil
}

// jsonDeleteSQL removes matching documents.
func (d *DB) jsonDeleteSQL(eng *jsonEngine, c *jsonCollection, s *xdelete, args []any) (Result, error) {
	table, err := d.jsonVirtualTable(eng, c)
	if err != nil {
		return Result{}, err
	}
	env := &evalEnv{db: d, args: args}
	expectedVersion := jsonCASVersion(s.Where, env)
	idIdx := len(table.Cols) - 1
	var ids []uint64
	for _, row := range table.Rows {
		if s.Where != nil {
			v, err := evalX(s.Where, d.jsonRowCtx(table, row), env)
			if err != nil {
				return Result{}, err
			}
			if !truthy(v) {
				continue
			}
		}
		ids = append(ids, uint64(row[idIdx].I))
	}
	deleted := 0
	for _, id := range ids {
		ok, err := eng.DeleteDocumentCAS(c.Name, id, expectedVersion)
		if err != nil {
			return Result{}, err
		}
		if ok {
			deleted++
		}
	}
	return Result{RowsAffected: int64(deleted)}, nil
}

// jsonPathValue resolves a `$.a.b[0]` path against JSON text. It is kept for
// the SQL member-access expression form; nested prototype projection goes
// through the virtual table instead.
func jsonPathValue(doc string, path []string) (Value, error) {
	var root any
	if err := json.Unmarshal([]byte(doc), &root); err != nil {
		return NullValue(), wrapError(ErrorConstraint, ErrConstraint, "invalid JSON document: %v", err)
	}
	cur := root
	for _, part := range path {
		name, index := part, -1
		if i := strings.IndexByte(part, '['); i >= 0 && strings.HasSuffix(part, "]") {
			name = part[:i]
			n, err := strconv.Atoi(part[i+1 : len(part)-1])
			if err != nil {
				return NullValue(), nil
			}
			index = n
		}
		obj, ok := cur.(map[string]any)
		if !ok {
			return NullValue(), nil
		}
		cur, ok = obj[name]
		if !ok {
			return NullValue(), nil
		}
		if index >= 0 {
			arr, ok := cur.([]any)
			if !ok || index < 0 || index >= len(arr) {
				return NullValue(), nil
			}
			cur = arr[index]
		}
	}
	switch v := cur.(type) {
	case nil:
		return NullValue(), nil
	case bool:
		return BoolValue(v), nil
	case float64:
		if v == float64(int64(v)) {
			return IntValue(int64(v)), nil
		}
		return FloatValue(v), nil
	case string:
		return StringValue(v), nil
	default:
		b, _ := json.Marshal(v)
		return StringOf(TypeJSONB, string(b)), nil
	}
}

// marshalJSONPrototype serialises a prototype for the collection catalog.
func marshalJSONPrototype(def *JSONTableDef) ([]byte, error) {
	return json.Marshal(def)
}
