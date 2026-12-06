package engine

import (
	"context"
	"fmt"
	"strings"
)

// Exec executes a non-query statement.
func (d *DB) Exec(ctx context.Context, query string, args []any) (Result, error) {
	return d.exec(ctx, query, args, nil)
}

// Query executes a SELECT statement.
func (d *DB) Query(ctx context.Context, query string, args []any) (ResultSet, error) {
	return d.query(ctx, query, args, nil)
}

func (d *DB) exec(ctx context.Context, query string, args []any, tx *Tx) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	st, err := parseX(query)
	if err != nil {
		return Result{}, err
	}
	return d.execX(ctx, st, args, tx)
}

func (d *DB) query(ctx context.Context, query string, args []any, tx *Tx) (ResultSet, error) {
	if err := ctx.Err(); err != nil {
		return ResultSet{}, err
	}
	st, err := parseX(query)
	if err != nil {
		return ResultSet{}, err
	}
	return d.queryX(ctx, st, args, tx)
}

func (d *DB) createTable(s *createStmt) (Result, error) {
	name := strings.ToLower(s.Name)
	d.mu.Lock()
	if _, ok := d.tables[name]; ok {
		d.mu.Unlock()
		return Result{}, fmt.Errorf("table %q already exists", s.Name)
	}
	t := &Table{Name: name, Cols: append([]Column(nil), s.Cols...)}
	d.tables[name] = t
	d.mu.Unlock()
	if err := d.Flush(); err != nil {
		d.mu.Lock()
		delete(d.tables, name)
		d.mu.Unlock()
		return Result{}, err
	}
	return Result{}, nil
}

func resolveExpr(e expr, args []any) (Value, error) {
	if !e.HasValue {
		return NullValue(), fmt.Errorf("expression has no value")
	}
	if !e.IsParam {
		return e.Lit, nil
	}
	if e.Param < 0 || e.Param >= len(args) {
		return NullValue(), fmt.Errorf("parameter $%d out of range (got %d args)", e.Param+1, len(args))
	}
	return ValueFromAny(args[e.Param])
}

func (d *DB) insert(s *insertStmt, args []any, tx *Tx) (Result, error) {
	t, err := d.table(s.Table)
	if err != nil {
		return Result{}, err
	}
	if len(s.Values) != len(t.Cols) && len(s.Cols) == 0 {
		return Result{}, fmt.Errorf("expected %d values, got %d", len(t.Cols), len(s.Values))
	}
	values := make([]Value, len(t.Cols))
	for i, e := range s.Values {
		v, err := resolveExpr(e, args)
		if err != nil {
			return Result{}, err
		}
		if len(s.Cols) > 0 {
			if i >= len(s.Cols) {
				return Result{}, fmt.Errorf("too many values")
			}
			colIdx := -1
			for j, c := range t.Cols {
				if c.Name == strings.ToLower(s.Cols[i]) {
					colIdx = j
					break
				}
			}
			if colIdx < 0 {
				return Result{}, fmt.Errorf("unknown column %q", s.Cols[i])
			}
			values[colIdx] = v
		} else {
			values[i] = v
		}
	}

	t.mu.Lock()
	row := cloneRow(values)
	flag := uint8(flagCommitted)
	if tx != nil {
		flag = 0
	}
	idx := len(t.Rows)
	if err := d.appendWAL(walRecord{Type: "insert", Table: t.Name, Row: row, Flag: flag}, tx == nil); err != nil {
		return Result{}, err
	}
	t.Rows = append(t.Rows, row)
	t.Flags = append(t.Flags, flag)
	if tx != nil {
		tx.mu.Lock()
		tx.pending[t.Name] = append(tx.pending[t.Name], idx)
		tx.mu.Unlock()
	}
	t.mu.Unlock()
	if tx == nil {
		if err := d.Flush(); err != nil {
			return Result{}, err
		}
	}
	return Result{RowsAffected: 1}, nil
}
