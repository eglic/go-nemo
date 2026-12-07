// SPDX-License-Identifier: MIT

// Package main exposes nss-nemo through a small C ABI so CPython can drive it
// via ctypes. The ABI deliberately uses JSON for the variable-width boundary;
// all durable state stays inside the Go engine.
package main

/*
#include <stdlib.h>
#include <stdint.h>
*/
import "C"

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

type dbHandle struct {
	db *engine.DB
	mu sync.Mutex
	tx map[uint64]*engine.Tx
}

var (
	registryMu sync.RWMutex
	registry          = make(map[uint64]*dbHandle)
	nextHandle uint64 = 1
)

func getHandle(id uint64) *dbHandle {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return registry[id]
}

//export nemo_open
func nemo_open(path *C.char) C.uint64_t {
	dir := C.GoString(path)
	if filepath.Base(dir) == "data.nm" {
		dir = filepath.Dir(dir)
	}
	db, err := engine.Open(dir)
	if err != nil {
		return 0
	}
	registryMu.Lock()
	id := nextHandle
	nextHandle++
	registry[id] = &dbHandle{db: db, tx: make(map[uint64]*engine.Tx)}
	registryMu.Unlock()
	return C.uint64_t(id)
}

//export nemo_close
func nemo_close(id C.uint64_t) C.int {
	registryMu.Lock()
	h := registry[uint64(id)]
	delete(registry, uint64(id))
	registryMu.Unlock()
	if h == nil {
		return 0
	}
	if err := h.db.Close(); err != nil {
		return 0
	}
	return 1
}

//export nemo_flush
func nemo_flush(id C.uint64_t) C.int {
	h := getHandle(uint64(id))
	if h == nil {
		return 0
	}
	if err := h.db.Flush(); err != nil {
		return 0
	}
	return 1
}

//export nemo_checkpoint
func nemo_checkpoint(id C.uint64_t) C.int {
	h := getHandle(uint64(id))
	if h == nil {
		return 0
	}
	if err := h.db.Checkpoint(); err != nil {
		return 0
	}
	return 1
}

//export nemo_begin
func nemo_begin(id C.uint64_t) C.uint64_t {
	h := getHandle(uint64(id))
	if h == nil {
		return 0
	}
	tx, err := h.db.Begin()
	if err != nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	txID := uint64(1)
	for h.tx[txID] != nil {
		txID++
	}
	h.tx[txID] = tx
	return C.uint64_t(txID)
}

//export nemo_commit
func nemo_commit(id, txid C.uint64_t) C.int {
	h := getHandle(uint64(id))
	if h == nil {
		return 0
	}
	h.mu.Lock()
	tx := h.tx[uint64(txid)]
	delete(h.tx, uint64(txid))
	h.mu.Unlock()
	if tx == nil {
		return 0
	}
	if err := tx.Commit(); err != nil {
		return 0
	}
	return 1
}

//export nemo_rollback
func nemo_rollback(id, txid C.uint64_t) C.int {
	h := getHandle(uint64(id))
	if h == nil {
		return 0
	}
	h.mu.Lock()
	tx := h.tx[uint64(txid)]
	delete(h.tx, uint64(txid))
	h.mu.Unlock()
	if tx == nil {
		return 0
	}
	if err := tx.Rollback(); err != nil {
		return 0
	}
	return 1
}

//export nemo_exec
func nemo_exec(id, txid C.uint64_t, sql, paramsJSON *C.char) *C.char {
	h := getHandle(uint64(id))
	if h == nil {
		return makeJSON(map[string]any{"error": "invalid database handle"})
	}
	var args []any
	if paramsJSON != nil {
		raw := C.GoString(paramsJSON)
		if raw != "" && raw != "null" {
			if err := json.Unmarshal([]byte(raw), &args); err != nil {
				return makeJSON(map[string]any{"error": err.Error()})
			}
		}
	}
	for i, v := range args {
		if f, ok := v.(float64); ok && f == float64(int64(f)) {
			args[i] = int64(f)
		}
	}
	var tx *engine.Tx
	if txid != 0 {
		h.mu.Lock()
		tx = h.tx[uint64(txid)]
		h.mu.Unlock()
		if tx == nil {
			return makeJSON(map[string]any{"error": "invalid transaction handle"})
		}
	}
	query := C.GoString(sql)
	ctx := context.Background()
	var rs engine.ResultSet
	var res engine.Result
	var err error
	if isSelect(query) {
		if tx != nil {
			rs, err = tx.Query(ctx, query, args)
		} else {
			rs, err = h.db.Query(ctx, query, args)
		}
	} else {
		if tx != nil {
			res, err = tx.Exec(ctx, query, args)
		} else {
			res, err = h.db.Exec(ctx, query, args)
		}
	}
	if err != nil {
		return makeJSON(map[string]any{"error": err.Error()})
	}
	columns := rs.Columns
	if columns == nil {
		columns = []string{}
	}
	out := map[string]any{
		"columns":        columns,
		"rows":           encodeRows(rs.Rows),
		"affected_rows":  res.RowsAffected,
		"last_insert_id": res.LastInsertID,
		"has_rows":       len(rs.Rows) > 0,
	}
	return makeJSON(out)
}

func isSelect(sql string) bool {
	q := strings.ToUpper(strings.TrimSpace(sql))
	if len(q) >= 6 && q[:6] == "SELECT" {
		return true
	}
	if len(q) >= 4 && q[:4] == "WITH" {
		return true
	}
	// DML with RETURNING produces a result set even though it is not SELECT.
	return strings.Contains(q, " RETURNING")
}

func encodeRows(rows []engine.Row) [][]any {
	out := make([][]any, 0, len(rows))
	for _, r := range rows {
		row := make([]any, 0, len(r))
		for _, v := range r {
			row = append(row, encodeValue(v))
		}
		out = append(out, row)
	}
	return out
}

func encodeValue(v engine.Value) any {
	if v.IsNull() {
		return nil
	}
	switch v.Kind {
	case engine.TypeBoolean:
		return v.I != 0
	case engine.TypeSmallInt, engine.TypeInteger, engine.TypeBigInt,
		engine.TypeDate, engine.TypeTime, engine.TypeTimestamp, engine.TypeTimestampTZ:
		return v.I
	case engine.TypeReal, engine.TypeDouble:
		return v.F
	case engine.TypeBytea, engine.TypeUUID:
		return v.String()
	case engine.TypeArray:
		if a, ok := v.Extra.([]engine.Value); ok {
			out := make([]any, 0, len(a))
			for _, e := range a {
				out = append(out, encodeValue(e))
			}
			return out
		}
	case engine.TypeDict:
		if m, ok := v.Extra.(map[string]engine.Value); ok {
			out := make(map[string]any, len(m))
			for k, e := range m {
				out[k] = encodeValue(e)
			}
			return out
		}
	case engine.TypeJSON, engine.TypeJSONB:
		if v.S != "" {
			var decoded any
			if json.Unmarshal([]byte(v.S), &decoded) == nil {
				return decoded
			}
		}
	}
	return v.String()
}

func makeJSON(v any) *C.char {
	b, err := json.Marshal(v)
	if err != nil {
		b = []byte(`{"error":"internal json error"}`)
	}
	return (*C.char)(C.CString(string(b)))
}

//export nemo_version
func nemo_version() *C.char {
	return C.CString(engine.EngineVersion())
}

//export nemo_free_string
func nemo_free_string(p *C.char) {
	if p != nil {
		C.free(unsafe.Pointer(p))
	}
}

func main() {}
