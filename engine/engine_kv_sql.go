// SPDX-License-Identifier: MIT

package engine

// SQL surface for the KV engine: scalar functions plus KV SCAN/STAT/COMPACT.
// KV is autocommit-only and never participates in NEMO transactions.

import (
	"context"
	"fmt"
	"strconv"
)

func (d *DB) kvCheckEnv(env *evalEnv) error {
	if env.tx != nil && !env.tx.implicit {
		return wrapError(ErrorInvalid, ErrInvalid, "KV does not support explicit transactions")
	}
	return nil
}

// kvEngineForRead returns nil when kv.nm does not exist (read paths treat it
// as empty instead of failing).
func (d *DB) kvEngineForRead() (*kvEngine, error) {
	return d.kvEngineIfExists(), nil
}

func (d *DB) evalKVFunction(name string, args []Value, env *evalEnv) (Value, error) {
	if err := d.kvCheckEnv(env); err != nil {
		return NullValue(), err
	}
	need := func(n int) error {
		if len(args) < n {
			return fmt.Errorf("%s requires %d argument(s)", name, n)
		}
		return nil
	}
	switch name {
	case "kv_set":
		if err := need(2); err != nil {
			return NullValue(), err
		}
		ttl := int64(0)
		if len(args) > 2 && !args[2].IsNull() {
			ttl = int64(valueNumber(args[2]))
			if ttl < 0 {
				return NullValue(), fmt.Errorf("kv_set ttl must be >= 0")
			}
		}
		k, err := d.KVEngine()
		if err != nil {
			return NullValue(), err
		}
		if err := k.Set(args[0].String(), []byte(args[1].String()), ttl); err != nil {
			return NullValue(), err
		}
		return IntValue(1), nil
	case "kv_get":
		if err := need(1); err != nil {
			return NullValue(), err
		}
		k, err := d.kvEngineForRead()
		if err != nil {
			return NullValue(), err
		}
		if k == nil {
			return NullValue(), nil
		}
		e, ok := k.Get(args[0].String())
		if !ok {
			return NullValue(), nil
		}
		return StringValue(string(e.Value)), nil
	case "kv_del":
		if err := need(1); err != nil {
			return NullValue(), err
		}
		k, err := d.KVEngine()
		if err != nil {
			return NullValue(), err
		}
		ok, err := k.Delete(args[0].String())
		if err != nil {
			return NullValue(), err
		}
		if ok {
			return IntValue(1), nil
		}
		return IntValue(0), nil
	case "kv_exists":
		if err := need(1); err != nil {
			return NullValue(), err
		}
		k, err := d.kvEngineForRead()
		if err != nil {
			return NullValue(), err
		}
		if k == nil {
			return BoolValue(false), nil
		}
		return BoolValue(k.Exists(args[0].String())), nil
	case "kv_ttl":
		if err := need(1); err != nil {
			return NullValue(), err
		}
		k, err := d.kvEngineForRead()
		if err != nil {
			return NullValue(), err
		}
		if k == nil {
			return NullValue(), nil
		}
		ttl, ok := k.TTL(args[0].String())
		if !ok {
			return NullValue(), nil
		}
		return IntValue(ttl), nil
	case "kv_incr":
		if err := need(1); err != nil {
			return NullValue(), err
		}
		delta := int64(1)
		if len(args) > 1 && !args[1].IsNull() {
			delta = int64(valueNumber(args[1]))
		}
		k, err := d.KVEngine()
		if err != nil {
			return NullValue(), err
		}
		cur := int64(0)
		if e, ok := k.Get(args[0].String()); ok {
			cur, err = strconv.ParseInt(string(e.Value), 10, 64)
			if err != nil {
				return NullValue(), fmt.Errorf("kv_incr: value of %q is not an integer", args[0].String())
			}
		}
		next := cur + delta
		if err := k.Set(args[0].String(), []byte(strconv.FormatInt(next, 10)), 0); err != nil {
			return NullValue(), err
		}
		return IntValue(next), nil
	}
	return NullValue(), fmt.Errorf("unknown KV function %q", name)
}

func (d *DB) kvStatementX(ctx context.Context, s *xkv, args []any) (ResultSet, Result, error) {
	k, err := d.kvEngineForRead()
	if err != nil {
		return ResultSet{}, Result{}, err
	}
	if k == nil {
		switch s.Kind {
		case "SCAN":
			return ResultSet{Columns: []string{"key", "value", "expire_at"}}, Result{}, nil
		case "STAT":
			return ResultSet{Columns: []string{"keys", "bytes", "expired"}, Rows: []Row{{IntValue(0), IntValue(0), IntValue(0)}}}, Result{}, nil
		default:
			return ResultSet{}, Result{}, wrapError(ErrorNotFound, ErrNotFound, "KV engine is empty")
		}
	}
	switch s.Kind {
	case "SCAN":
		entries, err := k.Scan(s.Prefix, s.Limit)
		if err != nil {
			return ResultSet{}, Result{}, err
		}
		rs := ResultSet{Columns: []string{"key", "value", "expire_at"}}
		for _, e := range entries {
			rs.Rows = append(rs.Rows, Row{StringValue(e.Key), StringValue(string(e.Value)), IntValue(e.ExpireAt)})
		}
		return rs, Result{}, nil
	case "STAT":
		st, err := k.Stats()
		if err != nil {
			return ResultSet{}, Result{}, err
		}
		return ResultSet{
			Columns: []string{"keys", "bytes", "expired"},
			Rows:    []Row{{IntValue(int64(st.Keys)), IntValue(st.Bytes), IntValue(int64(st.Expired))}},
		}, Result{}, nil
	case "COMPACT":
		if err := k.Compact(); err != nil {
			return ResultSet{}, Result{}, err
		}
		return ResultSet{Columns: []string{"affected"}, Rows: []Row{{IntValue(1)}}}, Result{RowsAffected: 1}, nil
	}
	return ResultSet{}, Result{}, fmt.Errorf("unsupported KV operation %q", s.Kind)
}
