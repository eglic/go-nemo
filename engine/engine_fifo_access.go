// SPDX-License-Identifier: MIT

package engine

// DB-level access to the FIFO engine. FIFO files are independent of NEMO:
// they have their own pages/WAL and never participate in NEMO transactions.

import (
	"fmt"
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
	d.markFileExists(filepath.Join(d.dir, "main.mq"))
	return f, nil
}

// fifoSpaceEngine opens (once) the engine for a FIFO space; main keeps using
// FIFOEngine so its single-file behavior is unchanged.
func (d *DB) fifoSpaceEngine(sp MasterSpace) (*fifoEngine, error) {
	if sp.Engine != "fifo" {
		return nil, fmt.Errorf("space %s.%s is not a FIFO space", sp.Engine, sp.Name)
	}
	if mainID := d.masterSpaceID("fifo", "main"); mainID != 0 && sp.ID == mainID {
		return d.FIFOEngine()
	}
	d.fifoMu.Lock()
	defer d.fifoMu.Unlock()
	if eng := d.fifoSpaceEngs[sp.ID]; eng != nil {
		return eng, nil
	}
	path := filepath.Join(d.dir, sp.File)
	walDir := filepath.Join(d.dir, "wal", fmt.Sprintf("fifo-%d", sp.ID))
	var eng *fifoEngine
	var err error
	if d.readOnly {
		eng, err = openFIFOEngineReadOnlyAt(d.dir, path, walDir)
	} else {
		eng, err = openFIFOEngineAt(d.dir, path, walDir, sp.PageSize)
	}
	if err != nil {
		return nil, err
	}
	eng.spaceID = sp.ID
	d.fifoSpaceEngs[sp.ID] = eng
	return eng, nil
}

// fifoEngineForTable routes a FIFO table to the engine that owns its space.
func (d *DB) fifoEngineForTable(name string) (*fifoEngine, error) {
	if sp, ok := d.masterSpaceForTable("fifo", name); ok {
		return d.fifoSpaceEngine(sp)
	}
	// Not a registered FIFO table: never create main.mq just to look up a name.
	return d.fifoEngineForTableIfExists(name)
}

// fifoEngineForTableIfExists routes a FIFO queue without creating a file for
// spaces that were never used.
func (d *DB) fifoEngineForTableIfExists(name string) (*fifoEngine, error) {
	sp, ok := d.masterSpaceForTable("fifo", name)
	if !ok {
		return d.fifoEngineIfExists(), nil
	}
	if mainID := d.masterSpaceID("fifo", "main"); mainID != 0 && sp.ID == mainID {
		return d.fifoEngineIfExists(), nil
	}
	if _, err := os.Stat(filepath.Join(d.dir, sp.File)); err != nil {
		return nil, nil
	}
	return d.fifoSpaceEngine(sp)
}

// fifoEngineIfExists opens FIFO only when fifo.nm already exists.
func (d *DB) fifoEngineIfExists() *fifoEngine {
	d.fifoMu.Lock()
	eng := d.fifoEng
	d.fifoMu.Unlock()
	if eng != nil {
		return eng
	}
	if !d.fileExistsCached(filepath.Join(d.dir, "main.mq")) {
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
	Space        string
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
	f, err := d.fifoEngineForTableIfExists(name)
	if err != nil {
		return nil, nil, false, err
	}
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

// fifoEnginesForList opens every FIFO space that already has a file.
func (d *DB) fifoEnginesForList() []*fifoEngine {
	var out []*fifoEngine
	if eng := d.fifoEngineIfExists(); eng != nil {
		out = append(out, eng)
	}
	mainID := d.masterSpaceID("fifo", "main")
	for _, sp := range d.MasterSpaces() {
		if sp.Engine != "fifo" || sp.ID == mainID {
			continue
		}
		if _, err := os.Stat(filepath.Join(d.dir, sp.File)); err != nil {
			continue
		}
		eng, err := d.fifoSpaceEngine(sp)
		if err != nil {
			continue
		}
		out = append(out, eng)
	}
	return out
}

// FIFOQueues returns queue definitions for Web/CLI introspection. Read-only
// handles report none until FIFO read-only open is implemented.
func (d *DB) FIFOQueues() ([]FIFOQueueInfo, error) {
	var out []FIFOQueueInfo
	for _, f := range d.fifoEnginesForList() {
		space := d.masterSpaceName("fifo", f.spaceID)
		f.readMu.RLock()
		names := sortedKeys(f.queues)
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
				Name: q.Name, Space: space, Columns: cols, Capacity: q.Capacity, DelaySeconds: q.DelaySeconds,
				LeaseSeconds: q.LeaseSeconds, Retry: q.Retry, FailAction: fifoFailActionName(q.FailAction),
			})
		}
		f.readMu.RUnlock()
	}
	return out, nil
}

// fifoQueuesIfAny is the metadata helper; it opens FIFO only if it exists.
func (d *DB) fifoQueuesIfAny() []FIFOQueueInfo {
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
