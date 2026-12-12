// SPDX-License-Identifier: MIT

// Package exclusive is the maintenance-only entry point. It bypasses
// nemo.Runtime and opens the engine directly, so it must only be used when no
// managed runtime is active for the directory (the engine lock enforces this).
package exclusive

import (
	"errors"
	"path/filepath"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

// DB is an exclusive maintenance handle.
type DB struct {
	db *engine.DB
}

// Open acquires the directory lock and opens the engine directly. It fails if
// a managed Runtime or another process already holds the directory.
func Open(dir string, opts engine.OpenOptions) (*DB, error) {
	if dir == "" {
		return nil, errors.New("exclusive: database directory is empty")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	db, err := engine.OpenWithOptions(abs, opts)
	if err != nil {
		return nil, err
	}
	return &DB{db: db}, nil
}

// Engine exposes the raw engine handle for maintenance operations
// (checkpoint, vacuum, repair, bulk import).
func (d *DB) Engine() *engine.DB {
	if d == nil {
		return nil
	}
	return d.db
}

// Close closes the exclusive handle and releases the directory lock.
func (d *DB) Close() error {
	if d == nil || d.db == nil {
		return nil
	}
	err := d.db.Close()
	d.db = nil
	return err
}
