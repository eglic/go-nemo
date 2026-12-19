// SPDX-License-Identifier: MIT

package engine

// SQL surface for modeled KV tables. KV is independent from NEMO transactions:
// every statement is autocommit and atomic.

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func kvSplitQualified(name string) (string, string) {
	name = strings.ToLower(strings.TrimSpace(name))
	if i := strings.IndexByte(name, '.'); i > 0 {
		return name[:i], name[i+1:]
	}
	return "main", name
}

func (d *DB) kvDefByName(name string) (KVTableDef, bool) {
	schema, bare := kvSplitQualified(name)
	for _, def := range d.KVTableDefs() {
		if def.Schema == schema && def.Name == bare {
			return def, true
		}
	}
	return KVTableDef{}, false
}

func (d *DB) createKVTableSQL(s *xddl) (Result, error) {
	schema, name := kvSplitQualified(s.Name)
	if _, ok := d.kvDefByName(s.Name); ok {
		if s.IfNotExists {
			return Result{}, nil
		}
		return Result{}, wrapError(ErrorAlreadyExists, ErrAlreadyExists, "table %q already exists", s.Name)
	}
	if _, err := d.CreateKVTable(schema, name, s.Columns); err != nil {
		return Result{}, err
	}
	return Result{}, nil
}

func (d *DB) dropKVTableSQL(s *xddl) (Result, error) {
	schema, name := kvSplitQualified(s.Name)
	if _, ok := d.kvDefByName(s.Name); !ok {
		if s.IfExists {
			return Result{}, nil
		}
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "table %q does not exist", s.Name)
	}
	return Result{}, d.DropKVTable(schema, name)
}

func (d *DB) truncateKVTableSQL(s *xddl) (Result, error) {
	def, ok := d.kvDefByName(s.Name)
	if !ok {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "table %q does not exist", s.Name)
	}
	st, err := d.KVTableStore()
	if err != nil {
		return Result{}, err
	}
	return Result{}, st.Truncate(def)
}

// ---- row construction -------------------------------------------------

func kvRowContext(def KVTableDef, row KVRow) *rowCtx {
	val := Value{Kind: TypeDict, Extra: map[string]Value{}}
	for i, c := range def.Columns {
		val.Extra.(map[string]Value)[c.Name] = row.Values[i]
	}
	var ttl Value = NullValue()
	if row.ExpireAt != 0 {
		ttl = Value{Kind: TypeTimestamp, I: row.ExpireAt / int64(time.Microsecond)}
	}
	names := []string{"__key", "__val", "__ttl"}
	values := []Value{StringValue(row.Key), val, ttl}
	for i, c := range def.Columns {
		names = append(names, c.Name)
		values = append(values, row.Values[i])
	}
	return &rowCtx{values: values, names: names, scopes: map[string]int{"main": 0, def.Name: 0, def.Schema + "." + def.Name: 0}}
}

func (d *DB) kvInsertX(s *xinsert, args []any, tx *Tx) (Result, error) {
	if tx != nil && !tx.implicit {
		return Result{}, wrapError(ErrorInvalid, ErrInvalid, "KV tables do not support explicit transactions")
	}
	def, ok := d.kvDefByName(s.Table)
	if !ok {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "KV table %q does not exist", s.Table)
	}
	if s.Select != nil {
		return Result{}, fmt.Errorf("INSERT INTO KV does not support SELECT source")
	}
	st, err := d.KVTableStore()
	if err != nil {
		return Result{}, err
	}
	env := &evalEnv{db: d, args: args}
	affected := int64(0)
	for _, vals := range s.Values {
		if len(vals) != len(s.Cols) {
			return Result{}, fmt.Errorf("INSERT INTO KV column/value count mismatch")
		}
		row := make(Row, len(def.Columns))
		for i := range row {
			row[i] = NullValue()
		}
		key := ""
		var ttl time.Time
		var ttlSet, valSet bool
		var valDict map[string]Value
		explicit := map[string]Value{}
		for i, col := range s.Cols {
			v, err := evalX(vals[i], &rowCtx{}, env)
			if err != nil {
				return Result{}, err
			}
			switch col {
			case "__key":
				if v.IsNull() {
					return Result{}, fmt.Errorf("__key must not be NULL")
				}
				key = v.String()
			case "__ttl":
				ttlSet = true
				if !v.IsNull() {
					t, err := temporalValueToTimeInLocation(v, d.location())
					if err != nil {
						return Result{}, fmt.Errorf("__ttl: %w", err)
					}
					ttl = t
				}
			case "__val":
				if v.IsNull() {
					valSet = true
					continue
				}
				m, ok := v.Extra.(map[string]Value)
				if v.Kind != TypeDict || !ok {
					return Result{}, fmt.Errorf("__val must be DICT")
				}
				valSet = true
				valDict = m
			default:
				explicit[col] = v
			}
		}
		if key == "" {
			return Result{}, fmt.Errorf("INSERT INTO KV requires __key")
		}
		if valSet {
			for i, c := range def.Columns {
				if v, ok := valDict[c.Name]; ok {
					row[i] = v
				}
			}
		}
		for i, c := range def.Columns {
			if v, ok := explicit[c.Name]; ok {
				row[i] = v
			}
		}
		expireAt := int64(0)
		if ttlSet && !ttl.IsZero() {
			expireAt = ttl.UnixNano()
		}
		if err := coerceKVRow(def, row); err != nil {
			return Result{}, err
		}
		if err := st.Put(def, key, row, expireAt); err != nil {
			return Result{}, err
		}
		affected++
	}
	return Result{RowsAffected: affected}, nil
}

func (d *DB) kvUpdateX(s *xupdate, args []any, tx *Tx) (Result, error) {
	if tx != nil && !tx.implicit {
		return Result{}, wrapError(ErrorInvalid, ErrInvalid, "KV tables do not support explicit transactions")
	}
	def, ok := d.kvDefByName(s.Table)
	if !ok {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "KV table %q does not exist", s.Table)
	}
	st, err := d.KVTableStore()
	if err != nil {
		return Result{}, err
	}
	rows, err := st.Scan(def, "", 0)
	if err != nil {
		return Result{}, err
	}
	env := &evalEnv{db: d, args: args}
	affected := int64(0)
	for _, row := range rows {
		rc := kvRowContext(def, row)
		if s.Where != nil {
			v, err := evalX(s.Where, rc, env)
			if err != nil {
				return Result{}, err
			}
			if !truthy(v) {
				continue
			}
		}
		values := append(Row(nil), row.Values...)
		expireAt := row.ExpireAt
		for _, set := range s.Sets {
			col := strings.ToLower(set.Col)
			if col == "__key" {
				return Result{}, fmt.Errorf("__key is immutable")
			}
			v, err := evalX(set.E, rc, env)
			if err != nil {
				return Result{}, err
			}
			if col == "__ttl" {
				if v.IsNull() {
					expireAt = 0
				} else {
					t, err := temporalValueToTimeInLocation(v, d.location())
					if err != nil {
						return Result{}, fmt.Errorf("__ttl: %w", err)
					}
					expireAt = t.UnixNano()
				}
				continue
			}
			if col == "__val" {
				m, ok := v.Extra.(map[string]Value)
				if v.Kind != TypeDict || !ok {
					return Result{}, fmt.Errorf("__val must be DICT")
				}
				for i, c := range def.Columns {
					if x, ok := m[c.Name]; ok {
						values[i] = x
					}
				}
				continue
			}
			parts := strings.Split(col, ".")
			idx := -1
			for i, c := range def.Columns {
				if c.Name == parts[0] {
					idx = i
					break
				}
			}
			if idx < 0 {
				return Result{}, wrapError(ErrorNotFound, ErrNotFound, "unknown KV column %q", parts[0])
			}
			if len(parts) == 1 {
				values[idx] = v
				continue
			}
			if def.Columns[idx].Type != TypeDict {
				return Result{}, fmt.Errorf("KV column %q is not DICT", parts[0])
			}
			m, _ := values[idx].Extra.(map[string]Value)
			next := cloneDict(m)
			cur := next
			for _, p := range parts[1 : len(parts)-1] {
				child, _ := cur[p].Extra.(map[string]Value)
				child = cloneDict(child)
				cur[p] = Value{Kind: TypeDict, Extra: child}
				cur = child
			}
			cur[parts[len(parts)-1]] = v
			values[idx] = Value{Kind: TypeDict, Extra: next}
		}
		if err := coerceKVRow(def, values); err != nil {
			return Result{}, err
		}
		if err := st.Put(def, row.Key, values, expireAt); err != nil {
			return Result{}, err
		}
		affected++
	}
	return Result{RowsAffected: affected}, nil
}

func (d *DB) kvDeleteX(s *xdelete, args []any, tx *Tx) (Result, error) {
	if tx != nil && !tx.implicit {
		return Result{}, wrapError(ErrorInvalid, ErrInvalid, "KV tables do not support explicit transactions")
	}
	def, ok := d.kvDefByName(s.Table)
	if !ok {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "KV table %q does not exist", s.Table)
	}
	if s.Where == nil {
		return Result{}, fmt.Errorf("DELETE FROM KV requires a WHERE clause; use TRUNCATE TABLE to clear")
	}
	st, err := d.KVTableStore()
	if err != nil {
		return Result{}, err
	}
	rows, err := st.Scan(def, "", 0)
	if err != nil {
		return Result{}, err
	}
	env := &evalEnv{db: d, args: args}
	affected := int64(0)
	for _, row := range rows {
		rc := kvRowContext(def, row)
		v, err := evalX(s.Where, rc, env)
		if err != nil {
			return Result{}, err
		}
		if !truthy(v) {
			continue
		}
		ok, err := st.Delete(def, row.Key)
		if err != nil {
			return Result{}, err
		}
		if ok {
			affected++
		}
	}
	return Result{RowsAffected: affected}, nil
}

func evalKVExpr(e xexpr, rc *rowCtx, env *evalEnv) (Value, error) {
	if c, ok := e.(*colExpr); ok && c.Table != "" {
		base, found := rc.get("", c.Table)
		if found {
			name := c.Name
			parts := strings.Split(name, ".")
			for _, p := range parts {
				if base.Kind != TypeDict {
					return NullValue(), nil
				}
				m, _ := base.Extra.(map[string]Value)
				v, ok := m[p]
				if !ok {
					return NullValue(), nil
				}
				base = v
			}
			return base, nil
		}
	}
	return evalX(e, rc, env)
}

func (d *DB) selectKVX(ctx context.Context, s *xselect, args []any, tx *Tx) (ResultSet, error, bool) {
	if len(s.From) != 1 || s.From[0].Join != "" || len(s.CTEs) > 0 || s.SetOp != "" {
		return ResultSet{}, nil, false
	}
	def, ok := d.kvDefByName(s.From[0].Name)
	if !ok {
		return ResultSet{}, nil, false
	}
	if tx != nil && !tx.implicit {
		return ResultSet{}, wrapError(ErrorInvalid, ErrInvalid, "KV tables do not support explicit transactions"), true
	}
	if s.Distinct || len(s.GroupBy) > 0 || s.Having != nil || len(s.OrderBy) > 0 || s.Fetch != nil {
		return ResultSet{}, fmt.Errorf("KV SELECT supports only projection, WHERE, LIMIT and OFFSET"), true
	}
	st, err := d.KVTableStore()
	if err != nil {
		return ResultSet{}, err, true
	}
	rows, err := st.Scan(def, "", 0)
	if err != nil {
		return ResultSet{}, err, true
	}
	env := &evalEnv{db: d, args: args, ctx: ctx}
	var out []Row
	for _, row := range rows {
		rc := kvRowContext(def, row)
		if s.Where != nil {
			v, err := evalX(s.Where, rc, env)
			if err != nil {
				return ResultSet{}, err, true
			}
			if !truthy(v) {
				continue
			}
		}
		var proj []Value
		for _, p := range s.Proj {
			if p.Star {
				proj = append(proj, rc.values...)
				continue
			}
			v, err := evalKVExpr(p.E, rc, env)
			if err != nil {
				return ResultSet{}, err, true
			}
			proj = append(proj, v)
		}
		out = append(out, proj)
	}
	limit, offset := 0, 0
	if s.Limit != nil {
		v, err := evalX(s.Limit, &rowCtx{}, env)
		if err != nil {
			return ResultSet{}, err, true
		}
		limit = int(v.I)
	}
	if s.Offset != nil {
		v, err := evalX(s.Offset, &rowCtx{}, env)
		if err != nil {
			return ResultSet{}, err, true
		}
		offset = int(v.I)
	}
	if offset > len(out) {
		offset = len(out)
	}
	if offset > 0 {
		out = out[offset:]
	}
	if limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	cols := []string{}
	for _, p := range s.Proj {
		if p.Star {
			cols = append(cols, kvRowContext(def, KVRow{Values: make(Row, len(def.Columns))}).names...)
			continue
		}
		if p.Alias != "" {
			cols = append(cols, p.Alias)
		} else if c, ok := p.E.(*colExpr); ok {
			cols = append(cols, c.Name)
		} else {
			cols = append(cols, "expr")
		}
	}
	return ResultSet{Columns: cols, Rows: out}, nil, true
}

func coerceKVRow(def KVTableDef, row Row) error {
	for i, c := range def.Columns {
		v := row[i]
		if v.IsNull() {
			continue
		}
		switch c.Type {
		case TypeSmallInt, TypeInteger, TypeBigInt:
			switch v.Kind {
			case TypeSmallInt, TypeInteger, TypeBigInt:
				v.Kind = c.Type
			default:
				return fmt.Errorf("KV column %q expects integer, got %s", c.Name, v.Kind.Name())
			}
		case TypeReal, TypeDouble:
			switch v.Kind {
			case TypeSmallInt, TypeInteger, TypeBigInt:
				v = Value{Kind: c.Type, F: float64(v.I)}
			case TypeReal, TypeDouble:
				v.Kind = c.Type
			default:
				return fmt.Errorf("KV column %q expects number, got %s", c.Name, v.Kind.Name())
			}
		case TypeText, TypeVarChar, TypeChar:
			switch v.Kind {
			case TypeText, TypeVarChar, TypeChar:
				v.Kind = c.Type
			default:
				return fmt.Errorf("KV column %q expects text, got %s", c.Name, v.Kind.Name())
			}
		case TypeBytea:
			switch v.Kind {
			case TypeBytea:
				// already binary
			case TypeText, TypeVarChar, TypeChar:
				v = Value{Kind: TypeBytea, B: []byte(v.S)}
			default:
				return fmt.Errorf("KV column %q expects bytea, got %s", c.Name, v.Kind.Name())
			}
		}
		row[i] = v
	}
	return nil
}
