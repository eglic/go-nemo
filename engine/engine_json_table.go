// SPDX-License-Identifier: MIT

package engine

// JSON_TABLE table function: expands a JSON array path into rows with typed
// columns, replacing the old object-array hidden child tables (t__items).

import (
	"fmt"
	"strings"
	"time"
)

// jsonTableCols builds the JSON_TABLE column set without evaluating the source
// (lateral joins extend the left row's columns).
func jsonTableCols(spec *xjsonTable, alias string) []Column {
	if alias == "" {
		alias = "json_table"
	}
	cols := make([]Column, len(spec.Cols))
	for i, c := range spec.Cols {
		cols[i] = Column{Name: c.Name, Type: c.Type, Table: alias}
	}
	return cols
}

// jsonTableRows evaluates a JSON_TABLE source and materialises its rows. base
// is the left row for correlated (lateral) usage, nil otherwise.
func (d *DB) jsonTableRows(spec *xjsonTable, args []any, alias string, base *rowCtx) (joinedRows, error) {
	env := &evalEnv{db: d, args: args}
	if base == nil {
		base = &rowCtx{}
	}
	src, err := evalX(spec.Source, base, env)
	if err != nil {
		return joinedRows{}, err
	}
	node, err := jsonNodeFromValue(src)
	if err != nil {
		return joinedRows{}, err
	}
	segs, err := jsonTableSegments(spec.Path)
	if err != nil {
		return joinedRows{}, err
	}
	cols := jsonTableCols(spec, alias)
	names := columnNames(cols)
	matches := collectJSONNodes(node, segs, 0)
	hasWildcard := false
	for _, seg := range segs {
		if seg.wildcard {
			hasWildcard = true
		}
	}
	var rows []*rowCtx
	addRow := func(item *jsonNode) error {
		row := make(Row, len(spec.Cols))
		for i, c := range spec.Cols {
			colSegs, err := jsonTableSegments(c.Path)
			if err != nil {
				return err
			}
			found, ok := nodeFollowPath(item, colSegs)
			row[i] = jsonColumnCell(found, ok, c.Type, d.location())
		}
		rows = append(rows, &rowCtx{values: row, names: names, scopes: map[string]int{alias: 0}})
		return nil
	}
	for _, match := range matches {
		// 路径直接指向数组（没有 [*]）时展开元素，兼容两种写法。
		if !hasWildcard && match.tag == jsonTagArray {
			for _, item := range match.arr {
				if err := addRow(item); err != nil {
					return joinedRows{}, err
				}
			}
			continue
		}
		if err := addRow(match); err != nil {
			return joinedRows{}, err
		}
	}
	return joinedRows{rows: rows, cols: cols}, nil
}

// jsonTableSegments allows the root path "$" (nil segments) in addition to the
// regular field/index paths.
func jsonTableSegments(path string) ([]jsonPathSeg, error) {
	p := strings.TrimSpace(path)
	if p == "$" {
		return nil, nil
	}
	return parseJSONIndexPath(p)
}

// jsonColumnCell converts one matched node to the declared column type.
func jsonColumnCell(found *jsonNode, ok bool, typ Type, loc *time.Location) Value {
	if !ok || found == nil || found.tag == jsonTagNull {
		return TypedNull(typ)
	}
	if typ == TypeJSONB {
		return JSONBValue(found)
	}
	v := jsonNodeScalarValue(found)
	if v.Kind != typ {
		if cv, err := v.castToInLocation(typ, false, loc); err == nil {
			return cv
		}
	}
	return v
}

// jsonTableColumnNames is used by tests to keep the helper honest.
func jsonTableColumnNames(spec *xjsonTable) []string {
	out := make([]string, len(spec.Cols))
	for i, c := range spec.Cols {
		out[i] = strings.ToLower(c.Name)
	}
	return out
}

var _ = fmt.Sprintf

// collectJSONNodes expands a path into nodes without filtering composites
// (collectJSONPath is the scalar-index variant used by path indexes).
func collectJSONNodes(node *jsonNode, segs []jsonPathSeg, depth int) []*jsonNode {
	if node == nil || depth > maxJSONPathDepth {
		return nil
	}
	if len(segs) == 0 {
		return []*jsonNode{node}
	}
	seg := segs[0]
	rest := segs[1:]
	switch {
	case seg.field != "":
		if node.tag != jsonTagObject {
			return nil
		}
		for i := range node.obj {
			if node.obj[i].key == seg.field {
				return collectJSONNodes(node.obj[i].value, rest, depth+1)
			}
		}
		return nil
	case seg.wildcard:
		if node.tag != jsonTagArray {
			return nil
		}
		out := make([]*jsonNode, 0, len(node.arr))
		for _, item := range node.arr {
			out = append(out, collectJSONNodes(item, rest, depth+1)...)
		}
		return out
	default:
		if node.tag != jsonTagArray || seg.index < 0 || seg.index >= len(node.arr) {
			return nil
		}
		return collectJSONNodes(node.arr[seg.index], rest, depth+1)
	}
}
