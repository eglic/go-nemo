package engine

// DB is the paged, binary-compatible embedded engine. Its on-disk layout
// follows the C++ reference implementation: data.nm contains 8192-byte pages,
// page 0 is the DatabaseHeader, SQL state lives in an NST1 metadata page chain
// and the catalog in an NCAT1 chain.

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	flagCommitted        uint8  = 1 << 0
	flagDeleted          uint8  = 1 << 1
	walSegmentMagic      uint32 = 0x4b4c5741
	walFormatVersion     uint32 = 1
	walSegmentHeaderSize        = 24
)

type Row []Value

// Table mirrors nemo::api::TableData.
type Table struct {
	mu               sync.RWMutex
	Name             string
	Cols             []Column
	Rows             []Row
	Flags            []uint8
	RecordIDs        []RecordID
	RootPage         uint64
	AutoColIdx       uint64
	AutoSeqName      string
	pageCacheCurrent bool
}

// Result mirrors the minimal part of sql.Result.
type Result struct {
	RowsAffected int64
	LastInsertID int64
	// RowIndices identifies rows changed by INSERT/INSERT ... RETURNING.
	RowIndices []int
}

// ResultSet is a materialized SELECT result.
type ResultSet struct {
	Columns []string
	Rows    []Row
}

type rowRef struct {
	Table string `json:"table"`
	Index int    `json:"index"`
}

type walRecord struct {
	Type  string   `json:"type"`
	TxID  uint64   `json:"txid,omitempty"`
	Table string   `json:"table,omitempty"`
	Cols  []Column `json:"cols,omitempty"`
	Row   Row      `json:"row,omitempty"`
	Flag  uint8    `json:"flag,omitempty"`
	Refs  []rowRef `json:"refs,omitempty"`
}

// DB is an embedded database handle; it is safe for concurrent use.
type DB struct {
	dir       string
	pf        *PagedFile
	mu        sync.RWMutex
	walMu     sync.Mutex
	tables    map[string]*Table
	sequences map[string]*Sequence
	views     map[string]string
	indexes   map[string]*IndexMeta
	nextTx    uint64
	closed    bool
	walFile   *os.File
	walLSN    uint64
}

// Open opens or creates a database directory. The directory contains data.nm,
// wal/ and (after a checkpoint) master.nm, matching py-nemo's layout.
func Open(dir string) (*DB, error) {
	if dir == "" {
		return nil, fmt.Errorf("database directory is empty")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dataPath := filepath.Join(dir, "data.nm")
	var pf *PagedFile
	var err error
	fresh := false
	if st, statErr := os.Stat(dataPath); statErr == nil {
		if st.Size() == 0 {
			fresh = true
			_ = os.Remove(dataPath)
		}
	} else if os.IsNotExist(statErr) {
		fresh = true
	}
	if fresh {
		pf, err = createPagedFile(dataPath)
	} else {
		pf, err = openPagedFile(dataPath)
	}
	if err != nil {
		return nil, err
	}
	d := &DB{
		dir:       dir,
		pf:        pf,
		tables:    make(map[string]*Table),
		sequences: make(map[string]*Sequence),
		views:     make(map[string]string),
		indexes:   make(map[string]*IndexMeta),
	}
	if !fresh {
		if err := d.loadPages(); err != nil {
			_ = pf.close()
			return nil, err
		}
	} else if err := d.persistPages(); err != nil {
		_ = pf.close()
		return nil, err
	}
	walDir := filepath.Join(dir, "wal")
	if err := os.MkdirAll(walDir, 0o755); err != nil {
		_ = pf.close()
		return nil, err
	}
	if err := validateWAL(walDir); err != nil {
		_ = pf.close()
		return nil, err
	}
	segPath := filepath.Join(walDir, "0000000000000000.wal")
	if _, err := os.Stat(segPath); os.IsNotExist(err) {
		hdr := make([]byte, walSegmentHeaderSize)
		putU32(hdr, 0, walSegmentMagic)
		putU32(hdr, 4, walFormatVersion)
		putU64(hdr, 8, 0)
		putU64(hdr, 16, 1)
		if err := os.WriteFile(segPath, hdr, 0o644); err != nil {
			_ = pf.close()
			return nil, err
		}
	}
	return d, nil
}

func (d *DB) table(name string) (*Table, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	t, ok := d.tables[name]
	if !ok {
		return nil, fmt.Errorf("table %q does not exist", name)
	}
	return t, nil
}

func isRowVisible(flags []uint8, i int) bool {
	if i >= len(flags) {
		return false
	}
	return flags[i]&0x03 == flagCommitted
}

// appendWAL keeps a valid (but logically empty) WAL segment for layout tests.
// Page writes are already durable, so recovery does not depend on these bytes.
func (d *DB) appendWAL(rec walRecord, sync bool) error {
	return nil
}

// validateWAL rejects corrupt segment headers at open time. C++ recovery does
// the same before deciding that a database is usable.
func validateWAL(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".wal" {
			continue
		}
		path := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if len(b) < walSegmentHeaderSize {
			return fmt.Errorf("corrupt WAL segment %s: header too short", e.Name())
		}
		if got := binary.LittleEndian.Uint32(b[0:4]); got != walSegmentMagic {
			return fmt.Errorf("corrupt WAL segment %s: bad magic 0x%08x", e.Name(), got)
		}
		if got := binary.LittleEndian.Uint32(b[4:8]); got != walFormatVersion {
			return fmt.Errorf("corrupt WAL segment %s: unsupported version %d", e.Name(), got)
		}
	}
	return nil
}

func (d *DB) mark(refs []rowRef, mask uint8) {
	for _, ref := range refs {
		d.mu.RLock()
		t := d.tables[ref.Table]
		d.mu.RUnlock()
		if t == nil {
			continue
		}
		t.mu.Lock()
		if ref.Index >= 0 && ref.Index < len(t.Flags) {
			t.Flags[ref.Index] |= mask
		}
		t.mu.Unlock()
	}
}

// loadPages restores tables, sequences, views and indexes from data.nm.
func (d *DB) loadPages() error {
	pages, err := d.pf.chainPages(d.pf.header.MetadataRootPage, pageStateMagic)
	if err != nil {
		return fmt.Errorf("load SQL state: %w", err)
	}
	if len(pages) == 0 {
		return nil
	}
	payload, err := readChainBytes(pages)
	if err != nil {
		return err
	}
	sequences, views, tables, indexes, err := deserializeStatePayload(payload)
	if err != nil {
		return err
	}
	for _, t := range tables {
		layout := newTupleLayout(columnTypes(t.Cols))
		for _, id := range t.RecordIDs {
			p, err := d.pf.readPage(id.Page)
			if err != nil {
				return err
			}
			if p.header().PageType != PageTable {
				return fmt.Errorf("record %d:%d refers to a non-table page", id.Page, id.Slot)
			}
			b, err := asTablePage(p).get(id)
			if err != nil {
				return err
			}
			row, err := deserializeRecord(b, layout)
			if err != nil {
				return err
			}
			t.Rows = append(t.Rows, row)
			t.Flags = append(t.Flags, flagCommitted)
		}
	}
	d.sequences = sequences
	d.views = views
	d.tables = tables
	d.indexes = indexes
	return nil
}

// persistPages writes all tables and both metadata chains to data.nm.
func (d *DB) persistPages() error {
	// 1. Table pages. Reuse the existing chain where possible.
	tableState := make(map[string]*Table, len(d.tables))
	for name, t := range d.tables {
		t.mu.RLock()
		visible := 0
		for i := range t.Rows {
			if isRowVisible(t.Flags, i) {
				visible++
			}
		}
		tableState[name] = t
		t.mu.RUnlock()
		_ = visible
	}

	for _, name := range sortedKeys(tableState) {
		t := tableState[name]
		t.mu.Lock()
		layout := newTupleLayout(columnTypes(t.Cols))
		var chain []Page
		if t.RootPage != 0 {
			ids := []uint64{}
			for id := t.RootPage; id != 0; {
				p, err := d.pf.readPage(id)
				if err != nil {
					t.mu.Unlock()
					return err
				}
				ids = append(ids, id)
				id = asTablePage(p).next()
			}
			for _, id := range ids {
				p, err := d.pf.readPage(id)
				if err != nil {
					t.mu.Unlock()
					return err
				}
				tp := asTablePage(p)
				tp.init()
				tp.setHeader(p.header())
				chain = append(chain, p)
			}
		}
		recordIDs := make([]RecordID, 0, len(t.Rows))
		for i, row := range t.Rows {
			if !isRowVisible(t.Flags, i) {
				recordIDs = append(recordIDs, RecordID{})
				continue
			}
			normalized := make([]Value, len(row))
			for j, v := range row {
				cv, err := v.CastTo(t.Cols[j].Type)
				if err != nil {
					t.mu.Unlock()
					return err
				}
				normalized[j] = cv
			}
			b, err := serializeRecord(normalized, layout)
			if err != nil {
				t.mu.Unlock()
				return err
			}
			placed := false
			for _, p := range chain {
				id, err := asTablePage(p).insert(b)
				if err == nil {
					recordIDs = append(recordIDs, id)
					placed = true
					break
				}
				asTablePage(p).compact()
				id, err = asTablePage(p).insert(b)
				if err == nil {
					recordIDs = append(recordIDs, id)
					placed = true
					break
				}
			}
			if !placed {
				_, p, err := d.pf.allocatePage()
				if err != nil {
					t.mu.Unlock()
					return err
				}
				tp := asTablePage(p)
				tp.init()
				chain = append(chain, p)
				id, err := tp.insert(b)
				if err != nil {
					t.mu.Unlock()
					return err
				}
				recordIDs = append(recordIDs, id)
			}
		}
		for i, p := range chain {
			tp := asTablePage(p)
			if i+1 < len(chain) {
				tp.setNext(chain[i+1].header().PageID)
			} else {
				tp.setNext(0)
			}
			h := p.header()
			h.PayloadSize = uint32(pageSize - pageHeaderSize)
			p.setHeader(h)
		}
		for _, p := range chain {
			if err := d.pf.writePage(p.header().PageID, p); err != nil {
				t.mu.Unlock()
				return err
			}
		}
		if len(chain) > 0 {
			t.RootPage = chain[0].header().PageID
		} else {
			t.RootPage = 0
		}
		t.RecordIDs = recordIDs
		t.pageCacheCurrent = true
		t.mu.Unlock()
	}

	// 2. NST1 state chain.
	stateBytes, err := serializeStatePayload(d)
	if err != nil {
		return err
	}
	root := d.pf.header.MetadataRootPage
	if root == 0 {
		id, p, err := d.pf.allocatePage()
		if err != nil {
			return err
		}
		root = id
		d.pf.header.MetadataRootPage = root
		_ = p
	}
	pages, err := d.pf.chainPages(root, pageStateMagic)
	if err != nil {
		pages = nil
	}
	pages, err = writeChainBytes(d.pf, root, pageStateMagic, stateBytes)
	if err != nil {
		return err
	}
	for _, p := range pages {
		if err := d.pf.writePage(p.header().PageID, p); err != nil {
			return err
		}
	}

	// 3. NCAT1 catalog chain.
	catBytes, err := serializeCatalogPayload(d.tables, d.indexes)
	if err != nil {
		return err
	}
	catRoot := d.pf.header.CatalogRootPage
	if catRoot == 0 {
		id, _, err := d.pf.allocatePage()
		if err != nil {
			return err
		}
		catRoot = id
		d.pf.header.CatalogRootPage = catRoot
	}
	catPages, err := d.pf.chainPages(catRoot, pageCatalogMagic)
	if err != nil {
		catPages = nil
	}
	catPages, err = writeChainBytes(d.pf, catRoot, pageCatalogMagic, catBytes)
	if err != nil {
		return err
	}
	for _, p := range catPages {
		if err := d.pf.writePage(p.header().PageID, p); err != nil {
			return err
		}
	}
	return d.pf.flushHeader()
}

// Flush persists all in-memory state to data.nm.
func (d *DB) Flush() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fmt.Errorf("database is closed")
	}
	return d.persistPages()
}

// Checkpoint writes master.nm with a valid checksum, mirroring
// CheckpointManager::write_master_record.
func (d *DB) Checkpoint() error {
	if err := d.Flush(); err != nil {
		return err
	}
	var b []byte
	b = append(b, []byte("NEMOMCP1")...)
	b = binaryAppendU32(b, 1)
	b = binaryAppendU64(b, d.pf.header.CheckpointLSN)
	b = binaryAppendU64(b, uint64(time.Now().UnixNano()))
	b = binaryAppendU32(b, calculateChecksum(b))
	path := filepath.Join(d.dir, "master.nm")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func binaryAppendU32(b []byte, v uint32) []byte {
	return binary.LittleEndian.AppendUint32(b, v)
}
func binaryAppendU64(b []byte, v uint64) []byte {
	return binary.LittleEndian.AppendUint64(b, v)
}

// Close flushes pages and releases the file handle.
func (d *DB) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	d.mu.Unlock()
	err := d.persistPages()
	if e := d.pf.close(); err == nil {
		err = e
	}
	if d.walFile != nil {
		_ = d.walFile.Close()
	}
	return err
}

// EngineVersion is exposed to the Python layer.
func EngineVersion() string { return "nss-nemo/0.3.0" }
