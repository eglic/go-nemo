// SPDX-License-Identifier: MIT

// Package nssnemo provides a database/sql driver for the nss-nemo engine.
package nssnemo

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

const driverName = "nss-nemo"

func init() {
	sql.Register(driverName, nssDriver{})
}

type nssDriver struct{}

func (nssDriver) Open(name string) (sqldriver.Conn, error) {
	h, err := acquire(name)
	if err != nil {
		return nil, err
	}
	return &conn{h: h}, nil
}

// DSN is either a directory path, "file:<path>" or "nss-nemo://<path>".
func normalizeDSN(name string) (string, error) {
	s := strings.TrimSpace(name)
	s = strings.TrimPrefix(s, "nss-nemo://")
	s = strings.TrimPrefix(s, "file:")
	if s == "" {
		return "", errors.New("nss-nemo DSN must contain a database directory")
	}
	return filepath.Abs(s)
}

type handle struct {
	dir  string
	db   *engine.DB
	refs int
}

var registry = struct {
	sync.Mutex
	m map[string]*handle
}{m: make(map[string]*handle)}

func acquire(name string) (*handle, error) {
	dir, err := normalizeDSN(name)
	if err != nil {
		return nil, err
	}
	registry.Lock()
	defer registry.Unlock()
	if h, ok := registry.m[dir]; ok {
		h.refs++
		return h, nil
	}
	db, err := engine.Open(dir)
	if err != nil {
		return nil, err
	}
	h := &handle{dir: dir, db: db, refs: 1}
	registry.m[dir] = h
	return h, nil
}

func release(h *handle) error {
	registry.Lock()
	h.refs--
	if h.refs > 0 {
		registry.Unlock()
		return nil
	}
	delete(registry.m, h.dir)
	registry.Unlock()
	return h.db.Close()
}

type conn struct {
	h  *handle
	tx *engine.Tx
}

func (c *conn) Prepare(query string) (sqldriver.Stmt, error) {
	return &stmt{c: c, query: query}, nil
}

func (c *conn) Close() error {
	if c.tx != nil {
		_ = c.tx.Rollback()
		c.tx = nil
	}
	return release(c.h)
}

func (c *conn) Begin() (sqldriver.Tx, error) {
	return c.BeginTx(context.Background(), sqldriver.TxOptions{})
}

func (c *conn) BeginTx(ctx context.Context, opts sqldriver.TxOptions) (sqldriver.Tx, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.tx != nil {
		return nil, errors.New("a transaction is already active on this connection")
	}
	if opts.ReadOnly {
		return nil, errors.New("read-only transactions are not supported yet")
	}
	tx, err := c.h.db.Begin()
	if err != nil {
		return nil, err
	}
	c.tx = tx
	return &txWrapper{c: c, tx: tx}, nil
}

func (c *conn) Ping(ctx context.Context) error {
	return ctx.Err()
}

func (c *conn) ExecContext(ctx context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	return c.exec(ctx, query, namedToAny(args))
}

func (c *conn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return c.query(ctx, query, namedToAny(args))
}

func (c *conn) exec(ctx context.Context, query string, args []any) (sqldriver.Result, error) {
	var (
		res engine.Result
		err error
	)
	if c.tx != nil {
		res, err = c.tx.Exec(ctx, query, args)
	} else {
		res, err = c.h.db.Exec(ctx, query, args)
	}
	if err != nil {
		return nil, err
	}
	return &result{r: res}, nil
}

func (c *conn) query(ctx context.Context, query string, args []any) (sqldriver.Rows, error) {
	var (
		rs  engine.ResultSet
		err error
	)
	if c.tx != nil {
		rs, err = c.tx.Query(ctx, query, args)
	} else {
		rs, err = c.h.db.Query(ctx, query, args)
	}
	if err != nil {
		return nil, err
	}
	return &rows{rs: rs}, nil
}

type result struct{ r engine.Result }

func (r *result) LastInsertId() (int64, error) { return r.r.LastInsertID, nil }
func (r *result) RowsAffected() (int64, error) { return r.r.RowsAffected, nil }

type stmt struct {
	c     *conn
	query string
}

func (s *stmt) Close() error  { return nil }
func (s *stmt) NumInput() int { return -1 }

func (s *stmt) Exec(args []sqldriver.Value) (sqldriver.Result, error) {
	return s.c.exec(context.Background(), s.query, valuesToAny(args))
}

func (s *stmt) Query(args []sqldriver.Value) (sqldriver.Rows, error) {
	return s.c.query(context.Background(), s.query, valuesToAny(args))
}

func (s *stmt) ExecContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	return s.c.exec(ctx, s.query, namedToAny(args))
}

func (s *stmt) QueryContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return s.c.query(ctx, s.query, namedToAny(args))
}

type rows struct {
	rs  engine.ResultSet
	pos int
}

func (r *rows) Columns() []string { return r.rs.Columns }
func (r *rows) Close() error      { return nil }

func (r *rows) Next(dest []sqldriver.Value) error {
	if r.pos >= len(r.rs.Rows) {
		return io.EOF
	}
	row := r.rs.Rows[r.pos]
	if len(dest) < len(row) {
		return fmt.Errorf("destination slice too short: need %d, got %d", len(row), len(dest))
	}
	for i, v := range row {
		dest[i] = toDriverValue(v)
	}
	r.pos++
	return nil
}

func toDriverValue(v engine.Value) sqldriver.Value {
	switch v.Kind {
	case engine.TypeNull:
		return nil
	case engine.TypeSmallInt, engine.TypeInteger, engine.TypeBigInt,
		engine.TypeDate, engine.TypeTime, engine.TypeTimestamp, engine.TypeTimestampTZ:
		return v.I
	case engine.TypeReal, engine.TypeDouble, engine.TypeNumeric:
		return v.F
	case engine.TypeChar, engine.TypeVarChar, engine.TypeText, engine.TypeJSON,
		engine.TypeJSONB, engine.TypeBit, engine.TypeVarBit, engine.TypeInet,
		engine.TypeCidr, engine.TypeMacAddr, engine.TypeRange:
		return v.S
	case engine.TypeBool:
		return v.I != 0
	case engine.TypeBytes, engine.TypeUUID:
		return append([]byte(nil), v.B...)
	default:
		return nil
	}
}

type txWrapper struct {
	mu   sync.Mutex
	c    *conn
	tx   *engine.Tx
	done bool
}

func (t *txWrapper) Commit() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return errors.New("transaction already finished")
	}
	t.done = true
	err := t.tx.Commit()
	t.c.tx = nil
	return err
}

func (t *txWrapper) Rollback() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return errors.New("transaction already finished")
	}
	t.done = true
	err := t.tx.Rollback()
	t.c.tx = nil
	return err
}

func namedToAny(args []sqldriver.NamedValue) []any {
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = a.Value
	}
	return out
}

func valuesToAny(args []sqldriver.Value) []any {
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = a
	}
	return out
}
