// SPDX-License-Identifier: MIT

package engine

// KV table engine: modeled cache rows in main.kv. It is independent from the
// NEMO page engine: one append-only file, multiple tables, key/row/TTL frames.
// IN MEMORY and compaction/fsync tuning are deliberately deferred.

import (
	"container/list"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	kvTableMagic     = "KVT1"
	kvTableVersion   = uint16(1)
	kvTableHeaderLen = 32
	kvTableFrameLen  = 40
	kvTableMaxKey    = 1024
	kvTableMaxRow    = 16 << 20

	// Defaults; KV_FSYNC_GATE is writable online, KV_GARBAGE_PERCENT is
	// configured in nemo.cnf and read-only at runtime.
	kvTableDefaultSyncGate    = 8
	kvTableDefaultGarbageRate = 50
	kvTableCompactMin         = int64(1 << 20)
	// kvTableReadCacheBytes bounds the per-store raw row cache (page cache).
	kvTableReadCacheBytes = int64(8 << 20)

	kvTableOpPut       = uint8(1)
	kvTableOpDel       = uint8(2)
	kvTableOpDelPrefix = uint8(3)
	kvTableOpTruncate  = uint8(4)
)

// KVTableDef is the runtime definition of one KV table. Hidden columns
// (__key/__val/__ttl) are implicit and must not appear in Columns.
type KVTableDef struct {
	ID      uint64
	Schema  string
	Name    string
	Columns []Column
}

// KVRow is one materialized row. Values align with KVTableDef.Columns.
type KVRow struct {
	Key      string
	Values   Row
	ExpireAt int64 // UnixNano; 0 means no expiry
}

type kvTableCacheKey struct {
	tableID uint64
	key     string
}

type kvTableCacheEntry struct {
	key     kvTableCacheKey
	payload []byte
}

type kvTableRowRef struct {
	offset   int64
	length   uint32
	expireAt int64
	frameLen int64
}

type kvTableState struct {
	def  KVTableDef
	rows map[string]kvTableRowRef
}

// KVTableStore is the main.kv engine handle.
type KVTableStore struct {
	path     string
	file     *os.File
	readOnly bool
	closed   bool
	mu       sync.Mutex
	tables   map[uint64]*kvTableState

	writesSinceSync int
	liveBytes       int64
	garbageBytes    int64
	syncGate        atomic.Int32
	garbagePercent  int
	cache           map[kvTableCacheKey]*list.Element
	lru             *list.List
	cacheBytes      int64
	cacheHits       int64
	cacheMisses     int64
}

func kvTablePath(dir string) string { return filepath.Join(dir, "main.kv") }

// KVTableStore opens (lazily creating) main.kv.
func (d *DB) KVTableStore() (*KVTableStore, error) {
	d.kvMu.Lock()
	defer d.kvMu.Unlock()
	if d.kvTable != nil {
		return d.kvTable, nil
	}
	st, err := openKVTableStore(d.dir, d.readOnly, int(d.kvFsyncGate.Load()), d.kvGarbagePercent)
	if err != nil {
		return nil, err
	}
	d.kvTable = st
	for _, def := range d.KVTableDefs() {
		if err := st.Register(def); err != nil {
			_ = st.Close()
			d.kvTable = nil
			return nil, err
		}
	}
	return st, nil
}

func openKVTableStore(dir string, readOnly bool, syncGate, garbagePercent int) (*KVTableStore, error) {
	if syncGate <= 0 {
		syncGate = kvTableDefaultSyncGate
	}
	if garbagePercent < 1 || garbagePercent > 99 {
		garbagePercent = kvTableDefaultGarbageRate
	}
	path := kvTablePath(dir)
	st, err := os.Stat(path)
	fresh := false
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		if readOnly {
			s := &KVTableStore{path: path, readOnly: true, tables: map[uint64]*kvTableState{}, garbagePercent: garbagePercent}
			s.initCache()
			s.syncGate.Store(int32(syncGate))
			return s, nil
		}
		fresh = true
	} else if st.Size() == 0 {
		fresh = true
	}
	flags := os.O_RDWR
	if readOnly {
		flags = os.O_RDONLY
	}
	f, err := os.OpenFile(path, flags|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	s := &KVTableStore{path: path, file: f, readOnly: readOnly, tables: map[uint64]*kvTableState{}, garbagePercent: garbagePercent}
	s.initCache()
	s.syncGate.Store(int32(syncGate))
	if fresh {
		if readOnly {
			_ = f.Close()
			return s, nil
		}
		if _, err := f.Write(encodeKVTableHeader(time.Now().UnixNano())); err != nil {
			_ = f.Close()
			return nil, err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return nil, err
		}
		return s, nil
	}
	if err := s.replay(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return s, nil
}

func encodeKVTableHeader(createdAt int64) []byte {
	b := make([]byte, kvTableHeaderLen)
	copy(b[0:4], kvTableMagic)
	binary.LittleEndian.PutUint16(b[4:6], kvTableVersion)
	binary.LittleEndian.PutUint64(b[8:16], uint64(createdAt))
	binary.LittleEndian.PutUint32(b[24:28], calculateChecksum(b[:24]))
	return b
}

func decodeKVTableHeader(b []byte) error {
	if len(b) < kvTableHeaderLen || string(b[:4]) != kvTableMagic {
		return fmt.Errorf("invalid KV table header magic")
	}
	if v := binary.LittleEndian.Uint16(b[4:6]); v != kvTableVersion {
		return fmt.Errorf("unsupported KV table version %d", v)
	}
	if binary.LittleEndian.Uint32(b[24:28]) != calculateChecksum(b[:24]) {
		return fmt.Errorf("KV table header checksum mismatch")
	}
	return nil
}

func encodeKVTableFrame(op uint8, tableID uint64, key string, value []byte, expireAt int64) ([]byte, error) {
	if len(key) > kvTableMaxKey {
		return nil, fmt.Errorf("KV key too long: %d", len(key))
	}
	if len(value) > kvTableMaxRow {
		return nil, fmt.Errorf("KV row too large: %d", len(value))
	}
	size := kvTableFrameLen + len(key) + len(value)
	b := make([]byte, size)
	b[0] = op
	binary.LittleEndian.PutUint64(b[8:16], tableID)
	binary.LittleEndian.PutUint32(b[16:20], uint32(len(key)))
	binary.LittleEndian.PutUint32(b[20:24], uint32(len(value)))
	binary.LittleEndian.PutUint64(b[24:32], uint64(expireAt))
	copy(b[kvTableFrameLen:], key)
	copy(b[kvTableFrameLen+len(key):], value)
	crc := calculateChecksum(append(append([]byte(nil), b[:32]...), b[kvTableFrameLen:]...))
	binary.LittleEndian.PutUint32(b[32:36], crc)
	return b, nil
}

func decodeKVTableFrame(frame []byte) (op uint8, tableID uint64, key string, value []byte, expireAt int64, consumed int, err error) {
	if len(frame) < kvTableFrameLen {
		return 0, 0, "", nil, 0, 0, io.ErrUnexpectedEOF
	}
	op = frame[0]
	tableID = binary.LittleEndian.Uint64(frame[8:16])
	keyLen := int(binary.LittleEndian.Uint32(frame[16:20]))
	valLen := int(binary.LittleEndian.Uint32(frame[20:24]))
	expireAt = int64(binary.LittleEndian.Uint64(frame[24:32]))
	if op < kvTableOpPut || op > kvTableOpTruncate {
		return 0, 0, "", nil, 0, 0, fmt.Errorf("unknown KV table op %d", op)
	}
	if keyLen < 0 || keyLen > kvTableMaxKey || valLen < 0 || valLen > kvTableMaxRow {
		return 0, 0, "", nil, 0, 0, fmt.Errorf("invalid KV table frame lengths")
	}
	total := kvTableFrameLen + keyLen + valLen
	if len(frame) < total {
		return 0, 0, "", nil, 0, 0, io.ErrUnexpectedEOF
	}
	want := binary.LittleEndian.Uint32(frame[32:36])
	got := calculateChecksum(append(append([]byte(nil), frame[:32]...), frame[kvTableFrameLen:total]...))
	if want != got {
		return 0, 0, "", nil, 0, 0, fmt.Errorf("KV table frame checksum mismatch")
	}
	key = string(frame[kvTableFrameLen : kvTableFrameLen+keyLen])
	if op == kvTableOpPut {
		value = append([]byte(nil), frame[kvTableFrameLen+keyLen:total]...)
	}
	return op, tableID, key, value, expireAt, total, nil
}

func (s *KVTableStore) replay() error {
	st, err := s.file.Stat()
	if err != nil {
		return err
	}
	size := st.Size()
	if size < kvTableHeaderLen {
		return fmt.Errorf("KV table file is truncated (header)")
	}
	header := make([]byte, kvTableHeaderLen)
	if _, err := s.file.ReadAt(header, 0); err != nil {
		return err
	}
	if err := decodeKVTableHeader(header); err != nil {
		return err
	}
	off := int64(kvTableHeaderLen)
	hdr := make([]byte, kvTableFrameLen)
	for off < size {
		if size-off < kvTableFrameLen {
			if s.readOnly {
				return fmt.Errorf("KV table file has a partial tail frame")
			}
			if err := s.file.Truncate(off); err != nil {
				return err
			}
			break
		}
		if _, err := s.file.ReadAt(hdr, off); err != nil {
			return err
		}
		keyLen := int(binary.LittleEndian.Uint32(hdr[16:20]))
		valLen := int(binary.LittleEndian.Uint32(hdr[20:24]))
		total := int64(kvTableFrameLen + keyLen + valLen)
		if keyLen < 0 || keyLen > kvTableMaxKey || valLen < 0 || valLen > kvTableMaxRow {
			return fmt.Errorf("KV table corruption at %d: invalid lengths", off)
		}
		if off+total > size {
			if s.readOnly {
				return fmt.Errorf("KV table file has a partial tail frame")
			}
			if err := s.file.Truncate(off); err != nil {
				return err
			}
			break
		}
		buf := make([]byte, total)
		if _, err := s.file.ReadAt(buf, off); err != nil {
			return err
		}
		op, tableID, key, _, expireAt, consumed, err := decodeKVTableFrame(buf)
		if err != nil {
			return fmt.Errorf("KV table corruption at %d: %w", off, err)
		}
		tab := s.tableLocked(tableID)
		if expireAt == 0 || expireAt > time.Now().UnixNano() {
			switch op {
			case kvTableOpPut:
				if old, ok := tab.rows[key]; ok {
					s.liveBytes -= old.frameLen
				}
				ref := kvTableRowRef{offset: off + kvTableFrameLen + int64(len(key)), length: uint32(valLen), expireAt: expireAt, frameLen: int64(consumed)}
				tab.rows[key] = ref
				s.liveBytes += ref.frameLen
			case kvTableOpDel:
				if old, ok := tab.rows[key]; ok {
					s.liveBytes -= old.frameLen
					delete(tab.rows, key)
				}
			case kvTableOpDelPrefix:
				for k, old := range tab.rows {
					if strings.HasPrefix(k, key) {
						s.liveBytes -= old.frameLen
						delete(tab.rows, k)
					}
				}
			case kvTableOpTruncate:
				for _, old := range tab.rows {
					s.liveBytes -= old.frameLen
				}
				tab.rows = map[string]kvTableRowRef{}
			}
		}
		off += int64(consumed)
	}
	if size > s.liveBytes {
		s.garbageBytes = size - kvTableHeaderLen - s.liveBytes
	}
	return nil
}

func (s *KVTableStore) initCache() {
	s.cache = map[kvTableCacheKey]*list.Element{}
	s.lru = list.New()
}

func (s *KVTableStore) cacheGetLocked(tableID uint64, key string) ([]byte, bool) {
	k := kvTableCacheKey{tableID: tableID, key: key}
	el, ok := s.cache[k]
	if !ok {
		s.cacheMisses++
		return nil, false
	}
	s.cacheHits++
	s.lru.MoveToFront(el)
	return el.Value.(*kvTableCacheEntry).payload, true
}

func (s *KVTableStore) cachePutLocked(tableID uint64, key string, payload []byte) {
	if s.lru == nil || int64(len(payload)) > kvTableReadCacheBytes {
		return
	}
	k := kvTableCacheKey{tableID: tableID, key: key}
	if el, ok := s.cache[k]; ok {
		s.cacheBytes -= int64(len(el.Value.(*kvTableCacheEntry).payload))
		s.lru.MoveToFront(el)
		el.Value = &kvTableCacheEntry{key: k, payload: payload}
		s.cacheBytes += int64(len(payload))
	} else {
		el := s.lru.PushFront(&kvTableCacheEntry{key: k, payload: payload})
		s.cache[k] = el
		s.cacheBytes += int64(len(payload))
	}
	for s.cacheBytes > kvTableReadCacheBytes {
		el := s.lru.Back()
		if el == nil {
			break
		}
		ent := el.Value.(*kvTableCacheEntry)
		delete(s.cache, ent.key)
		s.cacheBytes -= int64(len(ent.payload))
		s.lru.Remove(el)
	}
}

func (s *KVTableStore) cacheDelLocked(tableID uint64, key string) {
	if s.lru == nil {
		return
	}
	k := kvTableCacheKey{tableID: tableID, key: key}
	if el, ok := s.cache[k]; ok {
		s.cacheBytes -= int64(len(el.Value.(*kvTableCacheEntry).payload))
		delete(s.cache, k)
		s.lru.Remove(el)
	}
}

func (s *KVTableStore) cacheClearLocked() {
	if s.lru == nil {
		return
	}
	s.cache = map[kvTableCacheKey]*list.Element{}
	s.lru.Init()
	s.cacheBytes = 0
}

func (s *KVTableStore) readPayloadLocked(tableID uint64, key string, ref kvTableRowRef) ([]byte, error) {
	if payload, ok := s.cacheGetLocked(tableID, key); ok {
		return payload, nil
	}
	payload := make([]byte, ref.length)
	if _, err := s.file.ReadAt(payload, ref.offset); err != nil {
		return nil, err
	}
	s.cachePutLocked(tableID, key, payload)
	return payload, nil
}

func (s *KVTableStore) tableLocked(id uint64) *kvTableState {
	t := s.tables[id]
	if t == nil {
		t = &kvTableState{def: KVTableDef{ID: id}, rows: map[string]kvTableRowRef{}}
		s.tables[id] = t
	}
	return t
}

// Register binds a table definition. Re-registering the same ID updates the
// definition; existing rows are not rewritten.
func (s *KVTableStore) Register(def KVTableDef) error {
	if def.ID == 0 || strings.TrimSpace(def.Name) == "" {
		return fmt.Errorf("KV table needs ID and name")
	}
	if err := validateKVTableColumns(def.Columns); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tableLocked(def.ID)
	t.def = def
	return nil
}

// Put writes one row. expireAt is absolute UnixNano (0 = never).
func (s *KVTableStore) Put(def KVTableDef, key string, row Row, expireAt int64) error {
	if err := validateKVRow(def, key, row); err != nil {
		return err
	}
	payload, err := encodeKVRow(def, row)
	if err != nil {
		return err
	}
	frame, err := encodeKVTableFrame(kvTableOpPut, def.ID, key, payload, expireAt)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.readOnly {
		return fmt.Errorf("KV table is read-only or closed")
	}
	start := s.endOffset()
	if err := s.appendLocked(frame); err != nil {
		return err
	}
	t := s.tableLocked(def.ID)
	t.def = def
	off := start + int64(kvTableFrameLen) + int64(len(key))
	if old, ok := t.rows[key]; ok {
		s.garbageBytes += old.frameLen
		s.liveBytes -= old.frameLen
	}
	ref := kvTableRowRef{offset: off, length: uint32(len(payload)), expireAt: expireAt, frameLen: int64(len(frame))}
	t.rows[key] = ref
	s.liveBytes += ref.frameLen
	s.cachePutLocked(def.ID, key, payload)
	s.maybeCompactLocked()
	return nil
}

func (s *KVTableStore) endOffset() int64 {
	st, err := s.file.Stat()
	if err != nil {
		return 0
	}
	return st.Size()
}

func (s *KVTableStore) appendLocked(frame []byte) error {
	if _, err := s.file.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	if _, err := s.file.Write(frame); err != nil {
		return err
	}
	s.writesSinceSync++
	gate := int(s.syncGate.Load())
	if gate <= 0 {
		gate = kvTableDefaultSyncGate
	}
	if s.writesSinceSync >= gate {
		if err := s.file.Sync(); err != nil {
			return err
		}
		s.writesSinceSync = 0
	}
	return nil
}

// Get materializes one row. Expired rows are treated as absent.
func (s *KVTableStore) Get(def KVTableDef, key string) (KVRow, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return KVRow{}, false, fmt.Errorf("KV table is closed")
	}
	t := s.tableLocked(def.ID)
	ref, ok := t.rows[key]
	if !ok {
		return KVRow{}, false, nil
	}
	if ref.expireAt != 0 && ref.expireAt <= time.Now().UnixNano() {
		s.liveBytes -= ref.frameLen
		s.garbageBytes += ref.frameLen
		delete(t.rows, key)
		return KVRow{}, false, nil
	}
	payload, err := s.readPayloadLocked(def.ID, key, ref)
	if err != nil {
		return KVRow{}, false, err
	}
	values, err := decodeKVRow(def, payload)
	if err != nil {
		return KVRow{}, false, err
	}
	return KVRow{Key: key, Values: values, ExpireAt: ref.expireAt}, true, nil
}

// Delete removes one key; returns whether it existed.
func (s *KVTableStore) Delete(def KVTableDef, key string) (bool, error) {
	frame, err := encodeKVTableFrame(kvTableOpDel, def.ID, key, nil, 0)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.readOnly {
		return false, fmt.Errorf("KV table is read-only or closed")
	}
	t := s.tableLocked(def.ID)
	ref, ok := t.rows[key]
	if !ok {
		return false, nil
	}
	if ref.expireAt != 0 && ref.expireAt <= time.Now().UnixNano() {
		s.liveBytes -= ref.frameLen
		s.garbageBytes += ref.frameLen
		delete(t.rows, key)
		return false, nil
	}
	if err := s.appendLocked(frame); err != nil {
		return false, err
	}
	s.liveBytes -= ref.frameLen
	s.garbageBytes += ref.frameLen + int64(len(frame))
	delete(t.rows, key)
	s.cacheDelLocked(def.ID, key)
	s.maybeCompactLocked()
	return true, nil
}

// DeletePrefix removes keys with the given prefix.
func (s *KVTableStore) DeletePrefix(def KVTableDef, prefix string) (int, error) {
	if len(prefix) > kvTableMaxKey {
		return 0, fmt.Errorf("KV key prefix too long")
	}
	frame, err := encodeKVTableFrame(kvTableOpDelPrefix, def.ID, prefix, nil, 0)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.readOnly {
		return 0, fmt.Errorf("KV table is read-only or closed")
	}
	t := s.tableLocked(def.ID)
	n := 0
	now := time.Now().UnixNano()
	for k, ref := range t.rows {
		if ref.expireAt != 0 && ref.expireAt <= now {
			delete(t.rows, k)
			continue
		}
		if strings.HasPrefix(k, prefix) {
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	if err := s.appendLocked(frame); err != nil {
		return 0, err
	}
	s.garbageBytes += int64(len(frame))
	for k, ref := range t.rows {
		if strings.HasPrefix(k, prefix) {
			s.liveBytes -= ref.frameLen
			s.garbageBytes += ref.frameLen
			delete(t.rows, k)
			s.cacheDelLocked(def.ID, k)
		}
	}
	s.maybeCompactLocked()
	return n, nil
}

// Truncate clears all rows of a table.
func (s *KVTableStore) Truncate(def KVTableDef) error {
	frame, err := encodeKVTableFrame(kvTableOpTruncate, def.ID, "", nil, 0)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.readOnly {
		return fmt.Errorf("KV table is read-only or closed")
	}
	if err := s.appendLocked(frame); err != nil {
		return err
	}
	t := s.tableLocked(def.ID)
	s.garbageBytes += int64(len(frame))
	for _, ref := range t.rows {
		s.liveBytes -= ref.frameLen
		s.garbageBytes += ref.frameLen
	}
	t.rows = map[string]kvTableRowRef{}
	s.cacheClearLocked()
	s.maybeCompactLocked()
	return nil
}

// Scan materializes rows whose key starts with prefix. limit<=0 means all.
func (s *KVTableStore) Scan(def KVTableDef, prefix string, limit int) ([]KVRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("KV table is closed")
	}
	t := s.tableLocked(def.ID)
	keys := make([]string, 0, len(t.rows))
	now := time.Now().UnixNano()
	for k, ref := range t.rows {
		if ref.expireAt != 0 && ref.expireAt <= now {
			continue
		}
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	out := make([]KVRow, 0, len(keys))
	for _, k := range keys {
		ref := t.rows[k]
		payload, err := s.readPayloadLocked(def.ID, k, ref)
		if err != nil {
			return nil, err
		}
		values, err := decodeKVRow(def, payload)
		if err != nil {
			return nil, err
		}
		out = append(out, KVRow{Key: k, Values: values, ExpireAt: ref.expireAt})
	}
	return out, nil
}

// TTL returns the absolute expiry and whether the key exists.
func (s *KVTableStore) TTL(def KVTableDef, key string) (int64, bool, error) {
	row, ok, err := s.Get(def, key)
	if err != nil || !ok {
		return 0, ok, err
	}
	return row.ExpireAt, true, nil
}

// Close fsyncs and closes main.kv.
func (s *KVTableStore) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.file == nil {
		return nil
	}
	err := s.file.Sync()
	if e := s.file.Close(); err == nil {
		err = e
	}
	return err
}

// ---- row encoding -----------------------------------------------------

func validateKVRow(def KVTableDef, key string, row Row) error {
	if len(key) == 0 || len(key) > kvTableMaxKey {
		return fmt.Errorf("KV key length must be 1..%d", kvTableMaxKey)
	}
	if len(row) != len(def.Columns) {
		return fmt.Errorf("KV row has %d values, want %d", len(row), len(def.Columns))
	}
	for i, c := range def.Columns {
		v := row[i]
		if v.IsNull() {
			continue
		}
		if !kvColumnTypeAllowed(c.Type) {
			return fmt.Errorf("KV table %q does not support column type %s", def.Name, c.Type.Name())
		}
		if v.IsNull() {
			if !c.Nullable {
				return fmt.Errorf("KV column %q is NOT NULL", c.Name)
			}
			continue
		}
		if v.Kind != c.Type && !(c.Type == TypeText && v.Kind == TypeVarChar) {
			return fmt.Errorf("KV column %q expects %s, got %s", c.Name, c.Type.Name(), v.Kind.Name())
		}
	}
	return nil
}

func encodeKVRow(def KVTableDef, row Row) ([]byte, error) {
	var out []byte
	for i, v := range row {
		payload, err := serializeValue(v)
		if err != nil {
			return nil, err
		}
		if v.IsNull() {
			out = binary.LittleEndian.AppendUint32(out, ^uint32(0))
			continue
		}
		if len(payload) > kvTableMaxRow {
			return nil, fmt.Errorf("KV column %q value too large", def.Columns[i].Name)
		}
		out = binary.LittleEndian.AppendUint32(out, uint32(len(payload)))
		out = append(out, payload...)
	}
	if len(out) > kvTableMaxRow {
		return nil, fmt.Errorf("KV row too large: %d", len(out))
	}
	return out, nil
}

func decodeKVRow(def KVTableDef, b []byte) (Row, error) {
	row := make(Row, len(def.Columns))
	for i, c := range def.Columns {
		if len(b) < 4 {
			return nil, fmt.Errorf("KV row truncated at column %q", c.Name)
		}
		n := binary.LittleEndian.Uint32(b[:4])
		b = b[4:]
		if n == ^uint32(0) {
			row[i] = NullValue()
			continue
		}
		if uint64(n) > uint64(len(b)) {
			return nil, fmt.Errorf("KV row truncated at column %q", c.Name)
		}
		v, err := deserializeValue(b[:n], c.Type)
		if err != nil {
			return nil, err
		}
		row[i] = v
		b = b[n:]
	}
	if len(b) != 0 {
		return nil, fmt.Errorf("KV row has trailing bytes")
	}
	return row, nil
}

// kvColumnTypeAllowed is NEMO's scalar type set plus KV-only TEXT/BLOB(BYTEA)/
// DICT. Arrays, ranges and JSON documents are deliberately excluded.
func kvColumnTypeAllowed(t Type) bool {
	switch t {
	case TypeBoolean, TypeSmallInt, TypeInteger, TypeBigInt, TypeReal, TypeDouble,
		TypeNumeric, TypeChar, TypeVarChar, TypeDate, TypeTime, TypeTimestamp,
		TypeTimestampTZ, TypeInterval, TypeUUID, TypeDict, TypeEnum, TypeBit,
		TypeVarBit, TypeInet, TypeCidr, TypeMacAddr, TypePoint, TypeText, TypeBytea:
		return true
	}
	return false
}

// KVTableStats reports file/space accounting for compaction decisions.
type KVTableStats struct {
	FileBytes       int64
	LiveBytes       int64
	GarbageBytes    int64
	WritesSinceSync int
	SyncGate        int
	GarbagePercent  int
	CacheBytes      int64
	CacheHits       int64
	CacheMisses     int64
}

// Stats returns a snapshot of main.kv space accounting.
func (s *KVTableStore) Stats() KVTableStats {
	if s == nil {
		return KVTableStats{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := KVTableStats{LiveBytes: s.liveBytes, GarbageBytes: s.garbageBytes, WritesSinceSync: s.writesSinceSync, SyncGate: int(s.syncGate.Load()), GarbagePercent: s.garbagePercent, CacheBytes: s.cacheBytes, CacheHits: s.cacheHits, CacheMisses: s.cacheMisses}
	if s.file != nil {
		if fi, err := s.file.Stat(); err == nil {
			out.FileBytes = fi.Size()
		}
	}
	return out
}

// Compact rewrites main.kv with only live rows. It is also triggered
// automatically once the garbage ratio crosses KV_GARBAGE_PERCENT.
func (s *KVTableStore) Compact() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compactLocked()
}

func (s *KVTableStore) maybeCompactLocked() {
	if s == nil || s.closed || s.readOnly || s.file == nil {
		return
	}
	size := s.endOffset()
	if size < kvTableCompactMin {
		return
	}
	if s.garbageBytes*100 < size*int64(s.garbagePercent) {
		return
	}
	_ = s.compactLocked()
}

func (s *KVTableStore) compactLocked() error {
	if s == nil || s.closed || s.readOnly || s.file == nil {
		return fmt.Errorf("KV table is read-only or closed")
	}
	// Flush any pending fsync batch before rewriting.
	if s.writesSinceSync > 0 {
		if err := s.file.Sync(); err != nil {
			return err
		}
		s.writesSinceSync = 0
	}
	tmp := s.path + ".compact"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	fail := func(e error) error {
		_ = f.Close()
		_ = os.Remove(tmp)
		return e
	}
	if _, err := f.Write(encodeKVTableHeader(time.Now().UnixNano())); err != nil {
		return fail(err)
	}
	newRows := map[uint64]map[string]kvTableRowRef{}
	var live int64
	now := time.Now().UnixNano()
	tableIDs := make([]uint64, 0, len(s.tables))
	for id := range s.tables {
		tableIDs = append(tableIDs, id)
	}
	sort.Slice(tableIDs, func(i, j int) bool { return tableIDs[i] < tableIDs[j] })
	for _, id := range tableIDs {
		tab := s.tables[id]
		keys := make([]string, 0, len(tab.rows))
		for k := range tab.rows {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		rows := map[string]kvTableRowRef{}
		for _, key := range keys {
			ref := tab.rows[key]
			if ref.expireAt != 0 && ref.expireAt <= now {
				continue
			}
			payload := make([]byte, ref.length)
			if _, err := s.file.ReadAt(payload, ref.offset); err != nil {
				return fail(err)
			}
			frame, err := encodeKVTableFrame(kvTableOpPut, id, key, payload, ref.expireAt)
			if err != nil {
				return fail(err)
			}
			start := live
			// temp file offset is header + already written live frames
			off := int64(kvTableHeaderLen) + start + int64(kvTableFrameLen) + int64(len(key))
			if _, err := f.Write(frame); err != nil {
				return fail(err)
			}
			live += int64(len(frame))
			rows[key] = kvTableRowRef{offset: off, length: uint32(len(payload)), expireAt: ref.expireAt, frameLen: int64(len(frame))}
		}
		newRows[id] = rows
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	old := s.file
	if err := old.Sync(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := old.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Remove(s.path); err != nil {
		_ = os.Remove(tmp)
		// Best effort: reopen the old path so the store stays usable.
		s.file, _ = os.OpenFile(s.path, os.O_RDWR, 0o644)
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		s.file, _ = os.OpenFile(s.path, os.O_RDWR, 0o644)
		return err
	}
	nf, err := os.OpenFile(s.path, os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	s.file = nf
	for id, rows := range newRows {
		if tab := s.tables[id]; tab != nil {
			tab.rows = rows
		}
	}
	s.liveBytes = live
	s.garbageBytes = 0
	s.writesSinceSync = 0
	s.cacheClearLocked()
	return nil
}

// SetSyncGate changes KV_FSYNC_GATE online. Values <=0 are rejected.
func (s *KVTableStore) SetSyncGate(n int) error {
	if n <= 0 {
		return fmt.Errorf("KV_FSYNC_GATE must be >= 1")
	}
	s.syncGate.Store(int32(n))
	return nil
}

// KVTableDefs returns KV table definitions from master.
func (d *DB) KVTableDefs() []KVTableDef {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	out := make([]KVTableDef, 0)
	for _, mt := range d.master.Tables {
		if mt.Engine != "kv" {
			continue
		}
		cols := make([]Column, 0, len(mt.Columns))
		for _, c := range mt.Columns {
			cols = append(cols, Column{Name: c.Name, Type: Type(c.Type), Length: c.Length, Nullable: c.Nullable})
		}
		out = append(out, KVTableDef{ID: mt.ObjectID, Schema: mt.Schema, Name: mt.Name, Columns: cols})
	}
	return out
}

// CreateKVTable registers a KV table in master and the runtime store.
func (d *DB) CreateKVTable(schema, name string, cols []Column) (KVTableDef, error) {
	schema = strings.ToLower(strings.TrimSpace(schema))
	name = strings.ToLower(strings.TrimSpace(name))
	if schema == "" {
		schema = "main"
	}
	if name == "" {
		return KVTableDef{}, fmt.Errorf("KV table name is empty")
	}
	if schema != "main" {
		d.mu.RLock()
		_, ok := d.schemas[schema]
		d.mu.RUnlock()
		if !ok {
			return KVTableDef{}, wrapError(ErrorNotFound, ErrNotFound, "schema %q does not exist", schema)
		}
	}
	if err := validateKVTableColumns(cols); err != nil {
		return KVTableDef{}, err
	}
	d.masterMu.Lock()
	for _, mt := range d.master.Tables {
		if mt.Schema == schema && mt.Name == name {
			d.masterMu.Unlock()
			return KVTableDef{}, wrapError(ErrorAlreadyExists, ErrAlreadyExists, "table %q already exists", name)
		}
	}
	d.masterMu.Unlock()
	id, err := d.RegisterMasterTable(schema, name, "kv", "main", "KV TABLE", cols)
	if err != nil {
		return KVTableDef{}, err
	}
	def := KVTableDef{ID: id, Schema: schema, Name: name, Columns: cols}
	st, err := d.KVTableStore()
	if err == nil {
		err = st.Register(def)
	}
	if err != nil {
		_ = d.RemoveMasterTable(schema, name)
		return KVTableDef{}, err
	}
	return def, nil
}

// DropKVTable removes the catalog entry and clears its rows.
func (d *DB) DropKVTable(schema, name string) error {
	schema = strings.ToLower(strings.TrimSpace(schema))
	name = strings.ToLower(strings.TrimSpace(name))
	if schema == "" {
		schema = "main"
	}
	var def *KVTableDef
	for _, x := range d.KVTableDefs() {
		if x.Schema == schema && x.Name == name {
			x := x
			def = &x
			break
		}
	}
	if def == nil {
		return wrapError(ErrorNotFound, ErrNotFound, "KV table %q does not exist", name)
	}
	if st, err := d.KVTableStore(); err == nil {
		if err := st.DropTable(*def); err != nil {
			return err
		}
	}
	return d.RemoveMasterTable(schema, name)
}

// SetKVFsyncGate changes KV_FSYNC_GATE for this database and propagates it to
// an already-open KV table store.
func (d *DB) SetKVFsyncGate(n int) error {
	if n <= 0 {
		return fmt.Errorf("KV_FSYNC_GATE must be >= 1")
	}
	d.kvFsyncGate.Store(int32(n))
	d.kvMu.Lock()
	st := d.kvTable
	d.kvMu.Unlock()
	if st != nil {
		return st.SetSyncGate(n)
	}
	return nil
}

// DropTable clears a table's rows and removes its runtime registration.
func (s *KVTableStore) DropTable(def KVTableDef) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.readOnly {
		return fmt.Errorf("KV table is read-only or closed")
	}
	frame, err := encodeKVTableFrame(kvTableOpTruncate, def.ID, "", nil, 0)
	if err != nil {
		return err
	}
	if err := s.appendLocked(frame); err != nil {
		return err
	}
	delete(s.tables, def.ID)
	for k := range s.cache {
		if k.tableID == def.ID {
			delete(s.cache, k)
		}
	}
	s.cacheClearLocked()
	return nil
}

func validateKVTableColumns(cols []Column) error {
	seen := map[string]bool{}
	for _, c := range cols {
		name := strings.ToLower(c.Name)
		if name == "__key" || name == "__val" || name == "__ttl" {
			return fmt.Errorf("KV column %q is reserved", c.Name)
		}
		if seen[name] {
			return fmt.Errorf("KV column %q is duplicated", c.Name)
		}
		seen[name] = true
		if !kvColumnTypeAllowed(c.Type) {
			return fmt.Errorf("KV column %q has unsupported type %s", c.Name, c.Type.Name())
		}
	}
	return nil
}
