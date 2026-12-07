// SPDX-License-Identifier: MIT

package engine

import (
	"encoding/json"
	"strconv"
	"strings"
)

// JSONTableDef is the persisted prototype for a CREATE JSON TABLE. The raw
// document remains the source of truth; prototype fields are also kept as
// ordinary physical columns for the first JSON-table slice.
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

func (t *Table) jsonDef() *JSONTableDef {
	if t == nil {
		return nil
	}
	return t.JSON
}

func (d *DB) ensureJSONDoc(table string, cols []Column, row Row) error {
	t := d.tables[table]
	if t == nil || t.JSON == nil {
		return nil
	}
	def := t.JSON
	docIdx := -1
	for i, c := range cols {
		if c.Name == "$" {
			docIdx = i
			break
		}
	}
	if docIdx < 0 {
		return nil
	}
	// Build the object from prototype columns; the doc column is optional.
	obj := map[string]any{}
	for _, f := range def.Fields {
		for i, c := range cols {
			if c.Name != f.Name {
				continue
			}
			if i < len(row) && !row[i].IsNull() {
				obj[f.Name] = jsonValue(row[i])
			} else if f.HasDefault {
				obj[f.Name] = jsonValue(f.Default)
				if i < len(row) && row[i].IsNull() {
					row[i] = f.Default
				}
			} else if f.Required {
				return wrapError(ErrorConstraint, ErrConstraint, "JSON field %s is required", f.Name)
			}
			break
		}
	}
	if docIdx < len(row) && !row[docIdx].IsNull() {
		var supplied map[string]any
		if err := json.Unmarshal([]byte(row[docIdx].S), &supplied); err != nil {
			return wrapError(ErrorConstraint, ErrConstraint, "invalid JSON document: %v", err)
		}
		for k, v := range supplied {
			if !def.AllowExtra {
				known := false
				for _, f := range def.Fields {
					if f.Name == k {
						known = true
						break
					}
				}
				if !known {
					return wrapError(ErrorConstraint, ErrConstraint, "unknown JSON field %q", k)
				}
			}
			obj[k] = v
		}
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	row[docIdx] = StringOf(TypeJSONB, string(b))
	return d.syncJSONArrays(t, cols, row, obj)
}

func jsonValue(v Value) any {
	if v.IsNull() {
		return nil
	}
	switch v.Kind {
	case TypeBoolean:
		return v.I != 0
	case TypeSmallInt, TypeInteger, TypeBigInt:
		return v.I
	case TypeReal, TypeDouble:
		return v.F
	case TypeNumeric:
		return v.String()
	default:
		return v.String()
	}
}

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

// syncJSONArrays materializes object arrays into hidden child tables. This is
// intentionally a simple append for the first slice; parent-row updates that
// replace an array are handled by the next child-table pass.
func (d *DB) syncJSONArrays(t *Table, cols []Column, row Row, obj map[string]any) error {
	if t == nil || t.JSON == nil {
		return nil
	}
	keyIdx := -1
	for i, c := range cols {
		if c.Name == t.JSON.Key {
			keyIdx = i
			break
		}
	}
	if keyIdx < 0 {
		return nil
	}
	for _, f := range t.JSON.Fields {
		if !f.ObjectArray || f.ChildTable == "" {
			continue
		}
		raw, ok := obj[f.Name]
		if !ok {
			continue
		}
		arr, ok := raw.([]any)
		if !ok {
			continue
		}
		child := d.tables[f.ChildTable]
		if child == nil {
			continue
		}
		child.mu.Lock()
		for i := range child.Rows {
			if !isRowVisible(child.Flags, i) {
				continue
			}
			pr, err := child.rowAt(i)
			if err == nil && len(pr) > 0 && equalValues(pr[0], row[keyIdx]) {
				child.Flags[i] |= flagDeleted
			}
		}
		for ordinal, item := range arr {
			objItem, ok := item.(map[string]any)
			if !ok {
				continue
			}
			values := make(Row, len(child.Cols))
			for i, c := range child.Cols {
				switch c.Name {
				case "__parent":
					values[i] = row[keyIdx]
				case "__ordinal":
					values[i] = IntValue(int64(ordinal))
				default:
					if v, ok := objItem[c.Name]; ok {
						val, err := ValueFromAny(v)
						if err == nil {
							values[i] = val
						}
					}
				}
				if values[i].Kind == TypeNull && !c.Nullable {
					values[i] = zeroForType(c.Type)
				}
			}
			child.Rows = append(child.Rows, values)
			child.Flags = append(child.Flags, flagCommitted)
			child.RowIDs = append(child.RowIDs, child.versionStore().allocID())
			child.RecordIDs = append(child.RecordIDs, RecordID{})
		}
		child.mu.Unlock()
	}
	return nil
}
