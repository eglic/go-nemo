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
	"reflect"
	"strings"
	"sync"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

const driverName = "nss-nemo"

func init() {
	sql.Register(driverName, driver{})
}

type driver struct{}

func (driver) Open(name string) (sqldriver.Conn, error) {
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
	return c.exec(engine.WithSource(ctx, "driver"), query, namedToAny(args))
}

func (c *conn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return c.query(engine.WithSource(ctx, "driver"), query, namedToAny(args))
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
	return &rows{ctx: ctx, rs: rs}, nil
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
	return s.c.exec(engine.WithSource(context.Background(), "driver"), s.query, valuesToAny(args))
}

func (s *stmt) Query(args []sqldriver.Value) (sqldriver.Rows, error) {
	return s.c.query(engine.WithSource(context.Background(), "driver"), s.query, valuesToAny(args))
}

func (s *stmt) ExecContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	return s.c.exec(engine.WithSource(ctx, "driver"), s.query, namedToAny(args))
}

func (s *stmt) QueryContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return s.c.query(engine.WithSource(ctx, "driver"), s.query, namedToAny(args))
}

type rows struct {
	ctx context.Context
	rs  engine.ResultSet
	pos int
}

func (r *rows) Columns() []string { return r.rs.Columns }
func (r *rows) Close() error      { return nil }

func (r *rows) ColumnTypeDatabaseTypeName(index int) string {
	if index >= 0 && index < len(r.rs.ColumnTypes) {
		return r.rs.ColumnTypes[index].String()
	}
	return "TEXT"
}

func (r *rows) ColumnTypeNullable(index int) (bool, bool) { return true, true }

func (r *rows) ColumnTypeScanType(index int) reflect.Type {
	if index >= 0 && index < len(r.rs.ColumnTypes) {
		switch r.rs.ColumnTypes[index] {
		case engine.TypeSmallInt, engine.TypeInteger, engine.TypeBigInt:
			return reflect.TypeOf(int64(0))
		case engine.TypeReal, engine.TypeDouble:
			return reflect.TypeOf(float64(0))
		case engine.TypeBoolean:
			return reflect.TypeOf(false)
		case engine.TypeDate, engine.TypeTime, engine.TypeTimestamp, engine.TypeTimestampTZ:
			return reflect.TypeOf(time.Time{})
		case engine.TypeBytes, engine.TypeUUID:
			return reflect.TypeOf([]byte(nil))
		case engine.TypePoint:
			return reflect.TypeOf("")
		}
	}
	return reflect.TypeOf("")
}

func (r *rows) Next(dest []sqldriver.Value) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if r.pos >= len(r.rs.Rows) {
		return io.EOF
	}
	row := r.rs.Rows[r.pos]
	if len(dest) < len(row) {
		return fmt.Errorf("destination slice too short: need %d, got %d", len(row), len(dest))
	}
	for i, v := range row {
		value, err := toDriverValue(v)
		if err != nil {
			return err
		}
		dest[i] = value
	}
	r.pos++
	return nil
}

func toDriverValue(v engine.Value) (sqldriver.Value, error) {
	switch v.Kind {
	case engine.TypeNull:
		return nil, nil
	case engine.TypeSmallInt, engine.TypeInteger, engine.TypeBigInt:
		return v.I, nil
	case engine.TypeDate, engine.TypeTime, engine.TypeTimestamp, engine.TypeTimestampTZ:
		t, err := engine.TemporalValue(v)
		if err != nil {
			return nil, err
		}
		return t, nil
	case engine.TypeReal, engine.TypeDouble:
		return v.F, nil
	case engine.TypeNumeric:
		// v.F is zero for scaled integers; the string is the exact value.
		return v.String(), nil
	case engine.TypeJSONB:
		// JSONB values carry a document node; hand the JSON text to database/sql.
		return v.String(), nil
	case engine.TypeChar, engine.TypeVarChar, engine.TypeText, engine.TypeBit,
		engine.TypeVarBit, engine.TypeInet, engine.TypeCidr, engine.TypeMacAddr,
		engine.TypeRange:
		return v.S, nil
	case engine.TypeBool:
		return v.I != 0, nil
	case engine.TypeBytes, engine.TypeUUID:
		return append([]byte(nil), v.B...), nil
	case engine.TypePoint:
		return v.String(), nil
	default:
		return nil, nil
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
