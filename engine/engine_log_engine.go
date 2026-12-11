// SPDX-License-Identifier: MIT

package engine

// LOG engine v1: a standalone append-only main.lg. Rows are immutable; the
// only writes are CREATE TABLE, APPEND, TRUNCATE and DROP. The first version
// keeps decoded rows in memory and replays the AOF on open; segment pruning
// and per-column segment indexes come next.

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	logMagic     = "LGD1"
	logVersion   = uint16(1)
	logHeaderLen = 32
	logFrameLen  = 12
	logMaxName   = 1024
	logMaxFrame  = 64 << 20

	logOpCreate   = uint8(1)
	logOpAppend   = uint8(2)
	logOpTruncate = uint8(3)
	logOpDrop     = uint8(4)
	logOpRotate   = uint8(5)
	logOpPrune    = uint8(6)
	logOpSegStart = uint8(7)
	logOpSegEnd   = uint8(8)
	// Chunked rotate/archive copy: rows go in bounded frames and the last
	// chunk prunes the source, so a crash leaves a resumable partial archive.
	logOpRotateChunk = uint8(9)
	logOpAppendRows  = uint8(10)
	// logRotateChunkRows/bytes bound one rotate or archive-copy frame well
	// under logMaxFrame.
	logRotateChunkRows  = 65536
	logRotateChunkBytes = 32 << 20
)

type logRow struct {
	Seq       int64
	Timestamp int64
	Vals      []Value
}

type logSegment struct {
	StartIndex int
	Count      int
	MinSeq     int64
	MaxSeq     int64
	MinTS      int64
	MaxTS      int64
}

type logTable struct {
	Name        string
	Parent      string
	Columns     []Column
	Rows        []logRow
	NextSeq     uint64
	SegmentRows int
	Segments    []logSegment
}

type logEngine struct {
	path     string
	file     *os.File
	mu       sync.RWMutex
	tables   map[string]*logTable
	readOnly bool
	closed   bool
}

func logEnginePath(dir string) string { return filepath.Join(dir, "main.lg") }

func encodeLogHeader(createdAt int64) []byte {
	b := make([]byte, logHeaderLen)
	copy(b[0:4], logMagic)
	binary.LittleEndian.PutUint16(b[4:6], logVersion)
	binary.LittleEndian.PutUint64(b[8:16], uint64(createdAt))
	binary.LittleEndian.PutUint32(b[24:28], calculateChecksum(b[:24]))
	return b
}

func decodeLogHeader(b []byte) error {
	if len(b) < logHeaderLen || string(b[:4]) != logMagic {
		return fmt.Errorf("invalid LOG header magic")
	}
	if v := binary.LittleEndian.Uint16(b[4:6]); v != logVersion {
		return fmt.Errorf("unsupported LOG format version %d", v)
	}
	if binary.LittleEndian.Uint32(b[24:28]) != calculateChecksum(b[:24]) {
		return fmt.Errorf("LOG header checksum mismatch")
	}
	return nil
}

func encodeLogFrame(op uint8, payload []byte) ([]byte, error) {
	if len(payload) > logMaxFrame {
		return nil, fmt.Errorf("LOG frame too large: %d", len(payload))
	}
	b := make([]byte, logFrameLen+len(payload))
	b[0] = op
	binary.LittleEndian.PutUint32(b[4:8], uint32(len(payload)))
	copy(b[logFrameLen:], payload)
	crc := calculateChecksum(append(append([]byte(nil), b[:8]...), payload...))
	binary.LittleEndian.PutUint32(b[8:12], crc)
	return b, nil
}

func decodeLogFrame(b []byte) (op uint8, payload []byte, total int, err error) {
	if len(b) < logFrameLen {
		return 0, nil, 0, io.ErrUnexpectedEOF
	}
	op = b[0]
	n := int(binary.LittleEndian.Uint32(b[4:8]))
	if n < 0 || n > logMaxFrame {
		return 0, nil, 0, fmt.Errorf("invalid LOG frame length")
	}
	total = logFrameLen + n
	if len(b) < total {
		return 0, nil, 0, io.ErrUnexpectedEOF
	}
	want := binary.LittleEndian.Uint32(b[8:12])
	got := calculateChecksum(append(append([]byte(nil), b[:8]...), b[logFrameLen:total]...))
	if want != got {
		return 0, nil, 0, fmt.Errorf("LOG frame checksum mismatch")
	}
	return op, b[logFrameLen:total], total, nil
}

func openLogEngine(dir string) (*logEngine, error) {
	return openLogEngineAt(logEnginePath(dir), false)
}
func openLogEngineReadOnly(dir string) (*logEngine, error) {
	return openLogEngineAt(logEnginePath(dir), true)
}

func openLogEngineAt(path string, readOnly bool) (*logEngine, error) {
	st, err := os.Stat(path)
	fresh := false
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		if readOnly {
			return nil, os.ErrNotExist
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
	e := &logEngine{path: path, file: f, tables: make(map[string]*logTable), readOnly: readOnly}
	if fresh {
		if readOnly {
			_ = f.Close()
			return nil, os.ErrNotExist
		}
		if _, err := f.Write(encodeLogHeader(time.Now().UnixNano())); err != nil {
			_ = f.Close()
			return nil, err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return nil, err
		}
		return e, nil
	}
	if err := e.replay(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return e, nil
}

func (e *logEngine) replay() error {
	st, err := e.file.Stat()
	if err != nil {
		return err
	}
	size := st.Size()
	if size < logHeaderLen {
		return fmt.Errorf("LOG file is truncated (header)")
	}
	h := make([]byte, logHeaderLen)
	if _, err := e.file.ReadAt(h, 0); err != nil {
		return err
	}
	if err := decodeLogHeader(h); err != nil {
		return err
	}
	off := int64(logHeaderLen)
	hdr := make([]byte, logFrameLen)
	for off < size {
		if size-off < logFrameLen {
			if e.readOnly {
				return fmt.Errorf("LOG file has a partial tail frame")
			}
			return e.file.Truncate(off)
		}
		if _, err := e.file.ReadAt(hdr, off); err != nil {
			return err
		}
		n := int64(binary.LittleEndian.Uint32(hdr[4:8]))
		if n < 0 || n > logMaxFrame {
			return fmt.Errorf("LOG corruption at %d: invalid frame length", off)
		}
		total := int64(logFrameLen) + n
		if off+total > size {
			if e.readOnly {
				return fmt.Errorf("LOG file has a partial tail frame")
			}
			return e.file.Truncate(off)
		}
		buf := make([]byte, total)
		if _, err := e.file.ReadAt(buf, off); err != nil {
			return err
		}
		op, payload, _, err := decodeLogFrame(buf)
		if err != nil {
			return fmt.Errorf("LOG corruption at %d: %w", off, err)
		}
		if err := e.applyFrameLocked(op, payload); err != nil {
			return fmt.Errorf("LOG replay at %d: %w", off, err)
		}
		off += total
	}
	return nil
}

// --- payload codec -------------------------------------------------------

type logWriter struct{ b []byte }

func (w *logWriter) u8(v uint8)     { w.b = append(w.b, v) }
func (w *logWriter) u16(v uint16)   { w.b = binary.LittleEndian.AppendUint16(w.b, v) }
func (w *logWriter) u32(v uint32)   { w.b = binary.LittleEndian.AppendUint32(w.b, v) }
func (w *logWriter) u64(v uint64)   { w.b = binary.LittleEndian.AppendUint64(w.b, v) }
func (w *logWriter) i64(v int64)    { w.b = binary.LittleEndian.AppendUint64(w.b, uint64(v)) }
func (w *logWriter) str(s string)   { w.u32(uint32(len(s))); w.b = append(w.b, s...) }
func (w *logWriter) bytes(p []byte) { w.u32(uint32(len(p))); w.b = append(w.b, p...) }

type logReader struct {
	b   []byte
	off int
	err error
}

func (r *logReader) take(n int) []byte {
	if r.err != nil || n < 0 || r.off+n > len(r.b) {
		r.err = io.ErrUnexpectedEOF
		return nil
	}
	p := r.b[r.off : r.off+n]
	r.off += n
	return p
}
func (r *logReader) u8() uint8 {
	p := r.take(1)
	if p == nil {
		return 0
	}
	return p[0]
}
func (r *logReader) u16() uint16 {
	p := r.take(2)
	if p == nil {
		return 0
	}
	return binary.LittleEndian.Uint16(p)
}
func (r *logReader) u32() uint32 {
	p := r.take(4)
	if p == nil {
		return 0
	}
	return binary.LittleEndian.Uint32(p)
}
func (r *logReader) u64() uint64 {
	p := r.take(8)
	if p == nil {
		return 0
	}
	return binary.LittleEndian.Uint64(p)
}
func (r *logReader) i64() int64    { return int64(r.u64()) }
func (r *logReader) str() string   { p := r.take(int(r.u32())); return string(p) }
func (r *logReader) bytes() []byte { p := r.take(int(r.u32())); return append([]byte(nil), p...) }

func encodeLogCreate(t *logTable) []byte {
	w := &logWriter{}
	w.str(t.Name)
	w.u32(uint32(len(t.Columns)))
	for _, c := range t.Columns {
		w.str(c.Name)
		w.u16(uint16(c.Type))
		w.u32(uint32(c.Length))
		if c.Nullable {
			w.u8(1)
		} else {
			w.u8(0)
		}
	}
	w.str(t.Parent)
	w.u32(uint32(t.SegmentRows))
	return w.b
}

func decodeLogCreate(p []byte) (*logTable, error) {
	r := &logReader{b: p}
	t := &logTable{Name: r.str(), NextSeq: 1}
	n := int(r.u32())
	if r.err != nil || n < 0 || n > 4096 || t.Name == "" {
		return nil, fmt.Errorf("invalid LOG table definition")
	}
	for i := 0; i < n; i++ {
		c := Column{Name: r.str(), Type: Type(r.u16()), Length: int(r.u32())}
		c.Nullable = r.u8() != 0
		if r.err != nil || c.Name == "" {
			return nil, fmt.Errorf("invalid LOG column")
		}
		c.Table = t.Name
		t.Columns = append(t.Columns, c)
	}
	t.Parent = r.str()
	if seg := int(r.u32()); seg > 0 {
		t.SegmentRows = seg
	}
	return t, r.err
}

func encodeLogAppend(t *logTable, row logRow) ([]byte, error) {
	w := &logWriter{}
	w.str(t.Name)
	w.i64(row.Timestamp)
	w.i64(row.Seq)
	w.u32(uint32(len(row.Vals)))
	for i, v := range row.Vals {
		if i >= len(t.Columns) {
			return nil, fmt.Errorf("too many values")
		}
		if v.IsNull() {
			w.u8(0)
			continue
		}
		w.u8(1)
		p, err := serializeValue(v)
		if err != nil {
			return nil, err
		}
		w.bytes(p)
	}
	return w.b, nil
}

func decodeLogAppend(p []byte, t *logTable) (logRow, error) {
	r := &logReader{b: p}
	name := r.str()
	if r.err != nil || name != t.Name {
		return logRow{}, fmt.Errorf("LOG append table mismatch")
	}
	row := logRow{Timestamp: r.i64(), Seq: r.i64()}
	n := int(r.u32())
	if r.err != nil || n != len(t.Columns) {
		return logRow{}, fmt.Errorf("LOG append column count mismatch")
	}
	row.Vals = make([]Value, 0, n)
	for i := 0; i < n; i++ {
		has := r.u8()
		if has == 0 {
			row.Vals = append(row.Vals, NullValue())
			continue
		}
		b := r.bytes()
		if r.err != nil {
			return logRow{}, r.err
		}
		v, err := deserializeValue(b, t.Columns[i].Type)
		if err != nil {
			return logRow{}, err
		}
		row.Vals = append(row.Vals, v)
	}
	return row, r.err
}

func (e *logEngine) applyFrameLocked(op uint8, p []byte) error {
	switch op {
	case logOpCreate:
		t, err := decodeLogCreate(p)
		if err != nil {
			return err
		}
		e.tables[t.Name] = t
	case logOpAppend:
		r := &logReader{b: p}
		name := r.str()
		if r.err != nil {
			return r.err
		}
		t := e.tables[name]
		if t == nil {
			return fmt.Errorf("LOG table %q does not exist", name)
		}
		row, err := decodeLogAppend(p, t)
		if err != nil {
			return err
		}
		t.Rows = append(t.Rows, row)
		if uint64(row.Seq) >= t.NextSeq {
			t.NextSeq = uint64(row.Seq) + 1
		}
	case logOpTruncate:
		r := &logReader{b: p}
		name := r.str()
		if r.err != nil {
			return r.err
		}
		if t := e.tables[name]; t != nil {
			t.Rows = nil
			t.NextSeq = 1
			t.Segments = nil
		}
	case logOpDrop:
		r := &logReader{b: p}
		name := r.str()
		if r.err != nil {
			return r.err
		}
		delete(e.tables, name)
	case logOpPrune:
		r := &logReader{b: p}
		name := r.str()
		cutoff := r.i64()
		if r.err != nil {
			return r.err
		}
		if t := e.tables[name]; t != nil {
			var kept []logRow
			for _, row := range t.Rows {
				if row.Timestamp >= cutoff {
					kept = append(kept, row)
				}
			}
			t.Rows = kept
			e.rebuildSegments(t)
		}
	case logOpRotate:
		_, archive, cutoff, rows, err := decodeLogRotate(p, e.tables)
		if err != nil {
			return err
		}
		src := e.tables[archive.Parent]
		if src == nil {
			return fmt.Errorf("LOG rotate source %q missing", archive.Parent)
		}
		var kept []logRow
		for _, r := range src.Rows {
			if r.Timestamp < cutoff {
				continue
			}
			kept = append(kept, r)
		}
		src.Rows = kept
		e.rebuildSegments(src)
		for _, r := range rows {
			e.addRowLocked(archive, r)
		}
		e.tables[archive.Name] = archive
	case logOpRotateChunk:
		chunk, err := decodeLogRotateChunk(p, e.tables)
		if err != nil {
			return err
		}
		src := e.tables[chunk.Source]
		if src == nil {
			return fmt.Errorf("LOG rotate source %q missing", chunk.Source)
		}
		arch := e.tables[chunk.Archive]
		if arch == nil {
			arch = &logTable{Name: chunk.Archive, Parent: chunk.Source, Columns: append([]Column(nil), src.Columns...), NextSeq: 1, SegmentRows: chunk.SegmentRows}
			e.tables[chunk.Archive] = arch
		}
		for _, r := range chunk.Rows {
			e.addRowLocked(arch, r)
		}
		if chunk.Last {
			e.pruneBeforeLocked(src, chunk.Cutoff)
		}
	case logOpAppendRows:
		name, rows, err := decodeLogAppendRows(p, e.tables)
		if err != nil {
			return err
		}
		t := e.tables[name]
		if t == nil {
			return fmt.Errorf("LOG archive table %q missing", name)
		}
		for _, r := range rows {
			e.addRowLocked(t, r)
		}
	}
	return nil
}

func (e *logEngine) appendFrameLocked(op uint8, payload []byte) error {
	frame, err := encodeLogFrame(op, payload)
	if err != nil {
		return err
	}
	if _, err := e.file.Write(frame); err != nil {
		return err
	}
	return e.file.Sync()
}

func (e *logEngine) CreateTable(name string, cols []Column, segmentRows int) error {
	if name == "" || len(name) > logMaxName {
		return fmt.Errorf("invalid LOG table name")
	}
	if len(cols) == 0 || len(cols) > 4096 {
		return fmt.Errorf("LOG table needs 1..4096 columns")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return fmt.Errorf("LOG engine is closed")
	}
	if _, ok := e.tables[name]; ok {
		return fmt.Errorf("LOG table %q already exists", name)
	}
	if segmentRows <= 0 {
		segmentRows = 64 * 1024
	}
	t := &logTable{Name: name, NextSeq: 1, Columns: append([]Column(nil), cols...), SegmentRows: segmentRows}
	for i := range t.Columns {
		t.Columns[i].Table = name
	}
	if err := e.appendFrameLocked(logOpCreate, encodeLogCreate(t)); err != nil {
		return err
	}
	e.tables[name] = t
	return nil
}

func (e *logEngine) Append(name string, vals []Value) (int64, int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return 0, 0, fmt.Errorf("LOG engine is closed")
	}
	t := e.tables[name]
	if t == nil {
		return 0, 0, fmt.Errorf("LOG table %q does not exist", name)
	}
	if len(vals) != len(t.Columns) {
		return 0, 0, fmt.Errorf("LOG table %q expects %d values", name, len(t.Columns))
	}
	row := logRow{Seq: int64(t.NextSeq), Timestamp: time.Now().UnixNano(), Vals: append([]Value(nil), vals...)}
	payload, err := encodeLogAppend(t, row)
	if err != nil {
		return 0, 0, err
	}
	if err := e.appendFrameLocked(logOpAppend, payload); err != nil {
		return 0, 0, err
	}
	e.addRowLocked(t, row)
	return row.Seq, row.Timestamp, nil
}

func (e *logEngine) addRowLocked(t *logTable, row logRow) {
	t.Rows = append(t.Rows, row)
	if uint64(row.Seq) >= t.NextSeq {
		t.NextSeq = uint64(row.Seq) + 1
	}
	size := t.SegmentRows
	if size <= 0 {
		size = 64 * 1024
	}
	if len(t.Segments) == 0 || t.Segments[len(t.Segments)-1].Count >= size {
		t.Segments = append(t.Segments, logSegment{StartIndex: len(t.Rows) - 1, MinSeq: row.Seq, MaxSeq: row.Seq, MinTS: row.Timestamp, MaxTS: row.Timestamp})
	}
	seg := &t.Segments[len(t.Segments)-1]
	seg.Count++
	if row.Seq < seg.MinSeq {
		seg.MinSeq = row.Seq
	}
	if row.Seq > seg.MaxSeq {
		seg.MaxSeq = row.Seq
	}
	if row.Timestamp < seg.MinTS {
		seg.MinTS = row.Timestamp
	}
	if row.Timestamp > seg.MaxTS {
		seg.MaxTS = row.Timestamp
	}
}

func (e *logEngine) Truncate(name string) (int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return 0, fmt.Errorf("LOG engine is closed")
	}
	t := e.tables[name]
	if t == nil {
		return 0, fmt.Errorf("LOG table %q does not exist", name)
	}
	n := int64(len(t.Rows))
	w := &logWriter{}
	w.str(name)
	if err := e.appendFrameLocked(logOpTruncate, w.b); err != nil {
		return 0, err
	}
	t.Rows = nil
	t.NextSeq = 1
	t.Segments = nil
	return n, nil
}

func (e *logEngine) DropTable(name string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return false, fmt.Errorf("LOG engine is closed")
	}
	if e.tables[name] == nil {
		return false, nil
	}
	w := &logWriter{}
	w.str(name)
	if err := e.appendFrameLocked(logOpDrop, w.b); err != nil {
		return false, err
	}
	delete(e.tables, name)
	return true, nil
}

func (e *logEngine) Table(name string) ([]Column, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	t := e.tables[name]
	if t == nil {
		return nil, false
	}
	return append([]Column(nil), t.Columns...), true
}

func (e *logEngine) Rows(name string) ([]logRow, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	t := e.tables[name]
	if t == nil {
		return nil, false
	}
	out := make([]logRow, len(t.Rows))
	for i, r := range t.Rows {
		out[i] = logRow{Seq: r.Seq, Timestamp: r.Timestamp, Vals: append([]Value(nil), r.Vals...)}
	}
	return out, true
}

func (e *logEngine) TableNames() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]string, 0, len(e.tables))
	for name := range e.tables {
		out = append(out, name)
	}
	return out
}

func (e *logEngine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	if e.readOnly {
		return e.file.Close()
	}
	if err := e.file.Sync(); err != nil {
		_ = e.file.Close()
		return err
	}
	return e.file.Close()
}

// Scan returns rows whose hidden timestamp is in [minTS, maxTS] (0 means
// unbounded), skipping whole segments via min/max. limit <= 0 means no limit.
func (e *logEngine) Scan(name string, minTS, maxTS int64, limit int) ([]logRow, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	t := e.tables[name]
	if t == nil {
		return nil, fmt.Errorf("LOG table %q does not exist", name)
	}
	// Defensive fallback for a table replayed without segment metadata.
	if len(t.Segments) == 0 {
		var out []logRow
		for _, r := range t.Rows {
			if minTS != 0 && r.Timestamp < minTS {
				continue
			}
			if maxTS != 0 && r.Timestamp > maxTS {
				continue
			}
			out = append(out, logRow{Seq: r.Seq, Timestamp: r.Timestamp, Vals: append([]Value(nil), r.Vals...)})
			if limit > 0 && len(out) >= limit {
				return out, nil
			}
		}
		return out, nil
	}
	var out []logRow
	for _, seg := range t.Segments {
		if minTS != 0 && seg.MaxTS < minTS {
			continue
		}
		if maxTS != 0 && seg.MinTS > maxTS {
			continue
		}
		end := seg.StartIndex + seg.Count
		if end > len(t.Rows) {
			end = len(t.Rows)
		}
		for i := seg.StartIndex; i < end; i++ {
			r := t.Rows[i]
			if minTS != 0 && r.Timestamp < minTS {
				continue
			}
			if maxTS != 0 && r.Timestamp > maxTS {
				continue
			}
			out = append(out, logRow{Seq: r.Seq, Timestamp: r.Timestamp, Vals: append([]Value(nil), r.Vals...)})
			if limit > 0 && len(out) >= limit {
				return out, nil
			}
		}
	}
	return out, nil
}

func encodeLogRotate(src *logTable, archive string, cutoff int64, rows []logRow) ([]byte, error) {
	w := &logWriter{}
	w.str(src.Name)
	w.str(archive)
	w.i64(cutoff)
	w.u32(uint32(src.SegmentRows))
	w.u32(uint32(len(rows)))
	for _, row := range rows {
		w.i64(row.Timestamp)
		w.i64(row.Seq)
		w.u32(uint32(len(row.Vals)))
		for _, v := range row.Vals {
			if v.IsNull() {
				w.u8(0)
				continue
			}
			w.u8(1)
			p, err := serializeValue(v)
			if err != nil {
				return nil, err
			}
			w.bytes(p)
		}
	}
	return w.b, nil
}

// logRotateChunk is one bounded rotate/archive-copy frame.
type logRotateChunk struct {
	Source      string
	Archive     string
	Cutoff      int64
	SegmentRows int
	Index       uint32
	Last        bool
	Rows        []logRow
}

func writeLogRotateRow(w *logWriter, row logRow) error {
	w.i64(row.Timestamp)
	w.i64(row.Seq)
	w.u32(uint32(len(row.Vals)))
	for _, v := range row.Vals {
		if v.IsNull() {
			w.u8(0)
			continue
		}
		w.u8(1)
		p, err := serializeValue(v)
		if err != nil {
			return err
		}
		w.bytes(p)
	}
	return nil
}

func encodeLogRotateChunk(source, archive string, cutoff int64, segRows int, index uint32, last bool, rows []logRow) ([]byte, error) {
	w := &logWriter{}
	w.str(source)
	w.str(archive)
	w.i64(cutoff)
	w.u32(uint32(segRows))
	w.u32(index)
	if last {
		w.u8(1)
	} else {
		w.u8(0)
	}
	w.u32(uint32(len(rows)))
	for _, row := range rows {
		if err := writeLogRotateRow(w, row); err != nil {
			return nil, err
		}
	}
	return w.b, nil
}

func decodeLogRotateChunk(p []byte, tables map[string]*logTable) (logRotateChunk, error) {
	var c logRotateChunk
	r := &logReader{b: p}
	c.Source = r.str()
	c.Archive = r.str()
	c.Cutoff = r.i64()
	c.SegmentRows = int(r.u32())
	c.Index = r.u32()
	c.Last = r.u8() != 0
	src := tables[c.Source]
	if r.err != nil || src == nil || c.Archive == "" {
		return c, fmt.Errorf("invalid LOG rotate chunk")
	}
	n := int(r.u32())
	c.Rows = make([]logRow, 0, n)
	for i := 0; i < n; i++ {
		row := logRow{Timestamp: r.i64(), Seq: r.i64()}
		cols := int(r.u32())
		if r.err != nil || cols != len(src.Columns) {
			return c, fmt.Errorf("LOG rotate column mismatch")
		}
		row.Vals = make([]Value, 0, cols)
		for j := 0; j < cols; j++ {
			if r.u8() == 0 {
				row.Vals = append(row.Vals, NullValue())
				continue
			}
			b := r.bytes()
			if r.err != nil {
				return c, r.err
			}
			v, err := deserializeValue(b, src.Columns[j].Type)
			if err != nil {
				return c, err
			}
			row.Vals = append(row.Vals, v)
		}
		c.Rows = append(c.Rows, row)
	}
	return c, r.err
}

func encodeLogAppendRows(t *logTable, rows []logRow) ([]byte, error) {
	w := &logWriter{}
	w.str(t.Name)
	w.u32(uint32(len(rows)))
	for _, row := range rows {
		if err := writeLogRotateRow(w, row); err != nil {
			return nil, err
		}
	}
	return w.b, nil
}

func decodeLogAppendRows(p []byte, tables map[string]*logTable) (string, []logRow, error) {
	r := &logReader{b: p}
	name := r.str()
	t := tables[name]
	if r.err != nil || t == nil {
		return name, nil, fmt.Errorf("invalid LOG append-rows frame")
	}
	n := int(r.u32())
	rows := make([]logRow, 0, n)
	for i := 0; i < n; i++ {
		row := logRow{Timestamp: r.i64(), Seq: r.i64()}
		cols := int(r.u32())
		if r.err != nil || cols != len(t.Columns) {
			return name, nil, fmt.Errorf("LOG append-rows column mismatch")
		}
		row.Vals = make([]Value, 0, cols)
		for j := 0; j < cols; j++ {
			if r.u8() == 0 {
				row.Vals = append(row.Vals, NullValue())
				continue
			}
			b := r.bytes()
			if r.err != nil {
				return name, nil, r.err
			}
			v, err := deserializeValue(b, t.Columns[j].Type)
			if err != nil {
				return name, nil, err
			}
			row.Vals = append(row.Vals, v)
		}
		rows = append(rows, row)
	}
	return name, rows, r.err
}

func decodeLogRotate(p []byte, tables map[string]*logTable) (string, *logTable, int64, []logRow, error) {
	r := &logReader{b: p}
	source := r.str()
	archiveName := r.str()
	cutoff := r.i64()
	segRows := int(r.u32())
	src := tables[source]
	if r.err != nil || src == nil || archiveName == "" {
		return "", nil, 0, nil, fmt.Errorf("invalid LOG rotate frame")
	}
	n := int(r.u32())
	rows := make([]logRow, 0, n)
	for i := 0; i < n; i++ {
		row := logRow{Timestamp: r.i64(), Seq: r.i64()}
		cols := int(r.u32())
		if r.err != nil || cols != len(src.Columns) {
			return "", nil, 0, nil, fmt.Errorf("LOG rotate column mismatch")
		}
		row.Vals = make([]Value, 0, cols)
		for j := 0; j < cols; j++ {
			if r.u8() == 0 {
				row.Vals = append(row.Vals, NullValue())
				continue
			}
			b := r.bytes()
			if r.err != nil {
				return "", nil, 0, nil, r.err
			}
			v, err := deserializeValue(b, src.Columns[j].Type)
			if err != nil {
				return "", nil, 0, nil, err
			}
			row.Vals = append(row.Vals, v)
		}
		rows = append(rows, row)
	}
	arch := &logTable{Name: archiveName, Parent: source, Columns: append([]Column(nil), src.Columns...), NextSeq: 1, SegmentRows: segRows}
	return source, arch, cutoff, rows, r.err
}

func (e *logEngine) rebuildSegments(t *logTable) {
	rows := t.Rows
	t.Rows = nil
	t.Segments = nil
	t.NextSeq = 1
	for _, r := range rows {
		e.addRowLocked(t, r)
	}
}

// Archives returns archive tables for a source, ordered by name (date suffix).
func (e *logEngine) Archives(source string) []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []string
	for name, t := range e.tables {
		if t.Parent == source {
			out = append(out, name)
		}
	}
	sortStrings(out)
	return out
}

// Rotate moves rows older than cutoff into a date-suffixed archive table. The
// copy is split into bounded frames (row/byte budget) so a large rotate never
// builds one oversized frame; resuming after a crash skips rows already present
// in the archive and finishes with the last chunk's source prune.
func (e *logEngine) Rotate(name string, cutoff int64) (string, int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return "", 0, fmt.Errorf("LOG engine is closed")
	}
	src := e.tables[name]
	if src == nil {
		return "", 0, fmt.Errorf("LOG table %q does not exist", name)
	}
	suffix := time.Unix(0, cutoff).In(time.Local).Format("20060102")
	archive := name + "_" + suffix
	var arch *logTable
	if t := e.tables[archive]; t != nil {
		if t.Parent != name {
			return "", 0, fmt.Errorf("LOG archive %q already exists", archive)
		}
		arch = t
	}
	var moved []logRow
	for _, r := range src.Rows {
		if r.Timestamp < cutoff {
			moved = append(moved, r)
		}
	}
	if len(moved) == 0 {
		if arch != nil {
			e.pruneBeforeLocked(src, cutoff)
			return archive, 0, nil
		}
		return "", 0, fmt.Errorf("nothing to rotate before cutoff")
	}
	have := make(map[int64]struct{}, len(moved))
	if arch != nil {
		for _, r := range arch.Rows {
			have[r.Seq] = struct{}{}
		}
	}
	var remaining []logRow
	for _, r := range moved {
		if _, ok := have[r.Seq]; !ok {
			remaining = append(remaining, r)
		}
	}
	chunks := rotateRowChunks(remaining)
	if len(chunks) == 0 {
		// Everything was copied before the crash; only the prune is missing.
		chunks = [][]logRow{{}}
	}
	for i, chunk := range chunks {
		last := i == len(chunks)-1
		payload, err := encodeLogRotateChunk(src.Name, archive, cutoff, src.SegmentRows, uint32(i), last, chunk)
		if err != nil {
			return "", 0, err
		}
		if err := e.appendFrameLocked(logOpRotateChunk, payload); err != nil {
			return "", 0, err
		}
		if arch == nil {
			arch = &logTable{Name: archive, Parent: name, Columns: append([]Column(nil), src.Columns...), NextSeq: 1, SegmentRows: src.SegmentRows}
			e.tables[archive] = arch
		}
		for _, r := range chunk {
			e.addRowLocked(arch, r)
		}
	}
	e.pruneBeforeLocked(src, cutoff)
	return archive, int64(len(moved)), nil
}

// AppendRows copies already-timestamped rows into an archive table in bounded
// frames. Cross-space rotation uses it so a large archive does not append one
// frame per row.
func (e *logEngine) AppendRows(name string, rows []logRow) error {
	if len(rows) == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return fmt.Errorf("LOG engine is closed")
	}
	t := e.tables[name]
	if t == nil {
		return fmt.Errorf("LOG table %q does not exist", name)
	}
	for _, r := range rows {
		if len(r.Vals) != len(t.Columns) {
			return fmt.Errorf("LOG table %q expects %d values", name, len(t.Columns))
		}
	}
	for _, chunk := range rotateRowChunks(rows) {
		payload, err := encodeLogAppendRows(t, chunk)
		if err != nil {
			return err
		}
		if err := e.appendFrameLocked(logOpAppendRows, payload); err != nil {
			return err
		}
		for _, r := range chunk {
			e.addRowLocked(t, r)
		}
	}
	return nil
}

func (e *logEngine) pruneBeforeLocked(t *logTable, cutoff int64) {
	var kept []logRow
	for _, r := range t.Rows {
		if r.Timestamp < cutoff {
			continue
		}
		kept = append(kept, r)
	}
	t.Rows = kept
	e.rebuildSegments(t)
}

// rotateRowChunks splits rows so each encoded frame stays under the rotate
// budget (row count and approximate bytes).
func rotateRowChunks(rows []logRow) [][]logRow {
	if len(rows) == 0 {
		return nil
	}
	var chunks [][]logRow
	start := 0
	bytes := 0
	for i, r := range rows {
		size := 32
		for _, v := range r.Vals {
			size += 9 + len(v.String())
		}
		if i > start && (i-start >= logRotateChunkRows || bytes+size > logRotateChunkBytes) {
			chunks = append(chunks, rows[start:i])
			start = i
			bytes = 0
		}
		bytes += size
	}
	chunks = append(chunks, rows[start:])
	return chunks
}

// TruncateChain removes a source table and its archives, then recreates the
// source as an empty table with the same schema.
func (e *logEngine) TruncateChain(name string) (int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	src := e.tables[name]
	if src == nil {
		return 0, fmt.Errorf("LOG table %q does not exist", name)
	}
	var archives []string
	for n, t := range e.tables {
		if t.Parent == name {
			archives = append(archives, n)
		}
	}
	for _, n := range archives {
		w := &logWriter{}
		w.str(n)
		if err := e.appendFrameLocked(logOpDrop, w.b); err != nil {
			return 0, err
		}
		delete(e.tables, n)
	}
	n := int64(len(src.Rows))
	w := &logWriter{}
	w.str(name)
	if err := e.appendFrameLocked(logOpTruncate, w.b); err != nil {
		return 0, err
	}
	src.Rows = nil
	src.Segments = nil
	src.NextSeq = 1
	return n, nil
}

// ChainRows returns archive rows (oldest first) followed by the active table.
func (e *logEngine) ChainRows(name string) ([]logRow, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	src := e.tables[name]
	if src == nil {
		return nil, false
	}
	var archives []string
	for n, t := range e.tables {
		if t.Parent == name {
			archives = append(archives, n)
		}
	}
	sortStrings(archives)
	var out []logRow
	for _, n := range archives {
		for _, r := range e.tables[n].Rows {
			out = append(out, logRow{Seq: r.Seq, Timestamp: r.Timestamp, Vals: append([]Value(nil), r.Vals...)})
		}
	}
	for _, r := range src.Rows {
		out = append(out, logRow{Seq: r.Seq, Timestamp: r.Timestamp, Vals: append([]Value(nil), r.Vals...)})
	}
	return out, true
}

// DropTableChain drops a source table and all archives.
func (e *logEngine) DropTableChain(name string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	src := e.tables[name]
	if src == nil {
		return false, nil
	}
	var archives []string
	for n, t := range e.tables {
		if t.Parent == name {
			archives = append(archives, n)
		}
	}
	for _, n := range archives {
		w := &logWriter{}
		w.str(n)
		if err := e.appendFrameLocked(logOpDrop, w.b); err != nil {
			return false, err
		}
		delete(e.tables, n)
	}
	w := &logWriter{}
	w.str(name)
	if err := e.appendFrameLocked(logOpDrop, w.b); err != nil {
		return false, err
	}
	delete(e.tables, name)
	return true, nil
}

// RemoveBefore drops rows older than cutoff without creating an archive. It is
// used by cross-space rotation after the archive copy is durable.
func (e *logEngine) RemoveBefore(name string, cutoff int64) (int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.tables[name]
	if t == nil {
		return 0, fmt.Errorf("LOG table %q does not exist", name)
	}
	w := &logWriter{}
	w.str(name)
	w.i64(cutoff)
	if err := e.appendFrameLocked(logOpPrune, w.b); err != nil {
		return 0, err
	}
	var kept []logRow
	var moved int64
	for _, row := range t.Rows {
		if row.Timestamp < cutoff {
			moved++
			continue
		}
		kept = append(kept, row)
	}
	t.Rows = kept
	e.rebuildSegments(t)
	return moved, nil
}
