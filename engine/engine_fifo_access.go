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
	var f *fifoEngine
	var err error
	if d.readOnly {
		f, err = openFIFOEngineReadOnly(d.dir)
	} else {
		size := d.fifoPageSizeOption
		if size == 0 {
			size = fifoDefaultPageSize
		}
		f, err = openFIFOEngine(d.dir, size)
	}
	if err != nil {
		return nil, err
	}
	f.spaceID = d.masterSpaceID("fifo", "main")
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
	if _, err := os.Stat(filepath.Join(d.dir, "main.mq")); err != nil {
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
	if size, err := readPageSizeHint(filepath.Join(d.dir, "main.mq")); err == nil {
		return size
	}
	if opt > 0 {
		return opt
	}
	return fifoDefaultPageSize
}

// FIFOQueueInfo is the catalog view of one FIFO queue.
type FIFOQueueInfo struct {
	Name         string
	Columns      []ColumnInfo
	Capacity     uint32
	DelaySeconds uint32
	LeaseSeconds uint32
	Retry        uint32
	FailAction   string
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

// FIFOQueues returns queue definitions for Web/CLI introspection. Read-only
// handles report none until FIFO read-only open is implemented.
func (d *DB) FIFOQueues() ([]FIFOQueueInfo, error) {
	f := d.fifoEngineIfExists()
	if f == nil {
		return nil, nil
	}
	f.readMu.RLock()
	defer f.readMu.RUnlock()
	names := sortedKeys(f.queues)
	out := make([]FIFOQueueInfo, 0, len(names))
	for _, name := range names {
		q := f.queues[name]
		cols := make([]ColumnInfo, 0, len(q.Columns))
		for _, c := range q.Columns {
			cols = append(cols, ColumnInfo{
				Name:     c.Name,
				Type:     c.Type.Name(),
				Nullable: c.Nullable,
				Length:   c.Length,
			})
		}
		out = append(out, FIFOQueueInfo{
			Name: q.Name, Columns: cols, Capacity: q.Capacity, DelaySeconds: q.DelaySeconds,
			LeaseSeconds: q.LeaseSeconds, Retry: q.Retry, FailAction: fifoFailActionName(q.FailAction),
		})
	}
	return out, nil
}

// fifoQueuesIfAny is the metadata helper; it opens FIFO only if it exists.
func (d *DB) fifoQueuesIfAny() []FIFOQueueInfo {
	f := d.fifoEngineIfExists()
	if f == nil {
		return nil
	}
	infos, _ := d.FIFOQueues()
	return infos
}

// isFIFOQueue reports whether name resolves to a FIFO queue.
func (d *DB) isFIFOQueue(name string) bool {
	_, _, ok, err := d.fifoQueueForRead(name)
	return err == nil && ok
}

// fifoRelationCounts walks a SELECT tree and counts FIFO vs other relations.
func (d *DB) fifoRelationCounts(s *xselect) (fifo, other int) {
	if s == nil {
		return 0, 0
	}
	for _, f := range s.From {
		if f.Sub != nil {
			a, b := d.fifoRelationCounts(f.Sub)
			fifo += a
			other += b
			continue
		}
		if d.isFIFOQueue(f.Name) {
			fifo++
		} else {
			other++
		}
	}
	for _, cte := range s.CTEs {
		a, b := d.fifoRelationCounts(cte.Query)
		fifo += a
		other += b
	}
	a, b := d.fifoRelationCounts(s.SetRight)
	return fifo + a, other + b
}

// checkFIFOMixing rejects joins/mixed relations involving FIFO queues: FIFO is
// an independent engine with its own transactions and snapshots.
func (d *DB) checkFIFOMixing(s *xselect) error {
	fifo, other := d.fifoRelationCounts(s)
	if fifo == 0 {
		return nil
	}
	if other > 0 {
		return wrapError(ErrorInvalid, ErrInvalid, "FIFO tables cannot be joined with other tables/engines")
	}
	if fifo > 1 {
		return wrapError(ErrorInvalid, ErrInvalid, "FIFO tables cannot be joined with other tables/engines")
	}
	return nil
}
