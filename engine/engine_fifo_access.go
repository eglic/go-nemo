// SPDX-License-Identifier: MIT

package engine

// DB-level access to the FIFO engine. FIFO files are independent of NEMO:
// they have their own pages/WAL and never participate in NEMO transactions.

import (
	"os"
	"path/filepath"
	"strings"
)

// FIFOEngine opens (once) the FIFO engine, creating fifo.nm when needed.
func (d *DB) FIFOEngine() (*fifoEngine, error) {
	d.fifoMu.Lock()
	defer d.fifoMu.Unlock()
	if d.fifoEng != nil {
		return d.fifoEng, nil
	}
	if d.readOnly {
		return nil, wrapError(ErrorReadOnly, ErrReadOnly, "FIFO engine requires a read-write database")
	}
	size := d.fifoPageSizeOption
	if size == 0 {
		size = fifoDefaultPageSize
	}
	f, err := openFIFOEngine(d.dir, size)
	if err != nil {
		return nil, err
	}
	d.fifoEng = f
	return f, nil
}

// fifoEngineIfExists opens FIFO only when fifo.nm already exists.
func (d *DB) fifoEngineIfExists() *fifoEngine {
	d.fifoMu.Lock()
	eng := d.fifoEng
	d.fifoMu.Unlock()
	if eng != nil {
		return eng
	}
	if _, err := os.Stat(filepath.Join(d.dir, "fifo.nm")); err != nil {
		return nil
	}
	eng, err := d.FIFOEngine()
	if err != nil {
		return nil
	}
	return eng
}

func (d *DB) fifoPageSize() int {
	d.fifoMu.Lock()
	eng, opt := d.fifoEng, d.fifoPageSizeOption
	d.fifoMu.Unlock()
	if eng != nil {
		return eng.pf.pageSize
	}
	if size, err := readPageSizeHint(filepath.Join(d.dir, "fifo.nm")); err == nil {
		return size
	}
	if opt > 0 {
		return opt
	}
	return fifoDefaultPageSize
}

// FIFOQueueInfo is the catalog view of one FIFO queue.
type FIFOQueueInfo struct {
	Name    string
	Columns []ColumnInfo
}

// FIFOEngineIfAny returns the engine only when fifo.nm already exists.
func (d *DB) FIFOEngineIfAny() *fifoEngine { return d.fifoEngineIfExists() }

// fifoQueueForRead resolves a queue and surfaces engine open errors.
func (d *DB) fifoQueueForRead(name string) (*fifoEngine, *fifoQueue, bool, error) {
	f := d.fifoEngineIfExists()
	if f == nil {
		return nil, nil, false, nil
	}
	q, err := f.queue(name)
	if err != nil {
		if strings.Contains(err.Error(), "does not exist") {
			return f, nil, false, nil
		}
		return f, nil, false, err
	}
	return f, q, true, nil
}
