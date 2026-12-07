// SPDX-License-Identifier: MIT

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
	rs, err := d.queryX(ctx, st, args, tx)
	if err == nil {
		rs.ensureColumnTypes()
	}
	return rs, err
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
