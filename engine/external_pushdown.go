// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// tryExternalSelect pushes a deliberately small SELECT shape to the attached
// SQLite database. Everything outside this shape falls back to the normal
// materialized scan, preserving SQL semantics.
func (d *DB) tryExternalSelect(ctx context.Context, s *xselect, args []any, tx *Tx) (ResultSet, bool, error) {
	if s == nil || len(s.CTEs) != 0 || s.SetOp != "" || s.Distinct ||
		len(s.From) != 1 || s.From[0].Sub != nil || s.From[0].Join != "" ||
		len(s.GroupBy) != 0 || s.Having != nil || s.Fetch != nil {
		return ResultSet{}, false, nil
	}
	name := s.From[0].Name
	t := d.tables[name]
	if t == nil || !t.External || t.external == nil {
		return ResultSet{}, false, nil
	}
	build := &extSQLBuilder{table: t, alias: s.From[0].Alias, args: args}
	cols := "*"
	if !isStarProjection(s.Proj) {
		names := make([]string, 0, len(s.Proj))
		for _, p := range s.Proj {
			c, ok := p.E.(*colExpr)
			if !ok || p.Star || p.Alias != "" && !strings.EqualFold(p.Alias, c.Name) {
				return ResultSet{}, false, nil
			}
			if !build.validColumn(c) {
				return ResultSet{}, false, nil
			}
			names = append(names, quoteSQLiteIdent(c.Name))
		}
		if len(names) == 0 {
			return ResultSet{}, false, nil
		}
		cols = strings.Join(names, ", ")
	}
	q := "SELECT " + cols + " FROM " + quoteSQLiteIdent(t.external.name)
	vals := make([]any, 0)
	if s.Where != nil {
		where, whereArgs, ok := build.expr(s.Where)
		if !ok {
			return ResultSet{}, false, nil
		}
		q += " WHERE " + where
		vals = append(vals, whereArgs...)
	}
	if len(s.OrderBy) != 0 {
		parts := make([]string, 0, len(s.OrderBy))
		for _, o := range s.OrderBy {
			c, ok := o.E.(*colExpr)
			if !ok || !build.validColumn(c) {
				return ResultSet{}, false, nil
			}
			part := quoteSQLiteIdent(c.Name)
			if o.Desc {
				part += " DESC"
			} else {
				part += " ASC"
			}
			parts = append(parts, part)
		}
		q += " ORDER BY " + strings.Join(parts, ", ")
	}
	limit, offset, hasLimit, hasOffset, ok := build.limitOffset(s.Limit, s.Offset)
	if !ok {
		return ResultSet{}, false, nil
	}
	if hasLimit || hasOffset {
		if !hasLimit {
			q += " LIMIT -1"
		} else {
			q += " LIMIT ?"
			vals = append(vals, limit)
		}
		if hasOffset {
			q += " OFFSET ?"
			vals = append(vals, offset)
		}
	}
	rows, err := t.external.source.db.QueryContext(ctx, q, vals...)
	if err != nil {
		return ResultSet{}, true, err
	}
	defer rows.Close()
	rs := ResultSet{Columns: make([]string, len(t.Cols))}
	for i, c := range t.Cols {
		rs.Columns[i] = c.Name
	}
	if isStarProjection(s.Proj) {
		// keep table column names
	} else {
		rs.Columns = rs.Columns[:0]
		for _, p := range s.Proj {
			c := p.E.(*colExpr)
			rs.Columns = append(rs.Columns, c.Name)
		}
	}
	colIdx := make([]int, len(rs.Columns))
	for i, name := range rs.Columns {
		for j, c := range t.Cols {
			if strings.EqualFold(c.Name, name) {
				colIdx[i] = j
				break
			}
		}
	}
	for rows.Next() {
		raw := make([]any, len(rs.Columns))
		ptrs := make([]any, len(raw))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return ResultSet{}, true, err
		}
		row := make(Row, len(raw))
		for i, v := range raw {
			typ := TypeText
			if colIdx[i] < len(t.Cols) {
				typ = t.Cols[colIdx[i]].Type
			}
			row[i] = externalValue(v, typ)
		}
		rs.Rows = append(rs.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return ResultSet{}, true, err
	}
	return rs, true, nil
}

func isStarProjection(p []xproj) bool {
	return len(p) == 1 && p[0].Star
}

type extSQLBuilder struct {
	table *Table
	alias string
	args  []any
}

func (b *extSQLBuilder) validColumn(c *colExpr) bool {
	if c == nil {
		return false
	}
	if c.Table != "" && !strings.EqualFold(c.Table, b.table.Name) && !strings.EqualFold(c.Table, b.alias) {
		return false
	}
	for _, col := range b.table.Cols {
		if strings.EqualFold(col.Name, c.Name) {
			return true
		}
	}
	return false
}

func (b *extSQLBuilder) expr(e xexpr) (string, []any, bool) {
	switch x := e.(type) {
	case *litExpr:
		if x.V.IsNull() {
			return "NULL", nil, true
		}
		arg, err := sqliteArg(x.V)
		if err != nil {
			return "", nil, false
		}
		return "?", []any{arg}, true
	case *paramExpr:
		if x.I < 0 || x.I >= len(b.args) {
			return "", nil, false
		}
		return "?", []any{b.args[x.I]}, true
	case *colExpr:
		if !b.validColumn(x) {
			return "", nil, false
		}
		return quoteSQLiteIdent(x.Name), nil, true
	case *isNullExpr:
		sub, a, ok := b.expr(x.E)
		if !ok {
			return "", nil, false
		}
		if x.Not {
			return sub + " IS NOT NULL", a, true
		}
		return sub + " IS NULL", a, true
	case *unaryExpr:
		if x.Op != "NOT" {
			return "", nil, false
		}
		sub, a, ok := b.expr(x.E)
		if !ok {
			return "", nil, false
		}
		return "NOT (" + sub + ")", a, true
	case *binaryExpr:
		switch strings.ToUpper(x.Op) {
		case "AND", "OR", "=", "==", "<>", "!=", "<", "<=", ">", ">=":
		default:
			return "", nil, false
		}
		l, la, ok := b.expr(x.L)
		if !ok {
			return "", nil, false
		}
		r, ra, ok := b.expr(x.R)
		if !ok {
			return "", nil, false
		}
		return "(" + l + " " + x.Op + " " + r + ")", append(la, ra...), true
	case *inExpr:
		if len(x.List) == 0 {
			return "", nil, false
		}
		sub, a, ok := b.expr(x.E)
		if !ok {
			return "", nil, false
		}
		parts := make([]string, 0, len(x.List))
		for _, item := range x.List {
			p, pa, ok := b.expr(item)
			if !ok {
				return "", nil, false
			}
			parts = append(parts, p)
			a = append(a, pa...)
		}
		op := "IN"
		if x.Not {
			op = "NOT IN"
		}
		return "(" + sub + " " + op + " (" + strings.Join(parts, ", ") + "))", a, true
	case *betweenExpr:
		v, a, ok := b.expr(x.E)
		if !ok {
			return "", nil, false
		}
		lo, la, ok := b.expr(x.Lo)
		if !ok {
			return "", nil, false
		}
		hi, ha, ok := b.expr(x.Hi)
		if !ok {
			return "", nil, false
		}
		op := "BETWEEN"
		if x.Not {
			op = "NOT BETWEEN"
		}
		return "(" + v + " " + op + " " + lo + " AND " + hi + ")", append(append(a, la...), ha...), true
	}
	return "", nil, false
}

func (b *extSQLBuilder) limitOffset(limit, offset xexpr) (any, any, bool, bool, bool) {
	get := func(e xexpr) (any, bool) {
		switch x := e.(type) {
		case nil:
			return nil, false
		case *litExpr:
			if x.V.IsNull() {
				return nil, false
			}
			if x.V.Kind == TypeBigInt || x.V.Kind == TypeInteger || x.V.Kind == TypeSmallInt {
				return x.V.I, true
			}
			return nil, false
		case *paramExpr:
			if x.I < 0 || x.I >= len(b.args) {
				return nil, false
			}
			return b.args[x.I], true
		default:
			return nil, false
		}
	}
	var lv, ov any
	var hl, ho bool
	if limit != nil {
		lv, hl = get(limit)
		if !hl {
			return nil, nil, false, false, false
		}
	}
	if offset != nil {
		ov, ho = get(offset)
		if !ho {
			return nil, nil, false, false, false
		}
	}
	return lv, ov, hl, ho, true
}

func sqliteArg(v Value) (any, error) {
	if v.IsNull() {
		return nil, nil
	}
	switch v.Kind {
	case TypeBoolean, TypeSmallInt, TypeInteger, TypeBigInt:
		return v.I, nil
	case TypeReal, TypeDouble:
		return v.F, nil
	case TypeNumeric:
		return v.String(), nil
	case TypeText, TypeVarChar, TypeChar, TypeJSON, TypeJSONB:
		return v.S, nil
	case TypeBytea, TypeUUID:
		return v.B, nil
	default:
		return nil, fmt.Errorf("unsupported external SQLite predicate value %s", v.Kind)
	}
}

func externalLimitInt(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int:
		return int64(x), true
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	}
	return 0, false
}
