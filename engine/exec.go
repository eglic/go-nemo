// SPDX-License-Identifier: MIT

package engine

import "context"

// Exec executes a non-query statement.
func (d *DB) Exec(ctx context.Context, query string, args []any) (Result, error) {
	res, err := d.exec(ctx, query, args, nil)
	if err != nil {
		d.logError(ctx, "exec", err)
	}
	return res, err
}

// Query executes a SELECT statement.
func (d *DB) Query(ctx context.Context, query string, args []any) (ResultSet, error) {
	rs, err := d.query(ctx, query, args, nil)
	if err != nil {
		d.logError(ctx, "query", err)
	}
	return rs, err
}

func (d *DB) exec(ctx context.Context, query string, args []any, tx *Tx) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, wrapError(ErrorCancelled, ErrCancelled, "%v", err)
	}
	st, err := parseX(query)
	if err != nil {
		return Result{}, err
	}
	return d.execX(ctx, st, args, tx)
}

func (d *DB) query(ctx context.Context, query string, args []any, tx *Tx) (ResultSet, error) {
	if err := ctx.Err(); err != nil {
		return ResultSet{}, wrapError(ErrorCancelled, ErrCancelled, "%v", err)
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
