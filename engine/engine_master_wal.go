// SPDX-License-Identifier: MIT

package engine

// Master WAL: a small append-only M*.wal that stores complete MST1 snapshots.
// saveMaster appends the new snapshot first, writes master.ms atomically, then
// removes the WAL. A crash before/after the checkpoint replays the last valid
// snapshot.

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
)

const masterWALMagic = "MWAL1"

func masterWALPath(dir string) string {
	return filepath.Join(dir, "wal", "M00000001.wal")
}

func masterWALRecord(raw []byte) []byte {
	b := make([]byte, 8+len(raw))
	binary.LittleEndian.PutUint32(b[0:4], uint32(len(raw)))
	binary.LittleEndian.PutUint32(b[4:8], calculateChecksum(raw))
	copy(b[8:], raw)
	return b
}

func appendMasterWAL(dir string, raw []byte) error {
	path := masterWALPath(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() == 0 {
		if _, err := f.Write([]byte(masterWALMagic)); err != nil {
			return err
		}
	}
	if _, err := f.Write(masterWALRecord(raw)); err != nil {
		return err
	}
	return f.Sync()
}

func readMasterWAL(dir string) ([]byte, error) {
	path := masterWALPath(dir)
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(b) < len(masterWALMagic) || string(b[:len(masterWALMagic)]) != masterWALMagic {
		return nil, fmt.Errorf("master WAL: invalid magic")
	}
	off := len(masterWALMagic)
	var last []byte
	for {
		if len(b)-off < 8 {
			break
		}
		n := int(binary.LittleEndian.Uint32(b[off : off+4]))
		crc := binary.LittleEndian.Uint32(b[off+4 : off+8])
		if n <= 0 || off+8+n > len(b) {
			if off+8 >= len(b) {
				break
			}
			return nil, fmt.Errorf("master WAL: truncated record")
		}
		raw := b[off+8 : off+8+n]
		if calculateChecksum(raw) != crc {
			return nil, fmt.Errorf("master WAL: record checksum mismatch")
		}
		last = raw
		off += 8 + n
	}
	if off != len(b) && len(b)-off < 8 {
		// A partial trailing record from a crash is ignored.
	}
	return last, nil
}

func removeMasterWAL(dir string) error {
	err := os.Remove(masterWALPath(dir))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
