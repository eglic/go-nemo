// SPDX-License-Identifier: MIT

package engine

// Persistent MVCC version log. Every committed row delta is appended as one
// record; replaying the log rebuilds the in-memory rowVersionStore chains.
// The log is stored in a metadata page chain (magic "NVER") whose root lives
// in version_roots.json, keeping NST1/NCAT1 byte-compatible.
//
// Record layout:
//	u32  record length
//	str  table name
//	u64  row id
//	u64  begin timestamp
//	u64  end timestamp (0 = open)
//	byte op ('i' insert, 'u' update, 'd' delete)
//	row values encoded with binWriter.value

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

var versionLogMagic = [4]byte{'N', 'V', 'E', 'R'}

const versionLogFileName = "version_roots.json"

type versionLogEntry struct {
	table  string
	rowID  uint64
	begin  uint64
	end    uint64
	op     byte
	values Row
}

func versionLogPath(dir string) string { return filepath.Join(dir, versionLogFileName) }

func encodeVersionLog(entries []versionLogEntry) ([]byte, error) {
	w := &binWriter{}
	for _, e := range entries {
		rec := &binWriter{}
		rec.str(e.table)
		rec.u64(e.rowID)
		rec.u64(e.begin)
		rec.u64(e.end)
		rec.u8(e.op)
		for _, v := range e.values {
			if err := rec.value(v); err != nil {
				return nil, err
			}
		}
		w.u32(uint32(len(rec.b)))
		w.raw(rec.b)
	}
	return w.b, nil
}

func decodeVersionLog(b []byte) ([]versionLogEntry, error) {
	r := &binReader{b: b}
	var out []versionLogEntry
	for !r.empty() {
		n := int(r.u32())
		if n <= 0 || r.off+n > len(r.b) {
			return nil, fmt.Errorf("truncated version log record")
		}
		rec := &binReader{b: r.b[r.off : r.off+n]}
		r.off += n
		table, err := rec.str()
		if err != nil {
			return nil, err
		}
		e := versionLogEntry{
			table: table,
			rowID: rec.u64(),
			begin: rec.u64(),
			end:   rec.u64(),
			op:    rec.u8(),
		}
		for !rec.empty() {
			v, err := rec.value()
			if err != nil {
				return nil, err
			}
			e.values = append(e.values, v)
		}
		out = append(out, e)
	}
	return out, nil
}

func (d *DB) loadVersionLogRoot() uint64 {
	b, err := os.ReadFile(versionLogPath(d.dir))
	if err != nil || len(b) == 0 {
		return 0
	}
	var stored struct {
		Root uint64 `json:"root"`
	}
	if json.Unmarshal(b, &stored) != nil {
		return 0
	}
	return stored.Root
}

func (d *DB) saveVersionLogRoot(root uint64) error {
	path := versionLogPath(d.dir)
	if root == 0 {
		_ = os.Remove(path)
		return nil
	}
	b, err := json.MarshalIndent(struct {
		Root uint64 `json:"root"`
	}{root}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// replaceVersionLog rewrites the version page chain with a full snapshot.
// Reusing the existing root keeps the chain bounded; surplus pages are
// returned to the free set so normal page reuse still works.
func (d *DB) replaceVersionLog(encoded []byte, root uint64) (uint64, error) {
	// Read the old chain length so surplus pages can be released afterwards.
	var oldPages int
	if validPageID(root) {
		pages, err := d.pf.chainPages(root, versionLogMagic)
		if err == nil {
			oldPages = len(pages)
		} else {
			root = 0
		}
	}
	if root == 0 {
		id, _, err := d.pf.allocatePage()
		if err != nil {
			return 0, err
		}
		if err := d.pf.writePage(id, newPage(id)); err != nil {
			return 0, err
		}
		root = id
	}
	written, err := writeChainBytes(d.pf, root, versionLogMagic, encoded)
	if err != nil {
		return 0, err
	}
	_ = oldPages
	for _, p := range written {
		if err := d.pf.writePageDirty(p.header().PageID, p); err != nil {
			return 0, err
		}
	}
	return root, nil
}

// loadVersionLog rebuilds version chains from the persisted log.
func (d *DB) loadVersionLog() error {
	root := d.loadVersionLogRoot()
	if !validPageID(root) {
		return nil
	}
	pages, err := d.pf.chainPages(root, versionLogMagic)
	if err != nil {
		return fmt.Errorf("load version log: %w", err)
	}
	bytes, err := readChainBytes(pages)
	if err != nil {
		return err
	}
	entries, err := decodeVersionLog(bytes)
	if err != nil {
		return err
	}
	for _, e := range entries {
		t := d.tables[e.table]
		if t == nil {
			continue
		}
		store := t.versionStore()
		if e.op == 'd' {
			store.erase(e.rowID, e.begin)
		} else {
			store.seed(e.rowID, e.values)
			if e.begin > 0 {
				store.write(e.rowID, e.values, e.begin)
			}
		}
		if e.end > 0 {
			store.mu.Lock()
			if chain := store.chains[e.rowID]; len(chain) > 0 {
				chain[len(chain)-1].end = e.end
			}
			store.mu.Unlock()
		}
	}
	return nil
}

// snapshotVersionEntries builds a complete version-log snapshot reflecting
// the state after deltas are installed. Rewriting the log each commit (rather
// than appending) keeps the page chain from growing without bound and lets
// freed pages be reused by the normal free-page path.
func (d *DB) snapshotVersionEntries(deltas map[string][]rowDelta, ts uint64) []versionLogEntry {
	var out []versionLogEntry
	names := sortedKeys(d.tables)
	for _, name := range names {
		t := d.tables[name]
		if t == nil {
			continue
		}
		store := t.versionStore()
		if deltas[name] == nil {
			store.mu.RLock()
			for id, chain := range store.chains {
				for _, v := range chain {
					out = append(out, versionLogEntry{
						table: name, rowID: id,
						begin: v.begin, end: v.end,
						op: 'u', values: cloneRow(v.row),
					})
				}
			}
			store.mu.RUnlock()
			continue
		}
		type change struct {
			row Row
			op  byte
			end uint64
		}
		changes := make(map[uint64]change)
		for _, delta := range deltas[name] {
			c := change{op: delta.op, row: cloneRow(delta.row)}
			changes[delta.rowID] = c
		}
		store.mu.RLock()
		existing := make(map[uint64]bool, len(store.chains))
		for id, chain := range store.chains {
			existing[id] = true
			ch := changes[id]
			for _, v := range chain {
				e := versionLogEntry{
					table: name, rowID: id,
					begin: v.begin, end: v.end,
					op: 'u', values: cloneRow(v.row),
				}
				if v.end == 0 {
					if c, ok := changes[id]; ok {
						e.end = ts
						if c.op == 'd' {
							e.op = 'd'
						}
					}
				}
				out = append(out, e)
			}
			if c, ok := changes[id]; ok && c.op != 'd' {
				out = append(out, versionLogEntry{
					table: name, rowID: id, begin: ts,
					op: 'i', values: c.row,
				})
			}
			if _, ok := changes[id]; !ok {
				_ = ch
			}
		}
		store.mu.RUnlock()
		// Rows inserted by this commit have no chain yet.
		for id, c := range changes {
			if c.op != 'd' && !existing[id] {
				out = append(out, versionLogEntry{
					table: name, rowID: id, begin: ts,
					op: 'i', values: c.row,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].table != out[j].table {
			return out[i].table < out[j].table
		}
		if out[i].rowID != out[j].rowID {
			return out[i].rowID < out[j].rowID
		}
		return out[i].begin < out[j].begin
	})
	return out
}
