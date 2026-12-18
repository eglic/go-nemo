// SPDX-License-Identifier: MIT

package engine

// Record / TablePage layout mirroring nemo::storage.

import (
	"encoding/binary"
	"fmt"
	"sort"
)

const (
	recordHeaderSize = 40
	slotSize         = 12
	tablePageHdrSize = 32

	// The legacy layout used a 40-byte in-memory page header while the serialized
	// header is 36 bytes. Its page_data origin is four bytes before the
	// serialized page; existing records use that shifted coordinate system.
	legacyPageHeaderStructSize = 40
	tablePageCoordShift        = legacyPageHeaderStructSize - pageHeaderSize // 4

	// Actual byte offsets in the serialized page.
	tablePageDataStart = pageHeaderSize + tablePageHdrSize             // 68
	tablePageLowerInit = legacyPageHeaderStructSize + tablePageHdrSize // 72

	recordFlagHasNulls                  = 1 << 1
	recordFlagHasVarlen                 = 1 << 2
	recordFlagVarlenOffsetsIncludeNulls = 1 << 3

	slotFlagLive    = 1 << 0
	slotFlagDeleted = 1 << 1
)

// maxRecordBytes is the largest serialized record that fits in an empty
// table page: page payload minus the slotted-page header and one slot entry.
// Records above this can never be stored inline, so writers must reject them
// before allocating a page; an oversized insert must not grow the file.
func maxRecordBytesFor(pageSize int) int {
	p := newPageSized(0, pageSize)
	tp := asTablePage(p)
	tp.init()
	return int(tp.freeSpace()) - slotSize
}

// checkRecordSize rejects records that cannot fit an empty table page. The
// NEMO table engine keeps rows short; long payloads belong to the FT/LFS/JSON
// engines instead of overflow chains.
func checkRecordSize(pageSize int, b []byte) error {
	if max := maxRecordBytesFor(pageSize); len(b) > max {
		return fmt.Errorf("row too large: record needs %d bytes, maximum is %d bytes (%d-byte page)", len(b), max, pageSize)
	}
	return nil
}

// RecordID is a stable physical (page, slot) pair.
type RecordID struct {
	Page uint64
	Slot uint32
}

func (r RecordID) valid() bool { return r.Page != 0 && r.Slot != 0xffffffff }

// Column describes a tuple column.
type Column struct {
	Table         string `json:"table,omitempty"`
	Name          string `json:"name"`
	Type          Type   `json:"type"`
	Nullable      bool   `json:"nullable,omitempty"`
	AutoIncrement bool   `json:"autoincrement,omitempty"`
	SequenceName  string `json:"sequence_name,omitempty"`
	PrimaryKey    bool   `json:"primary_key,omitempty"`
	Unique        bool   `json:"unique,omitempty"`
	Default       Value  `json:"default,omitempty"`
	HasDefault    bool   `json:"has_default,omitempty"`
	// ElemType is the declared ARRAY element subtype (0 for non-array columns).
	ElemType Type `json:"elem_type,omitempty"`
	// Check/RefTable/RefColumn are serialized in the state payload; the
	// runtime check expression is rebuilt on load.
	Check     string `json:"check,omitempty"`
	RefTable  string `json:"ref_table,omitempty"`
	RefColumn string `json:"ref_column,omitempty"`
	Length    int    `json:"length,omitempty"`
	Comment   string `json:"comment,omitempty"`
	EnumName  string `json:"enum_name,omitempty"`
	CaseMode  string `json:"case_mode,omitempty"`
	// Hidden columns exist for engine internals (JSON __id/__version) and are
	// skipped by SELECT * but remain addressable by name.
	Hidden bool `json:"-"`
}

type tupleColumn struct {
	Type        Type
	Offset      int
	FixedLength int
}

// TupleLayout mirrors nemo::storage::TupleLayout.
type TupleLayout struct {
	Columns       []tupleColumn
	FixedSize     int
	VariableCount int
}

func columnTypes(cols []Column) []Type {
	types := make([]Type, len(cols))
	for i, c := range cols {
		types[i] = c.Type
	}
	return types
}

func newTupleLayout(types []Type) TupleLayout {
	l := TupleLayout{Columns: make([]tupleColumn, len(types))}
	for i, t := range types {
		n := t.FixedSize()
		if n > 0 {
			l.Columns[i] = tupleColumn{Type: t, Offset: l.FixedSize, FixedLength: n}
			l.FixedSize += n
		} else {
			l.Columns[i] = tupleColumn{Type: t}
			l.VariableCount++
		}
	}
	return l
}

// serializeRecordWithID stores the stable logical row id in the record header
// (bytes 8..15, unused by the tuple payload). Open scans records to rebuild
// the per-table RecordID/RowID handles, so the state payload no longer needs
// to serialize them row by row.
func serializeRecordWithID(values []Value, layout TupleLayout, rowID uint64) ([]byte, error) {
	if len(values) != len(layout.Columns) {
		return nil, fmt.Errorf("record field count does not match layout")
	}
	hasNulls := false
	for _, v := range values {
		if v.IsNull() {
			hasNulls = true
			break
		}
	}
	hasVarlen := layout.VariableCount > 0
	buf := make([]byte, recordHeaderSize)
	if hasNulls {
		buf = append(buf, make([]byte, (len(values)+7)/8)...)
		for i, v := range values {
			if v.IsNull() {
				buf[recordHeaderSize+i/8] |= 1 << (i % 8)
			}
		}
	}
	fixedStart := len(buf)
	buf = append(buf, make([]byte, layout.FixedSize)...)
	for i, col := range layout.Columns {
		if col.FixedLength > 0 && !values[i].IsNull() {
			b, err := serializeValue(values[i])
			if err != nil {
				return nil, err
			}
			if len(b) != col.FixedLength {
				return nil, fmt.Errorf("fixed length serialization mismatch for %s", col.Type)
			}
			copy(buf[fixedStart+col.Offset:], b)
		}
	}
	varOffsetArray := 0
	if hasVarlen {
		varOffsetArray = len(buf)
		buf = append(buf, make([]byte, layout.VariableCount*4)...)
		current := uint32(0)
		varIdx := 0
		for i, col := range layout.Columns {
			if col.FixedLength == 0 {
				binary.LittleEndian.PutUint32(buf[varOffsetArray+varIdx*4:], current)
				if !values[i].IsNull() {
					b, err := serializeValue(values[i])
					if err != nil {
						return nil, err
					}
					buf = append(buf, b...)
					current += uint32(len(b))
				}
				varIdx++
			}
		}
	}
	putU32(buf, 0, uint32(len(buf)))
	putU64(buf, 8, rowID)
	var flags uint16
	if hasNulls {
		flags |= recordFlagHasNulls
	}
	if hasVarlen {
		flags |= recordFlagHasVarlen | recordFlagVarlenOffsetsIncludeNulls
	}
	putU16(buf, 4, flags)
	return buf, nil
}

// RecordDeserializer mirrors nemo::storage::RecordView::field.
func deserializeRecord(b []byte, layout TupleLayout, cols []Column, enums map[string]*EnumDef) ([]Value, error) {
	if len(b) < recordHeaderSize {
		return nil, fmt.Errorf("record span too small for header")
	}
	flags := getU16(b, 4)
	hasNulls := flags&recordFlagHasNulls != 0
	includeNulls := flags&recordFlagVarlenOffsetsIncludeNulls != 0
	hasVarlen := flags&recordFlagHasVarlen != 0
	offset := recordHeaderSize
	nullBytes := 0
	if hasNulls {
		nullBytes = (len(layout.Columns) + 7) / 8
	}
	fixedOffset := offset + nullBytes
	varArray := fixedOffset + layout.FixedSize
	varData := varArray
	if hasVarlen {
		count := layout.VariableCount
		if !includeNulls {
			count = 0
			for i, c := range layout.Columns {
				if c.FixedLength == 0 && !recordFieldIsNull(b, layout, i) {
					count++
				}
			}
		}
		varData = varArray + count*4
	}
	out := make([]Value, 0, len(layout.Columns))
	for i, col := range layout.Columns {
		if recordFieldIsNull(b, layout, i) {
			out = append(out, TypedNull(col.Type))
			continue
		}
		if col.FixedLength > 0 {
			v, err := deserializeValueWithEnum(b[fixedOffset+col.Offset:fixedOffset+col.Offset+col.FixedLength], col.Type, cols[i].EnumName, enums)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
			continue
		}
		varIdx := 0
		for j := 0; j < i; j++ {
			if layout.Columns[j].FixedLength == 0 && (includeNulls || !recordFieldIsNull(b, layout, j)) {
				varIdx++
			}
		}
		cur := binary.LittleEndian.Uint32(b[varArray+varIdx*4:])
		next := uint32(len(b) - varData)
		for j := i + 1; j < len(layout.Columns); j++ {
			if layout.Columns[j].FixedLength == 0 && (includeNulls || !recordFieldIsNull(b, layout, j)) {
				next = binary.LittleEndian.Uint32(b[varArray+(varIdx+1)*4:])
				break
			}
		}
		if next < cur || varData+int(next) > len(b) {
			return nil, fmt.Errorf("invalid variable field offsets")
		}
		v, err := deserializeValueWithEnum(b[varData+int(cur):varData+int(next)], col.Type, cols[i].EnumName, enums)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func recordFieldIsNull(b []byte, layout TupleLayout, i int) bool {
	if getU16(b, 4)&recordFlagHasNulls == 0 {
		return false
	}
	return b[recordHeaderSize+i/8]&(1<<(i%8)) != 0
}

// TablePage wraps a 8192-byte page with the slotted-page header.
type TablePage Page

func asTablePage(p Page) TablePage {
	h := p.header()
	h.PageType = PageTable
	h.HeaderVersion = 1
	h.PayloadSize = uint32(len(p) - pageHeaderSize)
	p.setHeader(h)
	return TablePage(p)
}

func (tp TablePage) page() Page { return Page(tp) }

func (tp TablePage) header() PageHeader     { return Page(tp).header() }
func (tp TablePage) setHeader(h PageHeader) { Page(tp).setHeader(h) }

func (tp TablePage) next() uint64          { return getU64(tp, 36) }
func (tp TablePage) prev() uint64          { return getU64(tp, 44) }
func (tp TablePage) slotCount() uint32     { return getU32(tp, 52) }
func (tp TablePage) lower() uint32         { return getU32(tp, 56) }
func (tp TablePage) upper() uint32         { return getU32(tp, 60) }
func (tp TablePage) live() uint32          { return getU32(tp, 64) }
func (tp TablePage) setNext(id uint64)     { putU64(tp, 36, id) }
func (tp TablePage) setPrev(id uint64)     { putU64(tp, 44, id) }
func (tp TablePage) setSlotCount(n uint32) { putU32(tp, 52, n) }
func (tp TablePage) setLower(n uint32)     { putU32(tp, 56, n) }
func (tp TablePage) setUpper(n uint32)     { putU32(tp, 60, n) }
func (tp TablePage) setLive(n uint32)      { putU32(tp, 64, n) }

func (tp TablePage) init() {
	asTablePage(tp.page())
	tp.setNext(invalidPageID)
	tp.setPrev(invalidPageID)
	tp.setSlotCount(0)
	tp.setLower(tablePageLowerInit)
	tp.setUpper(uint32(len(tp)) + tablePageCoordShift)
	tp.setLive(0)
}

func (tp TablePage) slotBase(i uint32) int { return tablePageDataStart + int(i)*slotSize }

func (tp TablePage) freeSpace() int {
	if tp.upper() >= tp.lower() {
		return int(tp.upper() - tp.lower())
	}
	return 0
}

func (tp TablePage) insert(b []byte) (RecordID, error) {
	need := len(b)
	target := uint32(0xffffffff)
	for i := uint32(0); i < tp.slotCount(); i++ {
		base := tp.slotBase(i)
		if getU16(tp, base+8)&slotFlagLive == 0 {
			target = i
			break
		}
	}
	if target == 0xffffffff {
		need += slotSize
	}
	if need > tp.freeSpace() {
		return RecordID{}, fmt.Errorf("table page has insufficient free space")
	}
	if target == 0xffffffff {
		target = tp.slotCount()
		tp.setSlotCount(target + 1)
		tp.setLower(tp.lower() + slotSize)
	}
	upper := tp.upper() - uint32(len(b))
	tp.setUpper(upper)
	actual := int(upper) - tablePageCoordShift
	copy(tp[actual:actual+len(b)], b)
	base := tp.slotBase(target)
	putU32(tp, base, upper)
	putU32(tp, base+4, uint32(len(b)))
	putU16(tp, base+8, slotFlagLive)
	tp.setLive(tp.live() + 1)
	return RecordID{Page: tp.header().PageID, Slot: target}, nil
}

func (tp TablePage) get(id RecordID) ([]byte, error) {
	if id.Page != tp.header().PageID {
		return nil, fmt.Errorf("record belongs to another page")
	}
	if id.Slot >= tp.slotCount() {
		return nil, fmt.Errorf("slot out of range")
	}
	base := tp.slotBase(id.Slot)
	if getU16(tp, base+8)&slotFlagLive == 0 {
		return nil, fmt.Errorf("slot is not live")
	}
	off, length := getU32(tp, base), getU32(tp, base+4)
	if off < tablePageCoordShift {
		return nil, fmt.Errorf("corrupt slot offset")
	}
	actual := int(off) - tablePageCoordShift
	if actual+int(length) > len(tp) {
		return nil, fmt.Errorf("corrupt slot offset")
	}
	return tp[actual : actual+int(length)], nil
}

func (tp TablePage) erase(id RecordID) error {
	if id.Page != tp.header().PageID || id.Slot >= tp.slotCount() {
		return fmt.Errorf("invalid record id")
	}
	base := tp.slotBase(id.Slot)
	if getU16(tp, base+8)&slotFlagLive == 0 {
		return fmt.Errorf("slot is not live")
	}
	putU16(tp, base+8, slotFlagDeleted)
	tp.setLive(tp.live() - 1)
	return nil
}

func (tp TablePage) compact() {
	type ref struct{ id, off uint32 }
	live := make([]ref, 0, tp.live())
	for i := uint32(0); i < tp.slotCount(); i++ {
		base := tp.slotBase(i)
		if getU16(tp, base+8)&slotFlagLive != 0 {
			live = append(live, ref{i, getU32(tp, base)})
		}
	}
	sort.Slice(live, func(i, j int) bool { return live[i].off > live[j].off })
	cursor := uint32(len(tp)) + tablePageCoordShift
	for _, r := range live {
		base := tp.slotBase(r.id)
		n := getU32(tp, base+4)
		cursor -= n
		oldOff := getU32(tp, base)
		if oldOff != cursor {
			dst := int(cursor) - tablePageCoordShift
			src := int(oldOff) - tablePageCoordShift
			copy(tp[dst:dst+int(n)], tp[src:src+int(n)])
			putU32(tp, base, cursor)
		}
	}
	tp.setUpper(cursor)
	for tp.slotCount() > 0 {
		base := tp.slotBase(tp.slotCount() - 1)
		if getU16(tp, base+8)&slotFlagLive != 0 {
			break
		}
		tp.setSlotCount(tp.slotCount() - 1)
		tp.setLower(tp.lower() - slotSize)
	}
}

// chainPages follows a Metadata page chain and validates its link headers.
func (pf *PagedFile) chainPages(root uint64, magic [4]byte) ([]Page, error) {
	if root == 0 {
		return nil, nil
	}
	pages := make([]Page, 0, 4)
	seen := map[uint64]bool{}
	for id := root; validPageID(id); {
		if id == 0 || seen[id] {
			return nil, fmt.Errorf("cyclic page chain at %d", id)
		}
		seen[id] = true
		p, err := pf.readPage(id)
		if err != nil {
			return nil, err
		}
		h := p.header()
		if h.PageID != id || h.PageType != PageMetadata {
			return nil, fmt.Errorf("invalid metadata page %d", id)
		}
		payload := p.payload()
		if len(payload) < 24 || string(payload[:4]) != string(magic[:]) {
			return nil, fmt.Errorf("invalid chain magic at page %d", id)
		}
		chunk := getU32(payload, 4)
		if int(chunk) > len(payload)-24 {
			return nil, fmt.Errorf("invalid chunk size at page %d", id)
		}
		pages = append(pages, p)
		id = getU64(payload, 8)
	}
	return pages, nil
}

func readChainBytes(pages []Page) ([]byte, error) {
	var out []byte
	var total uint64
	for i, p := range pages {
		payload := p.payload()
		chunk := getU32(payload, 4)
		pageTotal := getU64(payload, 16)
		if pageTotal == 0 || (total != 0 && pageTotal != total) || int(chunk) > len(payload)-24 {
			return nil, fmt.Errorf("corrupt chain page %d", i)
		}
		total = pageTotal
		if int(chunk) > int(total)-len(out) {
			return nil, fmt.Errorf("corrupt chain chunk size")
		}
		out = append(out, payload[24:24+chunk]...)
	}
	if uint64(len(out)) != total {
		return nil, fmt.Errorf("incomplete chain payload")
	}
	return out, nil
}

func writeChainBytes(pf *PagedFile, root uint64, magic [4]byte, data []byte) ([]Page, error) {
	pages, err := pf.chainPages(root, magic)
	if err != nil && root != 0 {
		// A freshly allocated root page has PageType::Invalid, exactly as in
		// state_storage::persist_pages. Adopt it as the first chain page.
		p, readErr := pf.readPage(root)
		if readErr != nil || p.header().PageType != PageInvalid {
			return nil, err
		}
		pages = []Page{p}
	}
	capacity := pf.pageSize - pageHeaderSize - 24
	needed := 1
	if len(data) > 0 {
		needed = (len(data) + capacity - 1) / capacity
	}
	for len(pages) < needed {
		_, p, err := pf.allocatePage()
		if err != nil {
			return nil, err
		}
		pages = append(pages, p)
	}
	for i := 0; i < needed; i++ {
		p := pages[i]
		payload := p.payload()
		chunk := len(data) - i*capacity
		if chunk > capacity {
			chunk = capacity
		}
		copy(payload[:4], magic[:])
		putU32(payload, 4, uint32(chunk))
		next := invalidPageID
		if i+1 < needed {
			next = pages[i+1].header().PageID
		}
		putU64(payload, 8, next)
		putU64(payload, 16, uint64(len(data)))
		copy(payload[24:], data[i*capacity:i*capacity+chunk])
		for j := 24 + chunk; j < len(payload); j++ {
			payload[j] = 0
		}
		h := p.header()
		h.PageType = PageMetadata
		h.HeaderVersion = 1
		h.PayloadSize = uint32(24 + chunk)
		p.setHeader(h)
	}
	return pages[:needed], nil
}
