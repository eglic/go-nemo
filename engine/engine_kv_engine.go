// SPDX-License-Identifier: MIT

package engine

// KV engine: a standalone append-only kv.nm (buntdb-style AOF) with an
// in-memory map index. The file format is frozen at version 1 in
// docs/kv-engine.md; no page store/WAL is involved.

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	kvMagic     = "KVD1"
	kvVersion   = uint16(1)
	kvHeaderLen = 32
	kvFrameLen  = 24
	kvMaxKeyLen = 1024
	kvMaxValLen = 16 << 20

	kvOpSet = uint8(1)
	kvOpDel = uint8(2)
)

type kvEntry struct {
	value    []byte
	expireAt int64
}

// KVEntry is one KV key snapshot.
type KVEntry struct {
	Key      string
	Value    []byte
	ExpireAt int64
}

// KVStats is the KV engine management view.
type KVStats struct {
	Keys    int
	Bytes   int64
	Expired int
}

type kvEngine struct {
	path     string
	file     *os.File
	mu       sync.RWMutex
	entries  map[string]kvEntry
	readOnly bool
	closed   bool
}

func kvEnginePath(dir string) string { return filepath.Join(dir, "kv.nm") }

func encodeKVHeader(createdAt int64) []byte {
	b := make([]byte, kvHeaderLen)
	copy(b[0:4], kvMagic)
	binary.LittleEndian.PutUint16(b[4:6], kvVersion)
	binary.LittleEndian.PutUint64(b[8:16], uint64(createdAt))
	binary.LittleEndian.PutUint32(b[24:28], calculateChecksum(b[:24]))
	return b
}

func decodeKVHeader(b []byte) error {
	if len(b) < kvHeaderLen || string(b[:4]) != kvMagic {
		return fmt.Errorf("invalid KV header magic")
	}
	if v := binary.LittleEndian.Uint16(b[4:6]); v != kvVersion {
		return fmt.Errorf("unsupported KV format version %d", v)
	}
	want := binary.LittleEndian.Uint32(b[24:28])
	got := calculateChecksum(b[:24])
	if want != got {
		return fmt.Errorf("KV header checksum mismatch")
	}
	return nil
}

// encodeKVFrame builds one set/del frame (header + key + value).
func encodeKVFrame(op uint8, key string, value []byte, expireAt int64) ([]byte, error) {
	if len(key) == 0 || len(key) > kvMaxKeyLen {
		return nil, fmt.Errorf("KV key length must be 1..%d (got %d)", kvMaxKeyLen, len(key))
	}
	if len(value) > kvMaxValLen {
		return nil, fmt.Errorf("KV value too large: %d bytes (max %d)", len(value), kvMaxValLen)
	}
	size := kvFrameLen + len(key) + len(value)
	frame := make([]byte, size)
	frame[0] = op
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(key)))
	binary.LittleEndian.PutUint32(frame[8:12], uint32(len(value)))
	binary.LittleEndian.PutUint64(frame[12:20], uint64(expireAt))
	copy(frame[kvFrameLen:], key)
	copy(frame[kvFrameLen+len(key):], value)
	crc := calculateChecksum(append(append([]byte(nil), frame[:20]...), frame[kvFrameLen:]...))
	binary.LittleEndian.PutUint32(frame[20:24], crc)
	return frame, nil
}

func decodeKVFrame(frame []byte) (op uint8, key string, value []byte, expireAt int64, consumed int, err error) {
	if len(frame) < kvFrameLen {
		return 0, "", nil, 0, 0, io.ErrUnexpectedEOF
	}
	op = frame[0]
	keyLen := int(binary.LittleEndian.Uint32(frame[4:8]))
	valLen := int(binary.LittleEndian.Uint32(frame[8:12]))
	expireAt = int64(binary.LittleEndian.Uint64(frame[12:20]))
	if op != kvOpSet && op != kvOpDel {
		return 0, "", nil, 0, 0, fmt.Errorf("unknown KV frame op %d", op)
	}
	if keyLen <= 0 || keyLen > kvMaxKeyLen || valLen < 0 || valLen > kvMaxValLen {
		return 0, "", nil, 0, 0, fmt.Errorf("invalid KV frame lengths")
	}
	total := kvFrameLen + keyLen + valLen
	if len(frame) < total {
		return 0, "", nil, 0, 0, io.ErrUnexpectedEOF
	}
	want := binary.LittleEndian.Uint32(frame[20:24])
	got := calculateChecksum(append(append([]byte(nil), frame[:20]...), frame[kvFrameLen:total]...))
	if want != got {
		return 0, "", nil, 0, 0, fmt.Errorf("KV frame checksum mismatch")
	}
	key = string(frame[kvFrameLen : kvFrameLen+keyLen])
	if op == kvOpDel {
		if valLen != 0 {
			return 0, "", nil, 0, 0, fmt.Errorf("KV delete frame has value")
		}
		return op, key, nil, expireAt, total, nil
	}
	value = append([]byte(nil), frame[kvFrameLen+keyLen:total]...)
	return op, key, value, expireAt, total, nil
}

// openKVEngine opens or creates kv.nm and replays its AOF.
func openKVEngine(dir string) (*kvEngine, error) {
	return openKVEngineMode(dir, false)
}

func openKVEngineReadOnly(dir string) (*kvEngine, error) {
	return openKVEngineMode(dir, true)
}

func openKVEngineMode(dir string, readOnly bool) (*kvEngine, error) {
	path := kvEnginePath(dir)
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
	kv := &kvEngine{path: path, file: f, entries: make(map[string]kvEntry), readOnly: readOnly}
	if fresh {
		if readOnly {
			_ = f.Close()
			return nil, os.ErrNotExist
		}
		if _, err := f.Write(encodeKVHeader(time.Now().UnixNano())); err != nil {
			_ = f.Close()
			return nil, err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return nil, err
		}
		return kv, nil
	}
	if err := kv.replay(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return kv, nil
}

// replay validates the header and every complete frame, truncating an
// incomplete/corrupt *tail* frame. A fully-present bad frame is corruption.
func (k *kvEngine) replay() error {
	st, err := k.file.Stat()
	if err != nil {
		return err
	}
	size := st.Size()
	if size < kvHeaderLen {
		return fmt.Errorf("KV file is truncated (header)")
	}
	header := make([]byte, kvHeaderLen)
	if _, err := k.file.ReadAt(header, 0); err != nil {
		return err
	}
	if err := decodeKVHeader(header); err != nil {
		return err
	}
	off := int64(kvHeaderLen)
	hdr := make([]byte, kvFrameLen)
	for off < size {
		if size-off < kvFrameLen {
			if k.readOnly {
				return fmt.Errorf("KV file has a partial tail frame")
			}
			if err := k.file.Truncate(off); err != nil {
				return err
			}
			break
		}
		if _, err := k.file.ReadAt(hdr, off); err != nil {
			return err
		}
		keyLen := int(binary.LittleEndian.Uint32(hdr[4:8]))
		valLen := int(binary.LittleEndian.Uint32(hdr[8:12]))
		total := int64(kvFrameLen + keyLen + valLen)
		if keyLen <= 0 || keyLen > kvMaxKeyLen || valLen < 0 || valLen > kvMaxValLen {
			return fmt.Errorf("KV file corruption at offset %d: invalid frame lengths", off)
		}
		if off+total > size {
			if k.readOnly {
				return fmt.Errorf("KV file has a partial tail frame")
			}
			if err := k.file.Truncate(off); err != nil {
				return err
			}
			break
		}
		buf := make([]byte, total)
		if _, err := k.file.ReadAt(buf, off); err != nil {
			return err
		}
		op, key, value, expireAt, _, err := decodeKVFrame(buf)
		if err != nil {
			// A complete frame with a bad CRC/op is real corruption; a short
			// tail was handled above.
			return fmt.Errorf("KV file corruption at offset %d: %w", off, err)
		}
		if expireAt == 0 || expireAt > time.Now().UnixNano() {
			switch op {
			case kvOpSet:
				k.entries[key] = kvEntry{value: value, expireAt: expireAt}
			case kvOpDel:
				delete(k.entries, key)
			}
		} else {
			delete(k.entries, key)
		}
		off += total
	}
	return nil
}

func (k *kvEngine) appendAndSync(frame []byte) error {
	if k.readOnly {
		return fmt.Errorf("KV engine is read-only")
	}
	if _, err := k.file.Write(frame); err != nil {
		return err
	}
	return k.file.Sync()
}

func (k *kvEngine) Set(key string, value []byte, ttlSeconds int64) error {
	if key == "" || len(key) > kvMaxKeyLen {
		return fmt.Errorf("KV key length must be 1..%d", kvMaxKeyLen)
	}
	expireAt := int64(0)
	if ttlSeconds > 0 {
		expireAt = time.Now().Add(time.Duration(ttlSeconds) * time.Second).UnixNano()
	} else if ttlSeconds < 0 {
		return fmt.Errorf("KV ttl must be >= 0")
	}
	frame, err := encodeKVFrame(kvOpSet, key, value, expireAt)
	if err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return fmt.Errorf("KV engine is closed")
	}
	if err := k.appendAndSync(frame); err != nil {
		return err
	}
	k.entries[key] = kvEntry{value: append([]byte(nil), value...), expireAt: expireAt}
	return nil
}

func (k *kvEngine) getLocked(key string) (kvEntry, bool) {
	e, ok := k.entries[key]
	if !ok {
		return kvEntry{}, false
	}
	if e.expireAt != 0 && e.expireAt <= time.Now().UnixNano() {
		delete(k.entries, key)
		return kvEntry{}, false
	}
	return e, true
}

func (k *kvEngine) Get(key string) (KVEntry, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	e, ok := k.getLocked(key)
	if !ok {
		return KVEntry{}, false
	}
	return KVEntry{Key: key, Value: append([]byte(nil), e.value...), ExpireAt: e.expireAt}, true
}

func (k *kvEngine) Delete(key string) (bool, error) {
	frame, err := encodeKVFrame(kvOpDel, key, nil, 0)
	if err != nil {
		return false, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return false, fmt.Errorf("KV engine is closed")
	}
	if _, ok := k.getLocked(key); !ok {
		return false, nil
	}
	if err := k.appendAndSync(frame); err != nil {
		return false, err
	}
	delete(k.entries, key)
	return true, nil
}

func (k *kvEngine) Exists(key string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	_, ok := k.getLocked(key)
	return ok
}

// TTL returns remaining seconds, -1 for no expiry, and false when absent.
func (k *kvEngine) TTL(key string) (int64, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	e, ok := k.getLocked(key)
	if !ok {
		return 0, false
	}
	if e.expireAt == 0 {
		return -1, true
	}
	remain := (e.expireAt - time.Now().UnixNano()) / int64(time.Second)
	if remain < 0 {
		remain = 0
	}
	return remain, true
}

func (k *kvEngine) Scan(prefix string, limit int) ([]KVEntry, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	keys := make([]string, 0, len(k.entries))
	for key := range k.entries {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	out := make([]KVEntry, 0, len(keys))
	for _, key := range keys {
		e, ok := k.getLocked(key)
		if !ok {
			continue
		}
		out = append(out, KVEntry{Key: key, Value: append([]byte(nil), e.value...), ExpireAt: e.expireAt})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (k *kvEngine) Stats() (KVStats, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	st, err := k.file.Stat()
	if err != nil {
		return KVStats{}, err
	}
	now := time.Now().UnixNano()
	expired := 0
	for key, e := range k.entries {
		if e.expireAt != 0 && e.expireAt <= now {
			expired++
			delete(k.entries, key)
		}
	}
	return KVStats{Keys: len(k.entries), Bytes: st.Size(), Expired: expired}, nil
}

// Compact rewrites live entries to a fresh AOF and atomically replaces kv.nm.
func (k *kvEngine) Compact() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.readOnly {
		return fmt.Errorf("KV engine is read-only")
	}
	if k.closed {
		return fmt.Errorf("KV engine is closed")
	}
	tmp := k.path + ".compact"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	cleanup := func() { _ = f.Close(); _ = os.Remove(tmp) }
	if _, err := f.Write(encodeKVHeader(time.Now().UnixNano())); err != nil {
		cleanup()
		return err
	}
	now := time.Now().UnixNano()
	keys := make([]string, 0, len(k.entries))
	for key, e := range k.entries {
		if e.expireAt != 0 && e.expireAt <= now {
			delete(k.entries, key)
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		e := k.entries[key]
		frame, err := encodeKVFrame(kvOpSet, key, e.value, e.expireAt)
		if err != nil {
			cleanup()
			return err
		}
		if _, err := f.Write(frame); err != nil {
			cleanup()
			return err
		}
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := k.file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, k.path); err != nil {
		_ = os.Remove(tmp)
		// Try to reopen the old file so the engine remains usable.
		if f2, e2 := os.OpenFile(k.path, os.O_RDWR, 0o644); e2 == nil {
			k.file = f2
		}
		return err
	}
	f, err = os.OpenFile(k.path, os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	k.file = f
	return nil
}

func (k *kvEngine) Close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return nil
	}
	k.closed = true
	if k.readOnly {
		return k.file.Close()
	}
	if err := k.file.Sync(); err != nil {
		_ = k.file.Close()
		return err
	}
	return k.file.Close()
}
