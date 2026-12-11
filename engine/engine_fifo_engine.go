// SPDX-License-Identifier: MIT

package engine

// FIFO engine: an independent fifo.nm file (default 1KB pages) with its own
// F*.wal. Queues are append-only rows keyed by a monotonically increasing
// sequence in a B+ tree; FIFO POP selects the smallest sequences and removes
// them in one commit. It never participates in NEMO transactions.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	fifoDefaultPageSize = 1024
	fifoCatalogVersion  = uint32(3)
	fifoDefaultCapacity = 10000
	fifoDefaultDelay    = 3
	fifoMaxDelay        = 3600
	fifoDefaultLease    = 30
	fifoDefaultRetry    = 3
	fifoMaxLease        = 3600
)

var fifoCatalogMagic = [4]byte{'F', 'S', 'C', '1'}

type fifoColumn struct {
	Name     string
	Type     Type
	Length   int
	Nullable bool
}

type fifoQueue struct {
	Name         string
	Columns      []fifoColumn
	Root         uint64 // ready tree: seq -> [docRef, retry]
	NextSeq      uint64
	Count        uint64 // ready messages
	Capacity     uint32
	DelaySeconds uint32

	LeaseSeconds uint32
	Retry        uint32
	FailAction   uint8 // 0=requeue, 1=drop, 2=failed

	InflightRoot  uint64 // msgID -> [docRef, token, leaseUntil, retry]
	InflightCount uint64
	FailedRoot    uint64 // msgID -> [docRef, retry, failedAt]
	FailedCount   uint64

	NextMsgID      uint64
	NextClaimToken uint64
}

// fifoStats is the management view of one queue.
type fifoStats struct {
	Name         string
	Count        uint64
	NextSeq      uint64
	Capacity     uint32
	DelaySeconds uint32
	Delayed      uint64
	Inflight     uint64
	Failed       uint64
	LeaseSeconds uint32
	Retry        uint32
	FailAction   string
	Bytes        int64
}

type fifoEngine struct {
	dir     string
	pf      *PagedFile
	wal     *walManager
	walTxn  uint64
	nextTxn uint64
	queues  map[string]*fifoQueue
	// spaceID is the master-assigned id of this FIFO space.
	spaceID  uint64
	readMu   sync.RWMutex
	writeMu  sync.Mutex
	closed   bool
	readOnly bool
}

func fifoEnginePath(dir string) string { return filepath.Join(dir, "main.mq") }

func openFIFOEngine(dir string, pageSize int) (*fifoEngine, error) {
	return openFIFOEngineAt(dir, fifoEnginePath(dir), filepath.Join(dir, "wal"), pageSize)
}

// openFIFOEngineAt opens one FIFO space file with its own WAL directory.
func openFIFOEngineAt(dir, path, walDir string, pageSize int) (*fifoEngine, error) {
	fresh := false
	if st, err := os.Stat(path); err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		fresh = true
	} else if st.Size() == 0 {
		fresh = true
	}
	if pageSize == 0 {
		pageSize = fifoDefaultPageSize
	}
	var pf *PagedFile
	var err error
	if fresh {
		pf, err = createPagedFileSized(path, pageSize)
	} else {
		pf, err = openPagedFile(path)
	}
	if err != nil {
		return nil, err
	}
	configurePageCache(pf, "fifo")
	if !fresh {
		if err := recoverPagedEngine(pf, walDir, walPrefixFIFO); err != nil {
			_ = pf.close()
			return nil, err
		}
	}
	if err := pf.initFreePages(); err != nil {
		_ = pf.close()
		return nil, err
	}
	wm, err := newWALManager(walDir, walPrefixFIFO)
	if err != nil {
		_ = pf.close()
		return nil, err
	}
	f := &fifoEngine{dir: dir, pf: pf, wal: wm, queues: make(map[string]*fifoQueue)}
	pf.setWALHook(f.logPageWrite)
	if err := f.loadCatalog(); err != nil {
		_ = wm.close()
		_ = pf.close()
		return nil, err
	}
	return f, nil
}

// openFIFOEngineReadOnly opens fifo.nm without write access. A non-empty F WAL
// must be recovered by a writable open first.
func openFIFOEngineReadOnly(dir string) (*fifoEngine, error) {
	return openFIFOEngineReadOnlyAt(dir, fifoEnginePath(dir), filepath.Join(dir, "wal"))
}

// openFIFOEngineReadOnlyAt is the read-only variant for one space file.
func openFIFOEngineReadOnlyAt(dir, path, walDir string) (*fifoEngine, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	if err := ensurePagedWALClean(walDir, walPrefixFIFO, "FIFO"); err != nil {
		return nil, err
	}
	pf, err := openPagedFileReadOnly(path)
	if err != nil {
		return nil, err
	}
	configurePageCache(pf, "fifo")
	if err := pf.initFreePages(); err != nil {
		_ = pf.file.Close()
		return nil, err
	}
	f := &fifoEngine{dir: dir, pf: pf, readOnly: true, queues: make(map[string]*fifoQueue)}
	if err := f.loadCatalog(); err != nil {
		_ = pf.file.Close()
		return nil, err
	}
	return f, nil
}

func (f *fifoEngine) logPageWrite(id uint64, before, after Page) (uint64, error) {
	payload := makePageImagePayload(f.spaceImageID(), id, before, after)
	return f.wal.appendBatched(walTypePageWrite, f.walTxn, payload)
}

func (f *fifoEngine) commit(fn func() error) error {
	if f.readOnly {
		return fmt.Errorf("FIFO engine is read-only")
	}
	if f.closed {
		return fmt.Errorf("FIFO engine is closed")
	}
	f.readMu.Lock()
	defer f.readMu.Unlock()
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	f.nextTxn++
	txn := f.nextTxn
	if _, err := f.wal.appendBatched(walTypeTxnBegin, txn, nil); err != nil {
		return err
	}
	old := f.walTxn
	f.walTxn = txn
	err := fn()
	if err == nil {
		err = f.pf.persistFreeBitmap()
	}
	if err == nil {
		err = f.pf.flushHeader()
	}
	f.walTxn = old
	if err != nil {
		_, _ = f.wal.appendBatched(walTypeTxnAbort, txn, nil)
		_ = f.wal.flushPending()
		return err
	}
	if _, err := f.wal.appendBatched(walTypeTxnCommit, txn, nil); err != nil {
		return err
	}
	if err := f.wal.flushPending(); err != nil {
		return err
	}
	_ = f.wal.truncateCheckpointed()
	return nil
}

func (f *fifoEngine) Close() error {
	if f.closed {
		return nil
	}
	f.readMu.Lock()
	defer f.readMu.Unlock()
	f.closed = true
	if f.readOnly {
		f.pf.setWALHook(nil)
		return f.pf.close()
	}
	if err := f.pf.persistFreeBitmap(); err != nil {
		_ = f.pf.file.Close()
		return err
	}
	f.pf.setWALHook(nil)
	if err := f.pf.flushHeader(); err != nil {
		_ = f.pf.file.Close()
		return err
	}
	_ = f.wal.close()
	removeWALSegments(filepath.Join(f.dir, "wal"), walPrefixFIFO)
	return f.pf.close()
}

// ---- catalog --------------------------------------------------------------

func (f *fifoEngine) loadCatalog() error {
	if f.pf.header.MetadataRootPage == 0 {
		f.queues = make(map[string]*fifoQueue)
		return nil
	}
	pages, err := f.pf.chainPages(f.pf.header.MetadataRootPage, fifoCatalogMagic)
	if err != nil {
		return err
	}
	if len(pages) == 0 {
		return nil
	}
	data, err := readChainBytes(pages)
	if err != nil {
		return err
	}
	queues, err := decodeFIFOCatalog(data)
	if err != nil {
		return err
	}
	f.queues = queues
	return nil
}

func (f *fifoEngine) persistCatalog() error {
	data, err := encodeFIFOCatalog(f.queues)
	if err != nil {
		return err
	}
	pages, err := writeChainBytes(f.pf, f.pf.header.MetadataRootPage, fifoCatalogMagic, data)
	if err != nil {
		return err
	}
	for _, p := range pages {
		if err := f.pf.writePageDirty(p.header().PageID, p); err != nil {
			return err
		}
	}
	if len(pages) > 0 {
		f.pf.header.MetadataRootPage = pages[0].header().PageID
	}
	return nil
}

func encodeFIFOCatalog(queues map[string]*fifoQueue) ([]byte, error) {
	w := &binWriter{}
	w.raw(fifoCatalogMagic[:])
	w.u32(fifoCatalogVersion)
	names := sortedKeys(queues)
	w.u32(uint32(len(names)))
	for _, name := range names {
		q := queues[name]
		w.str(q.Name)
		w.u32(uint32(len(q.Columns)))
		for _, c := range q.Columns {
			w.str(c.Name)
			w.u32(uint32(c.Type))
			w.u32(uint32(c.Length))
			if c.Nullable {
				w.u8(1)
			} else {
				w.u8(0)
			}
		}
		w.u64(q.Root)
		w.u64(q.NextSeq)
		w.u64(q.Count)
		w.u32(q.Capacity)
		w.u32(q.DelaySeconds)
		w.u32(q.LeaseSeconds)
		w.u32(q.Retry)
		w.u8(q.FailAction)
		w.u64(q.InflightRoot)
		w.u64(q.InflightCount)
		w.u64(q.FailedRoot)
		w.u64(q.FailedCount)
		w.u64(q.NextMsgID)
		w.u64(q.NextClaimToken)
	}
	return w.b, nil
}

func decodeFIFOCatalog(data []byte) (map[string]*fifoQueue, error) {
	if len(data) < 8 || string(data[:4]) != string(fifoCatalogMagic[:]) {
		return nil, fmt.Errorf("invalid FIFO catalog magic")
	}
	r := &binReader{b: data, off: 4}
	version := r.u32()
	if version < 1 || version > fifoCatalogVersion {
		return nil, fmt.Errorf("unsupported FIFO catalog version %d", version)
	}
	if err := r.need(4); err != nil {
		return nil, err
	}
	n := int(r.u32())
	out := make(map[string]*fifoQueue, n)
	for i := 0; i < n; i++ {
		name, err := r.str()
		if err != nil {
			return nil, err
		}
		q := &fifoQueue{Name: name}
		cols := int(r.u32())
		q.Columns = make([]fifoColumn, 0, cols)
		for c := 0; c < cols; c++ {
			colName, err := r.str()
			if err != nil {
				return nil, err
			}
			col := fifoColumn{Name: colName, Type: Type(r.u32()), Length: int(r.u32())}
			col.Nullable = r.u8() != 0
			q.Columns = append(q.Columns, col)
		}
		q.Root = r.u64()
		q.NextSeq = r.u64()
		q.Count = r.u64()
		q.Capacity = fifoDefaultCapacity
		q.DelaySeconds = fifoDefaultDelay
		q.LeaseSeconds = fifoDefaultLease
		q.Retry = fifoDefaultRetry
		if version >= 2 {
			q.Capacity = r.u32()
			q.DelaySeconds = r.u32()
		}
		if version >= 3 {
			q.LeaseSeconds = r.u32()
			q.Retry = r.u32()
			q.FailAction = r.u8()
			q.InflightRoot = r.u64()
			q.InflightCount = r.u64()
			q.FailedRoot = r.u64()
			q.FailedCount = r.u64()
			q.NextMsgID = r.u64()
			q.NextClaimToken = r.u64()
		} else {
			q.NextMsgID = q.NextSeq
		}
		if err := r.need(0); err != nil {
			return nil, err
		}
		out[q.Name] = q
	}
	if r.off != len(data) {
		return nil, fmt.Errorf("FIFO catalog has trailing bytes")
	}
	return out, nil
}

// ---- queue API ------------------------------------------------------------

// CreateQueue creates an empty FIFO queue with default capacity/delay.
func (f *fifoEngine) CreateQueue(name string, cols []fifoColumn) error {
	return f.CreateQueueFull(name, cols, fifoDefaultCapacity, fifoDefaultDelay, fifoDefaultLease, fifoDefaultRetry, 0)
}

// CreateQueueOptions keeps the pre-ACK signature for tests/tools.
func (f *fifoEngine) CreateQueueOptions(name string, cols []fifoColumn, capacity, delaySeconds uint32) error {
	return f.CreateQueueFull(name, cols, capacity, delaySeconds, fifoDefaultLease, fifoDefaultRetry, 0)
}

// CreateQueueFull creates a queue with capacity/delay/lease/retry/fail action.
func (f *fifoEngine) CreateQueueFull(name string, cols []fifoColumn, capacity, delaySeconds, leaseSeconds, retry uint32, failAction uint8) error {
	if capacity == 0 {
		capacity = fifoDefaultCapacity
	}
	if delaySeconds > fifoMaxDelay {
		return wrapError(ErrorConstraint, ErrConstraint, "FIFO delay must be 0..%d seconds", fifoMaxDelay)
	}
	if leaseSeconds == 0 {
		leaseSeconds = fifoDefaultLease
	}
	if leaseSeconds > fifoMaxLease {
		return wrapError(ErrorConstraint, ErrConstraint, "FIFO lease must be 1..%d seconds", fifoMaxLease)
	}
	if failAction > 2 {
		return wrapError(ErrorConstraint, ErrConstraint, "invalid FIFO fail action")
	}
	return f.commit(func() error {
		key := strings.ToLower(name)
		if _, ok := f.queues[key]; ok {
			return wrapError(ErrorAlreadyExists, ErrAlreadyExists, "FIFO queue %q already exists", name)
		}
		f.queues[key] = &fifoQueue{
			Name: key, Columns: cols, Capacity: capacity, DelaySeconds: delaySeconds,
			LeaseSeconds: leaseSeconds, Retry: retry, FailAction: failAction,
		}
		return f.persistCatalog()
	})
}

// DropQueue removes a queue and frees its rows/tree.
func (f *fifoEngine) DropQueue(name string) error {
	return f.commit(func() error {
		key := strings.ToLower(name)
		q, ok := f.queues[key]
		if !ok {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
		}
		if err := f.forEachReady(q, func(_ uint64, ref jsonDocRef, _ uint64, _ uint64) error {
			_ = f.pf.freeJSONDoc(ref.chunkRoot)
			return nil
		}); err != nil {
			return err
		}
		if err := f.forEachInflight(q, func(_ uint64, v fifoInflight) error {
			_ = f.pf.freeJSONDoc(v.ref.chunkRoot)
			return nil
		}); err != nil {
			return err
		}
		if err := f.forEachFailed(q, func(_ uint64, v fifoFailed) error {
			_ = f.pf.freeJSONDoc(v.ref.chunkRoot)
			return nil
		}); err != nil {
			return err
		}
		f.pf.btreeReleaseTree(q.Root)
		f.pf.btreeReleaseTree(q.InflightRoot)
		f.pf.btreeReleaseTree(q.FailedRoot)
		delete(f.queues, key)
		return f.persistCatalog()
	})
}

// Enqueue appends one row and returns its sequence.
func (f *fifoEngine) Enqueue(name string, row []Value) (uint64, error) {
	_, seq, err := f.EnqueueMessage(name, row)
	return seq, err
}

// EnqueueMessage appends a row and returns its stable message id and sequence.
func (f *fifoEngine) EnqueueMessage(name string, row []Value) (uint64, uint64, error) {
	var msgID, seq uint64
	err := f.commit(func() error {
		q, ok := f.queues[strings.ToLower(name)]
		if !ok {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
		}
		if len(q.Columns) != len(row) {
			return wrapError(ErrorConstraint, ErrConstraint, "FIFO queue %q expects %d columns, got %d", q.Name, len(q.Columns), len(row))
		}
		if q.Capacity > 0 && q.Count+q.InflightCount >= uint64(q.Capacity) {
			return wrapError(ErrorConstraint, ErrConstraint, "FIFO queue %q is full (capacity %d)", q.Name, q.Capacity)
		}
		msgID = q.NextMsgID
		if msgID == 0 {
			msgID = 1
		}
		payload, err := encodeFIFORow(row, time.Now().UnixNano(), msgID)
		if err != nil {
			return err
		}
		seq = q.NextSeq
		if seq == 0 {
			seq = 1
		}
		root, err := f.pf.writeJSONDoc(msgID, payload)
		if err != nil {
			return err
		}
		ref := jsonDocRef{chunkRoot: root, version: 1, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload)}
		newRoot, err := f.pf.btreePutRaw(q.Root, jsonDocKey(seq), encodeFIFOReady(ref, 0, msgID), true)
		if err != nil {
			_ = f.pf.freeJSONDoc(root)
			return err
		}
		q.Root = newRoot
		q.NextSeq = seq + 1
		q.NextMsgID = msgID + 1
		q.Count++
		return f.persistCatalog()
	})
	return msgID, seq, err
}

// Peek returns up to limit visible rows from the head without removing them.
// Delay semantics are strict FIFO: a delayed head makes later rows invisible.
func (f *fifoEngine) Peek(name string, limit int) ([][]Value, error) {
	rows, err := f.PeekRows(name, limit)
	if err != nil {
		return nil, err
	}
	out := make([][]Value, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Vals)
	}
	return out, nil
}

// Pop removes up to limit rows from the head and returns them (at-most-once).
func (f *fifoEngine) Pop(name string, limit int) ([][]Value, error) {
	var out [][]Value
	err := f.commit(func() error {
		q, ok := f.queues[strings.ToLower(name)]
		if !ok {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
		}
		if limit <= 0 {
			limit = 1
		}
		type victim struct {
			key   string
			ref   jsonDocRef
			row   []Value
			msgID uint64
		}
		var victims []victim
		now := time.Now().UnixNano()
		if err := f.forEachReady(q, func(seq uint64, ref jsonDocRef, _ uint64, msgID uint64) error {
			if len(victims) >= limit {
				return errStopIteration
			}
			payload, err := f.pf.readJSONDoc(msgID, ref)
			if err != nil {
				return err
			}
			row, enqueuedAt, msgID, err := decodeFIFORow(payload, q.Columns)
			if err != nil {
				return err
			}
			if now < enqueuedAt+int64(q.DelaySeconds)*int64(time.Second) {
				return errStopIteration
			}
			victims = append(victims, victim{key: jsonDocKey(seq), ref: ref, row: row, msgID: msgID})
			return nil
		}); err != nil {
			return err
		}
		for _, v := range victims {
			root, err := f.pf.btreeRemove(q.Root, v.key, nil)
			if err != nil {
				return err
			}
			q.Root = root
			_ = f.pf.freeJSONDoc(v.ref.chunkRoot)
			q.Count--
			out = append(out, v.row)
		}
		return f.persistCatalog()
	})
	return out, err
}

// queue returns a snapshot of one queue definition.
func (f *fifoEngine) queue(name string) (*fifoQueue, error) {
	f.readMu.RLock()
	defer f.readMu.RUnlock()
	q, ok := f.queues[strings.ToLower(name)]
	if !ok {
		return nil, wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
	}
	cp := *q
	cp.Columns = append([]fifoColumn(nil), q.Columns...)
	return &cp, nil
}

// fifoRow is a queued row plus its sequence/message id.
type fifoRow struct {
	Seq        uint64
	MsgID      uint64
	Retry      uint64
	Vals       []Value
	EnqueuedAt int64
}

// PeekRows returns up to limit visible rows (limit<=0 means all visible).
func (f *fifoEngine) PeekRows(name string, limit int) ([]fifoRow, error) {
	return f.peekRows(name, limit, false)
}

// allRows returns every queued row regardless of delay (management view).
func (f *fifoEngine) allRows(name string) ([]fifoRow, error) {
	return f.peekRows(name, 0, true)
}

func (f *fifoEngine) peekRows(name string, limit int, includeDelayed bool) ([]fifoRow, error) {
	f.readMu.RLock()
	defer f.readMu.RUnlock()
	q, ok := f.queues[strings.ToLower(name)]
	if !ok {
		return nil, wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
	}
	now := time.Now().UnixNano()
	var out []fifoRow
	err := f.forEachReady(q, func(seq uint64, ref jsonDocRef, retry, msgID uint64) error {
		if limit > 0 && len(out) >= limit {
			return errStopIteration
		}
		payload, err := f.pf.readJSONDoc(msgID, ref)
		if err != nil {
			return err
		}
		row, enqueuedAt, _, err := decodeFIFORow(payload, q.Columns)
		if err != nil {
			return err
		}
		if !includeDelayed && now < enqueuedAt+int64(q.DelaySeconds)*int64(time.Second) {
			return errStopIteration
		}
		out = append(out, fifoRow{Seq: seq, MsgID: msgID, Retry: retry, Vals: row, EnqueuedAt: enqueuedAt})
		return nil
	})
	return out, err
}

// Count returns the number of queued rows.
func (f *fifoEngine) Count(name string) (uint64, error) {
	f.readMu.RLock()
	defer f.readMu.RUnlock()
	q, ok := f.queues[strings.ToLower(name)]
	if !ok {
		return 0, wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
	}
	return q.Count, nil
}

// Stats returns queue management information.
func (f *fifoEngine) Stats(name string) (fifoStats, error) {
	f.readMu.RLock()
	defer f.readMu.RUnlock()
	q, ok := f.queues[strings.ToLower(name)]
	if !ok {
		return fifoStats{}, wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
	}
	rows, err := f.allRows(q.Name)
	delayed := uint64(0)
	now := time.Now().UnixNano()
	if err == nil {
		for _, r := range rows {
			if now < r.EnqueuedAt+int64(q.DelaySeconds)*int64(time.Second) {
				delayed++
			}
		}
	}
	return fifoStats{
		Name: q.Name, Count: q.Count, NextSeq: q.NextSeq,
		Capacity: q.Capacity, DelaySeconds: q.DelaySeconds, Delayed: delayed,
		Inflight: q.InflightCount, Failed: q.FailedCount,
		LeaseSeconds: q.LeaseSeconds, Retry: q.Retry,
		FailAction: fifoFailActionName(q.FailAction),
	}, nil
}

// Queues lists queue names.
func (f *fifoEngine) Queues() []string {
	f.readMu.RLock()
	defer f.readMu.RUnlock()
	return sortedKeys(f.queues)
}

var errStopIteration = fmt.Errorf("stop iteration")

// forEachEntry walks a B+ tree leaf chain in key order.
func (f *fifoEngine) forEachEntry(root uint64, fn func(key string, vals []uint64) error) error {
	if root == 0 {
		return nil
	}
	node, err := f.pf.btreeFirstLeaf(root)
	if err != nil {
		return err
	}
	for node != nil {
		for _, e := range node.entries {
			if err := fn(e.key, e.rowIDs); err != nil {
				if err == errStopIteration {
					return nil
				}
				return err
			}
		}
		if !validPageID(node.next) {
			break
		}
		p, err := f.pf.readPage(node.next)
		if err != nil {
			return err
		}
		if node, err = btreeNodeFromPage(p); err != nil {
			return err
		}
	}
	return nil
}

// forEachReady walks the ready tree in seq order.
func (f *fifoEngine) forEachReady(q *fifoQueue, fn func(seq uint64, ref jsonDocRef, retry, msgID uint64) error) error {
	return f.forEachEntry(q.Root, func(key string, vals []uint64) error {
		seq, err := jsonKeyDocID(key)
		if err != nil {
			return err
		}
		ref, retry, msgID, err := decodeFIFOReady(vals)
		if err != nil {
			return err
		}
		return fn(seq, ref, retry, msgID)
	})
}

// forEachInflight walks inflight messages by msgID.
func (f *fifoEngine) forEachInflight(q *fifoQueue, fn func(msgID uint64, v fifoInflight) error) error {
	return f.forEachEntry(q.InflightRoot, func(key string, vals []uint64) error {
		msgID, err := jsonKeyDocID(key)
		if err != nil {
			return err
		}
		v, err := decodeFIFOInflight(vals)
		if err != nil {
			return err
		}
		return fn(msgID, v)
	})
}

// forEachFailed walks the failed tree by msgID.
func (f *fifoEngine) forEachFailed(q *fifoQueue, fn func(msgID uint64, v fifoFailed) error) error {
	return f.forEachEntry(q.FailedRoot, func(key string, vals []uint64) error {
		msgID, err := jsonKeyDocID(key)
		if err != nil {
			return err
		}
		v, err := decodeFIFOFailed(vals)
		if err != nil {
			return err
		}
		return fn(msgID, v)
	})
}

// sortQueues is used by tests/tools.
func sortQueues(qs []*fifoQueue) {
	sort.Slice(qs, func(i, j int) bool { return qs[i].Name < qs[j].Name })
}
