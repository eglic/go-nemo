// SPDX-License-Identifier: MIT

package engine

// WAL format and ARIES-style recovery, mirroring nemo::wal.
//
// Record header (41 bytes, little endian):
//   LSN u64, txn_id u64, prev_lsn u64, undo_next_lsn u64,
//   type u8, payload_len u32, checksum u32 (CRC32/IEEE over bytes 0..36 + payload)
//
// Segment header (24 bytes): magic 0x4b4c5741, version 1, segment_id u64,
// start_lsn u64. Segment IDs start at 1, matching WALManager.

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// walMaxSegmentSize is a variable so tests can force rotations.
var walMaxSegmentSize = 256 << 20

const (
	walRecHeaderSize        = 41
	walSegHeaderSize        = 24
	walSegMagic      uint32 = 0x4b4c5741
	walSegVersion    uint32 = 1

	walTypeTxnBegin        uint8 = 1
	walTypeTxnCommit       uint8 = 2
	walTypeTxnAbort        uint8 = 3
	walTypeTxnEnd          uint8 = 4
	walTypePageWrite       uint8 = 13
	walTypeCheckpointBegin uint8 = 20
	walTypeCheckpointEnd   uint8 = 21
	walTypeCLR             uint8 = 30

	walCheckpointStateMagic      uint64 = 0x31504b434f4d454e
	walCheckpointStateVersion    uint32 = 2
	walCheckpointStateHeaderSize        = 28
)

type walRecord struct {
	LSN         uint64
	TxnID       uint64
	PrevLSN     uint64
	UndoNextLSN uint64
	Type        uint8
	Payload     []byte
}

func walRecordBytes(r walRecord) []byte {
	payload := r.Payload
	if payload == nil {
		payload = []byte{}
	}
	b := make([]byte, walRecHeaderSize+len(payload))
	putU64(b, 0, r.LSN)
	putU64(b, 8, r.TxnID)
	putU64(b, 16, r.PrevLSN)
	putU64(b, 24, r.UndoNextLSN)
	b[32] = r.Type
	putU32(b, 33, uint32(len(payload)))
	copy(b[walRecHeaderSize:], payload)
	putU32(b, 37, walRecordChecksum(b))
	return b
}

func walRecordChecksum(b []byte) uint32 {
	n := len(b) - walRecHeaderSize
	tmp := make([]byte, 37+n)
	copy(tmp, b[:37])
	if n > 0 {
		copy(tmp[37:], b[walRecHeaderSize:])
	}
	return crc32.ChecksumIEEE(tmp)
}

func parseWalRecord(b []byte) (walRecord, int, error) {
	if len(b) < walRecHeaderSize {
		return walRecord{}, 0, fmt.Errorf("truncated WAL record header")
	}
	n := int(getU32(b, 33))
	if n < 0 || len(b) < walRecHeaderSize+n {
		return walRecord{}, 0, fmt.Errorf("truncated WAL record payload")
	}
	stored := getU32(b, 37)
	if stored != walRecordChecksum(b[:walRecHeaderSize+n]) {
		return walRecord{}, 0, fmt.Errorf("WAL record checksum mismatch")
	}
	r := walRecord{
		LSN:         getU64(b, 0),
		TxnID:       getU64(b, 8),
		PrevLSN:     getU64(b, 16),
		UndoNextLSN: getU64(b, 24),
		Type:        b[32],
	}
	if n > 0 {
		r.Payload = append([]byte(nil), b[walRecHeaderSize:walRecHeaderSize+n]...)
	}
	return r, walRecHeaderSize + n, nil
}

// WAL segment filenames are prefixed per engine so one directory can hold
// several engines' logs: NEMO=N, JSON=J, KV=K. Only the NEMO prefix is used
// today; the others are reserved for the planned engines.
const (
	walPrefixNemo = "N"
	walPrefixJSON = "J"
	walPrefixKV   = "K"
	walPrefixFIFO = "F"
)

func walSegmentName(prefix string, id uint64) string {
	return fmt.Sprintf("%s%08d.wal", prefix, id)
}

// walSegmentPath is the NEMO shorthand; engines with their own WAL pass their
// prefix through walSegmentPathFor.
func walSegmentPath(dir string, id uint64) string {
	return walSegmentPathFor(dir, walPrefixNemo, id)
}

func walSegmentPathFor(dir, prefix string, id uint64) string {
	return filepath.Join(dir, walSegmentName(prefix, id))
}

// hasValidWalRecordAfter reports whether a checksum-valid record starts at or
// after start. It prevents a truncated crash tail from masking real mid-stream
// corruption.
func hasValidWalRecordAfter(b []byte, start int) bool {
	for off := start; off+walRecHeaderSize <= len(b); off++ {
		if _, _, err := parseWalRecord(b[off:]); err == nil {
			return true
		}
	}
	return false
}

// readWALRecords is the NEMO shorthand for recoverers that only know NEMO.
func readWALRecords(dir string) ([]walRecord, map[uint64][2]uint64, uint64, error) {
	return readWALRecordsFor(dir, walPrefixNemo)
}

func readWALRecordsFor(dir, prefix string) ([]walRecord, map[uint64][2]uint64, uint64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, map[uint64][2]uint64{}, 0, nil
		}
		return nil, nil, 0, err
	}
	var ids []uint64
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || filepath.Ext(name) != ".wal" {
			continue
		}
		// 只读取本引擎前缀的段，其它引擎的日志互不干扰。
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		stem := strings.TrimPrefix(strings.TrimSuffix(name, ".wal"), prefix)
		if len(stem) != 8 {
			return nil, nil, 0, fmt.Errorf("invalid WAL segment filename %q", name)
		}
		id, err := strconv.ParseUint(stem, 10, 64)
		if err != nil || id == 0 {
			return nil, nil, 0, fmt.Errorf("invalid WAL segment filename %q", name)
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	var records []walRecord
	segments := make(map[uint64][2]uint64)
	var last uint64
	for _, id := range ids {
		b, err := os.ReadFile(walSegmentPathFor(dir, prefix, id))
		if err != nil {
			return nil, nil, 0, err
		}
		if len(b) == 0 {
			// A crash between creating the segment and writing its header
			// leaves a 0-byte file. There are no records to replay, so treat
			// it as an empty segment instead of refusing to open the database.
			continue
		}
		if len(b) < walSegHeaderSize {
			return nil, nil, 0, fmt.Errorf("WAL segment %d: header too short", id)
		}
		if got := getU32(b, 0); got != walSegMagic {
			return nil, nil, 0, fmt.Errorf("WAL segment %d: bad magic 0x%08x", id, got)
		}
		if got := getU32(b, 4); got != walSegVersion {
			return nil, nil, 0, fmt.Errorf("WAL segment %d: unsupported version %d", id, got)
		}
		if got := getU64(b, 8); got != id {
			return nil, nil, 0, fmt.Errorf("WAL segment %d: segment id mismatch %d", id, got)
		}
		// A segment created by checkpoint rotation is empty; its header still
		// carries the next LSN, so keep future LSNs monotonic across the gap.
		if start := getU64(b, 16); start > 0 && start-1 > last {
			last = start - 1
		}
		var first uint64
		for off := walSegHeaderSize; off < len(b); {
			r, size, err := parseWalRecord(b[off:])
			if err != nil {
				// A crash can leave a partial record at the tail of the most
				// recent segment. WAL records are appended before data pages
				// are modified, so such a tail is always safe to discard.
				// Corruption before later valid records is still fatal.
				if !hasValidWalRecordAfter(b, off+1) {
					b = b[:off]
					if err := os.WriteFile(walSegmentPathFor(dir, prefix, id), b, 0o644); err != nil {
						return nil, nil, 0, err
					}
					break
				}
				return nil, nil, 0, fmt.Errorf("WAL segment %d: %w", id, err)
			}
			if r.LSN == 0 || r.LSN <= last {
				return nil, nil, 0, fmt.Errorf("WAL segment %d: invalid LSN %d", id, r.LSN)
			}
			if first == 0 {
				first = r.LSN
			}
			last = r.LSN
			records = append(records, r)
			off += size
		}
		segments[id] = [2]uint64{first, last}
	}
	return records, segments, last, nil
}

// walNeedsRecovery reports whether the WAL holds records newer than the last
// durable checkpoint. Checkpoint bookkeeping records themselves do not count.
func walNeedsRecovery(dir string) (bool, error) {
	records, _, _, err := readWALRecords(filepath.Join(dir, "wal"))
	if err != nil {
		return false, err
	}
	if len(records) == 0 {
		return false, nil
	}
	master, err := readMasterRecord(filepath.Join(dir, "master.nm"))
	if err != nil {
		return false, err
	}
	if master == nil {
		return true, nil
	}
	for _, r := range records {
		if r.LSN <= master.CheckpointLSN {
			continue
		}
		// Checkpoint bookkeeping and the header page write it performs are
		// already reflected in data.nm. Only transaction records describe
		// work that still needs analysis/redo/undo.
		switch r.Type {
		case walTypeTxnBegin, walTypeTxnCommit, walTypeTxnAbort, walTypeTxnEnd, walTypeCLR:
			return true, nil
		}
	}
	return false, nil
}

type walTxnState struct {
	first uint64
	last  uint64
}

type walManager struct {
	mu         sync.Mutex
	dir        string
	prefix     string
	file       *os.File
	segmentID  uint64
	segments   map[uint64][2]uint64
	nextLSN    uint64
	flushedLSN uint64
	txnLast    map[uint64]uint64
	active     map[uint64]*walTxnState
	maxTxnID   uint64
}

func newWALManager(dir, prefix string) (*walManager, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	records, segments, last, err := readWALRecordsFor(dir, prefix)
	if err != nil {
		return nil, err
	}
	w := &walManager{
		dir:        dir,
		prefix:     prefix,
		segments:   segments,
		nextLSN:    last + 1,
		flushedLSN: last,
		txnLast:    make(map[uint64]uint64),
		active:     make(map[uint64]*walTxnState),
	}
	for _, r := range records {
		if r.TxnID == 0 {
			continue
		}
		w.txnLast[r.TxnID] = r.LSN
		if r.TxnID > w.maxTxnID {
			w.maxTxnID = r.TxnID
		}
		if r.Type == walTypeTxnBegin {
			w.active[r.TxnID] = &walTxnState{first: r.LSN, last: r.LSN}
		} else if st := w.active[r.TxnID]; st != nil {
			st.last = r.LSN
		}
		if r.Type == walTypeTxnCommit || r.Type == walTypeTxnEnd || r.Type == walTypeTxnAbort {
			delete(w.active, r.TxnID)
		}
	}
	if len(segments) == 0 {
		id := uint64(1)
		hdr := make([]byte, walSegHeaderSize)
		putU32(hdr, 0, walSegMagic)
		putU32(hdr, 4, walSegVersion)
		putU64(hdr, 8, id)
		putU64(hdr, 16, w.nextLSN)
		if err := os.WriteFile(walSegmentPathFor(dir, prefix, id), hdr, 0o644); err != nil {
			return nil, err
		}
		w.segmentID = id
		w.segments[id] = [2]uint64{0, 0}
	} else {
		for id := range segments {
			if id > w.segmentID {
				w.segmentID = id
			}
		}
	}
	f, err := os.OpenFile(walSegmentPathFor(dir, prefix, w.segmentID), os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	w.file = f
	return w, nil
}

func (w *walManager) append(typ uint8, txnID uint64, payload []byte) (uint64, error) {
	return w.appendWithUndo(typ, txnID, 0, payload)
}

func (w *walManager) appendWithUndo(typ uint8, txnID, undoNext uint64, payload []byte) (uint64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.appendRecordLocked(typ, txnID, undoNext, payload, true)
}

// appendBatched writes a record without fsync; the caller must call
// flushPending once all records of the group are written (JSON engine does one
// sync per commit group instead of one per page image).
func (w *walManager) appendBatched(typ uint8, txnID uint64, payload []byte) (uint64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.appendRecordLocked(typ, txnID, 0, payload, false)
}

// flushPending makes every appended record durable.
func (w *walManager) flushPending() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	if err := w.file.Sync(); err != nil {
		return err
	}
	w.flushedLSN = w.nextLSN - 1
	return nil
}

func (w *walManager) appendRecordLocked(typ uint8, txnID, undoNext uint64, payload []byte, syncRecord bool) (uint64, error) {
	var prev uint64
	if txnID != 0 && undoNext == 0 {
		prev = w.txnLast[txnID]
	}
	r := walRecord{
		LSN:         w.nextLSN,
		TxnID:       txnID,
		PrevLSN:     prev,
		UndoNextLSN: undoNext,
		Type:        typ,
		Payload:     payload,
	}
	b := walRecordBytes(r)
	st, err := w.file.Stat()
	if err != nil {
		return 0, err
	}
	if st.Size()+int64(len(b)) > int64(walMaxSegmentSize) {
		if err := w.rollSegmentLocked(); err != nil {
			return 0, err
		}
	}
	if _, err := w.file.Write(b); err != nil {
		return 0, err
	}
	if syncRecord {
		if err := w.file.Sync(); err != nil {
			return 0, err
		}
		w.flushedLSN = r.LSN
	}
	w.updateStateLocked(r)
	w.nextLSN++
	rng := w.segments[w.segmentID]
	if rng[0] == 0 {
		rng[0] = r.LSN
	}
	rng[1] = r.LSN
	w.segments[w.segmentID] = rng
	return r.LSN, nil
}

func (w *walManager) updateStateLocked(r walRecord) {
	if r.TxnID == 0 {
		return
	}
	w.txnLast[r.TxnID] = r.LSN
	if r.TxnID > w.maxTxnID {
		w.maxTxnID = r.TxnID
	}
	if r.Type == walTypeTxnBegin {
		w.active[r.TxnID] = &walTxnState{first: r.LSN, last: r.LSN}
	} else if st := w.active[r.TxnID]; st != nil {
		st.last = r.LSN
	}
	if r.Type == walTypeTxnCommit || r.Type == walTypeTxnAbort || r.Type == walTypeTxnEnd {
		delete(w.active, r.TxnID)
	}
}

func (w *walManager) rollSegmentLocked() error {
	if err := w.file.Sync(); err != nil {
		return err
	}
	if err := w.file.Close(); err != nil {
		return err
	}
	w.segmentID++
	id := w.segmentID
	hdr := make([]byte, walSegHeaderSize)
	putU32(hdr, 0, walSegMagic)
	putU32(hdr, 4, walSegVersion)
	putU64(hdr, 8, id)
	putU64(hdr, 16, w.nextLSN)
	if err := os.WriteFile(walSegmentPathFor(w.dir, w.prefix, id), hdr, 0o644); err != nil {
		return err
	}
	f, err := os.OpenFile(walSegmentPathFor(w.dir, w.prefix, id), os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	w.file = f
	w.segments[id] = [2]uint64{0, 0}
	return nil
}

func (w *walManager) hasActiveLocked() bool {
	return len(w.active) > 0
}

// rotateAfterCheckpoint starts a fresh empty segment and removes every older
// segment. The caller must have made the data file and checkpoint master
// durable and must not have active transactions (their undo records would be
// in the deleted segments).
func (w *walManager) rotateAfterCheckpoint() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hasActiveLocked() {
		return nil
	}
	if err := w.rollSegmentLocked(); err != nil {
		return err
	}
	// Make the new segment header durable before dropping the old segments.
	if err := w.file.Sync(); err != nil {
		return err
	}
	// Delete oldest-first: the checkpoint begin/end marker lives in the newest
	// old segment, so a crash mid-delete never leaves older records with the
	// marker already gone (recovery would not find its checkpoint state).
	ids := make([]uint64, 0, len(w.segments))
	for id := range w.segments {
		if id != w.segmentID {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if err := os.Remove(walSegmentPathFor(w.dir, w.prefix, id)); err != nil && !os.IsNotExist(err) {
			return err
		}
		delete(w.segments, id)
	}
	return nil
}

func (w *walManager) flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	return w.file.Sync()
}

func (w *walManager) close() error {
	if err := w.flush(); err != nil {
		_ = w.file.Close()
		return err
	}
	return w.file.Close()
}

func (w *walManager) appendCheckpointEnd(st checkpointState) (uint64, error) {
	return w.append(walTypeCheckpointEnd, 0, marshalCheckpointState(st))
}

func (w *walManager) maxTransactionID() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.maxTxnID
}

func (w *walManager) activeTransactions() []checkpointTxn {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]checkpointTxn, 0, len(w.active))
	for id, st := range w.active {
		out = append(out, checkpointTxn{ID: id, First: st.first, Last: st.last})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// truncateCheckpointed deletes every closed segment. Call it only after the
// data file has been fsynced, so the deleted records are already checkpointed.
func (w *walManager) truncateCheckpointed() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	keep := walSegmentName(w.prefix, w.segmentID)
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), w.prefix) || e.Name() == keep {
			continue
		}
		if err := os.Remove(filepath.Join(w.dir, e.Name())); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	for id := range w.segments {
		if id != w.segmentID {
			delete(w.segments, id)
		}
	}
	return nil
}

type checkpointTxn struct {
	ID    uint64
	First uint64
	Last  uint64
}

type checkpointDirty struct {
	SpaceID uint64
	PageID  uint64
	RecLSN  uint64
}

type checkpointState struct {
	MaxTxnID uint64
	Txns     []checkpointTxn
	Dirty    []checkpointDirty
}

func marshalCheckpointState(st checkpointState) []byte {
	txns := append([]checkpointTxn(nil), st.Txns...)
	sort.Slice(txns, func(i, j int) bool { return txns[i].ID < txns[j].ID })
	dirty := append([]checkpointDirty(nil), st.Dirty...)
	sort.Slice(dirty, func(i, j int) bool {
		if dirty[i].SpaceID != dirty[j].SpaceID {
			return dirty[i].SpaceID < dirty[j].SpaceID
		}
		return dirty[i].PageID < dirty[j].PageID
	})
	b := make([]byte, 0, walCheckpointStateHeaderSize+len(txns)*24+len(dirty)*24)
	b = binary.LittleEndian.AppendUint64(b, walCheckpointStateMagic)
	b = binary.LittleEndian.AppendUint32(b, walCheckpointStateVersion)
	b = binary.LittleEndian.AppendUint64(b, st.MaxTxnID)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(txns)))
	b = binary.LittleEndian.AppendUint32(b, uint32(len(dirty)))
	for _, t := range txns {
		b = binary.LittleEndian.AppendUint64(b, t.ID)
		b = binary.LittleEndian.AppendUint64(b, t.First)
		b = binary.LittleEndian.AppendUint64(b, t.Last)
	}
	for _, p := range dirty {
		b = binary.LittleEndian.AppendUint64(b, p.SpaceID)
		b = binary.LittleEndian.AppendUint64(b, p.PageID)
		b = binary.LittleEndian.AppendUint64(b, p.RecLSN)
	}
	return b
}

func parseCheckpointState(b []byte) (checkpointState, error) {
	var st checkpointState
	if len(b) < walCheckpointStateHeaderSize {
		return st, fmt.Errorf("checkpoint state too short")
	}
	if got := binary.LittleEndian.Uint64(b[0:8]); got != walCheckpointStateMagic {
		return st, fmt.Errorf("bad checkpoint state magic 0x%016x", got)
	}
	if got := binary.LittleEndian.Uint32(b[8:12]); got != walCheckpointStateVersion {
		return st, fmt.Errorf("unsupported checkpoint state version %d", got)
	}
	st.MaxTxnID = binary.LittleEndian.Uint64(b[12:20])
	nTxn := int(binary.LittleEndian.Uint32(b[20:24]))
	nDirty := int(binary.LittleEndian.Uint32(b[24:28]))
	want := walCheckpointStateHeaderSize + nTxn*24 + nDirty*24
	if len(b) != want {
		return st, fmt.Errorf("checkpoint state size mismatch: got %d want %d", len(b), want)
	}
	off := walCheckpointStateHeaderSize
	for i := 0; i < nTxn; i++ {
		t := checkpointTxn{
			ID:    binary.LittleEndian.Uint64(b[off : off+8]),
			First: binary.LittleEndian.Uint64(b[off+8 : off+16]),
			Last:  binary.LittleEndian.Uint64(b[off+16 : off+24]),
		}
		if t.ID == 0 || t.First == 0 || t.Last < t.First {
			return st, fmt.Errorf("invalid checkpoint transaction entry")
		}
		st.Txns = append(st.Txns, t)
		off += 24
	}
	for i := 0; i < nDirty; i++ {
		p := checkpointDirty{
			SpaceID: binary.LittleEndian.Uint64(b[off : off+8]),
			PageID:  binary.LittleEndian.Uint64(b[off+8 : off+16]),
			RecLSN:  binary.LittleEndian.Uint64(b[off+16 : off+24]),
		}
		if p.SpaceID == 0 || p.RecLSN == 0 {
			return st, fmt.Errorf("invalid checkpoint dirty page entry")
		}
		st.Dirty = append(st.Dirty, p)
		off += 24
	}
	return st, nil
}

type pageImage struct {
	SpaceID  uint64
	PageID   uint64
	PageSize uint32
	Before   []byte
	After    []byte
}

func parsePageImage(r walRecord) (pageImage, error) {
	var img pageImage
	if len(r.Payload) < 20 {
		return img, fmt.Errorf("page-write payload too short")
	}
	img.SpaceID = binary.LittleEndian.Uint64(r.Payload[0:8])
	img.PageID = binary.LittleEndian.Uint64(r.Payload[8:16])
	img.PageSize = binary.LittleEndian.Uint32(r.Payload[16:20])
	if img.PageSize == 0 || len(r.Payload) != 20+int(img.PageSize)*2 {
		return img, fmt.Errorf("page-write payload size mismatch")
	}
	img.Before = r.Payload[20 : 20+int(img.PageSize)]
	img.After = r.Payload[20+int(img.PageSize):]
	return img, nil
}

func makePageImagePayload(spaceID, id uint64, before, after []byte) []byte {
	b := make([]byte, 0, 20+len(before)+len(after))
	b = binary.LittleEndian.AppendUint64(b, spaceID)
	b = binary.LittleEndian.AppendUint64(b, id)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(before)))
	b = append(b, before...)
	b = append(b, after...)
	return b
}

type masterRecord struct {
	CheckpointLSN uint64
	Timestamp     uint64
}

func readMasterRecord(path string) (*masterRecord, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(b) != 32 || string(b[0:8]) != "NEMOMCP1" {
		return nil, fmt.Errorf("invalid master record")
	}
	if got := binary.LittleEndian.Uint32(b[8:12]); got != 1 {
		return nil, fmt.Errorf("unsupported master record version %d", got)
	}
	if got := binary.LittleEndian.Uint32(b[28:32]); got != calculateChecksum(b[:28]) {
		return nil, fmt.Errorf("master record checksum mismatch")
	}
	lsn := binary.LittleEndian.Uint64(b[12:20])
	if lsn == 0 {
		return nil, fmt.Errorf("invalid master checkpoint LSN")
	}
	return &masterRecord{CheckpointLSN: lsn, Timestamp: binary.LittleEndian.Uint64(b[20:28])}, nil
}

func writeMasterRecord(path string, lsn uint64) error {
	b := make([]byte, 0, 32)
	b = append(b, []byte("NEMOMCP1")...)
	b = binary.LittleEndian.AppendUint32(b, 1)
	b = binary.LittleEndian.AppendUint64(b, lsn)
	b = binary.LittleEndian.AppendUint64(b, uint64(time.Now().UnixNano()))
	b = binary.LittleEndian.AppendUint32(b, calculateChecksum(b))
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type recoveryTxn struct {
	first     uint64
	last      uint64
	committed bool
	ended     bool
}

func checkpointStateAt(records []walRecord, lsn uint64) (checkpointState, error) {
	var st checkpointState
	found := false
	for _, r := range records {
		if r.LSN < lsn {
			continue
		}
		if !found {
			if r.LSN != lsn || r.Type != walTypeCheckpointBegin {
				return st, fmt.Errorf("master checkpoint LSN %d is not a begin record", lsn)
			}
			found = true
			continue
		}
		if r.Type == walTypeCheckpointEnd {
			return parseCheckpointState(r.Payload)
		}
	}
	return st, fmt.Errorf("checkpoint end record missing for LSN %d", lsn)
}

// pageKey identifies one page inside one space for the recovery dirty page
// table.
type pageKey struct {
	space uint64
	page  uint64
}

// walSpaceResolver maps a page-image SpaceID to its PagedFile. All NEMO
// spaces share one WAL, so recovery must route every image to its own file.
type walSpaceResolver func(spaceID uint64) (*PagedFile, error)

func recoverWAL(w *walManager, resolve walSpaceResolver) error {
	records, _, _, err := readWALRecords(w.dir)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return nil
	}
	touched := make(map[*PagedFile]bool)
	fileFor := func(spaceID uint64) (*PagedFile, error) {
		pf, err := resolve(spaceID)
		if err != nil {
			return nil, err
		}
		touched[pf] = true
		return pf, nil
	}
	byLSN := make(map[uint64]walRecord, len(records))
	for _, r := range records {
		byLSN[r.LSN] = r
	}

	txns := make(map[uint64]*recoveryTxn)
	dirty := make(map[pageKey]uint64)
	var analysisStart, redoStart uint64
	master, err := readMasterRecord(filepath.Join(filepath.Dir(w.dir), "master.nm"))
	if err != nil {
		return err
	}
	if master != nil {
		if records[0].LSN > master.CheckpointLSN {
			// Checkpoint rotation removed the segment holding the master
			// checkpoint marker (safe only when no transactions were active).
			// The data file already reflects that checkpoint, so analysis and
			// redo can start at the first surviving record.
			analysisStart = records[0].LSN
			redoStart = records[0].LSN
		} else {
			st, err := checkpointStateAt(records, master.CheckpointLSN)
			if err != nil {
				return err
			}
			analysisStart = master.CheckpointLSN
			redoStart = master.CheckpointLSN
			for _, t := range st.Txns {
				txns[t.ID] = &recoveryTxn{first: t.First, last: t.Last}
			}
			for _, p := range st.Dirty {
				dirty[pageKey{p.SpaceID, p.PageID}] = p.RecLSN
				if redoStart == master.CheckpointLSN || p.RecLSN < redoStart {
					redoStart = p.RecLSN
				}
			}
		}
	}

	for _, r := range records {
		if r.LSN < analysisStart {
			continue
		}
		if r.Type == walTypeCheckpointEnd {
			st, err := parseCheckpointState(r.Payload)
			if err != nil {
				return err
			}
			txns = make(map[uint64]*recoveryTxn, len(st.Txns))
			for _, t := range st.Txns {
				txns[t.ID] = &recoveryTxn{first: t.First, last: t.Last}
			}
			dirty = make(map[pageKey]uint64, len(st.Dirty))
			for _, p := range st.Dirty {
				dirty[pageKey{p.SpaceID, p.PageID}] = p.RecLSN
			}
			continue
		}
		if r.TxnID != 0 {
			st := txns[r.TxnID]
			if st == nil {
				st = &recoveryTxn{}
				txns[r.TxnID] = st
			}
			if st.first == 0 || r.Type == walTypeTxnBegin {
				st.first = r.LSN
			}
			st.last = r.LSN
			switch r.Type {
			case walTypeTxnCommit:
				st.committed = true
			case walTypeTxnAbort:
				st.committed = false
			case walTypeTxnEnd:
				st.ended = true
			}
		}
		if r.Type == walTypePageWrite || r.Type == walTypeCLR {
			img, err := parsePageImage(r)
			if err != nil {
				return err
			}
			key := pageKey{img.SpaceID, img.PageID}
			if prev, ok := dirty[key]; !ok || r.LSN < prev {
				dirty[key] = r.LSN
			}
		}
	}

	if redoStart == 0 {
		redoStart = records[0].LSN
	}
	for _, r := range records {
		if r.LSN < redoStart || (r.Type != walTypePageWrite && r.Type != walTypeCLR) {
			continue
		}
		img, err := parsePageImage(r)
		if err != nil {
			return err
		}
		rpf, err := fileFor(img.SpaceID)
		if err != nil {
			return err
		}
		if err := redoPage(rpf, r); err != nil {
			return err
		}
	}

	losers := make([]uint64, 0, len(txns))
	for id, st := range txns {
		if !st.committed && !st.ended && st.last != 0 {
			losers = append(losers, id)
		}
	}
	sort.Slice(losers, func(i, j int) bool { return losers[i] < losers[j] })
	for _, id := range losers {
		st := txns[id]
		lsn := st.last
		seen := make(map[uint64]bool)
		for lsn != 0 {
			if seen[lsn] {
				return fmt.Errorf("WAL undo cycle at LSN %d", lsn)
			}
			seen[lsn] = true
			r, ok := byLSN[lsn]
			if !ok {
				return fmt.Errorf("WAL undo record %d missing", lsn)
			}
			next := r.PrevLSN
			switch r.Type {
			case walTypePageWrite:
				img, err := parsePageImage(r)
				if err != nil {
					return err
				}
				upf, err := fileFor(img.SpaceID)
				if err != nil {
					return err
				}
				if err := undoPage(w, upf, r); err != nil {
					return err
				}
			case walTypeCLR:
				next = r.UndoNextLSN
			}
			lsn = next
		}
		if _, err := w.append(walTypeTxnAbort, id, nil); err != nil {
			return err
		}
		if _, err := w.append(walTypeTxnEnd, id, nil); err != nil {
			return err
		}
	}
	if err := w.flush(); err != nil {
		return err
	}
	for pf := range touched {
		if err := pf.reloadHeader(); err != nil {
			return err
		}
	}
	return nil
}

func redoPage(pf *PagedFile, r walRecord) error {
	img, err := parsePageImage(r)
	if err != nil {
		return err
	}
	if int(img.PageSize) != pf.pageSize {
		return fmt.Errorf("page image size %d does not match page size %d", img.PageSize, pf.pageSize)
	}
	p := make(Page, pf.pageSize)
	copy(p, img.After)
	if img.PageID != 0 {
		h := p.header()
		if h.LSN >= r.LSN {
			return nil
		}
		h.LSN = r.LSN
		h.Checksum = 0
		p.setHeader(h)
		h.Checksum = calculateChecksum(p)
		p.setHeader(h)
	}
	return pf.writeRecoveryPage(img.PageID, p)
}

func undoPage(w *walManager, pf *PagedFile, r walRecord) error {
	img, err := parsePageImage(r)
	if err != nil {
		return err
	}
	payload := makePageImagePayload(img.SpaceID, img.PageID, img.Before, img.Before)
	lsn, err := w.appendWithUndo(walTypeCLR, r.TxnID, r.PrevLSN, payload)
	if err != nil {
		return err
	}
	if err := w.flush(); err != nil {
		return err
	}
	return redoPage(pf, walRecord{LSN: lsn, TxnID: r.TxnID, Type: walTypeCLR, Payload: payload})
}
