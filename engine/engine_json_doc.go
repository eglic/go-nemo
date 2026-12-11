// SPDX-License-Identifier: MIT

package engine

// JSON engine document storage primitives (docs/encoding.md §7.3/§7.4):
// chunk page layout, DocRef packing and document chunk splitting. The page
// chain allocator/wiring lands with the storage slice; these helpers are pure
// so the byte format can be tested in isolation.

import (
	"bytes"
	"compress/flate"
	"fmt"
	"io"
)

const (
	// jsonChunkPageType is PageType 7 (DocChunk), reserved for JSON docs.
	jsonChunkPageType PageType = 7
	// jsonChunkCompressedPageType is PageType 8: flate-compressed chunk.
	jsonChunkCompressedPageType PageType = 8
	// chunk header: docID u64 + chunkOffset u32 + usedLen u32 + next u64.
	jsonChunkHeaderSize = 8 + 4 + 4 + 8
	// Compressed pages use the same 24B header; a whole-document flate stream
	// is split across them, so chunkCount can shrink compared with raw pages.
	// JSON pages default to 2KB so an empty envelope does not reserve 8KB.
	jsonDefaultPageSize = 1536
)

func jsonChunkCapacityFor(pageSize int) int {
	return pageSize - pageHeaderSize - jsonChunkHeaderSize
}

// jsonChunkCapacity is the per-engine payload capacity of one chunk page.
func (pf *PagedFile) jsonChunkCapacity() int { return jsonChunkCapacityFor(pf.pageSize) }

func maxJSONDocChunksFor(capacity int) int {
	return (maxJSONDocumentBytes + capacity - 1) / capacity
}

// jsonDocRef is the B+ tree payload for one document. It is encoded as three
// u64 values so it fits the existing leaf entry format.
type jsonDocRef struct {
	chunkRoot uint64
	version   uint64
	totalLen  uint32
	crc       uint32
	// slab=true: chunkRoot is a slab page and slot names the block. Both are
	// only meaningful for the shared-page layout; chunk docs leave them zero.
	slab bool
	slot uint32
}

const (
	jsonRefSlabBit     = uint64(1) << 56
	jsonRefSlotShift   = 48
	jsonRefVersionMask = (uint64(1) << jsonRefSlotShift) - 1
)

func (r jsonDocRef) encode() []uint64 {
	packed := uint64(r.totalLen)<<32 | uint64(r.crc)
	version := r.version
	if r.slab {
		packed |= jsonRefSlabBit
		version = (r.version & jsonRefVersionMask) | uint64(r.slot)<<jsonRefSlotShift
	}
	return []uint64{r.chunkRoot, version, packed}
}

func decodeJSONDocRef(vals []uint64) (jsonDocRef, error) {
	if len(vals) != 3 {
		return jsonDocRef{}, fmt.Errorf("invalid JSON DocRef: %d values", len(vals))
	}
	packed := vals[2]
	ref := jsonDocRef{
		chunkRoot: vals[0],
		version:   vals[1],
		totalLen:  uint32((packed >> 32) & 0xFFFFFF),
		crc:       uint32(packed),
	}
	if packed&jsonRefSlabBit != 0 {
		ref.slab = true
		ref.slot = uint32(vals[1] >> jsonRefSlotShift)
		ref.version = vals[1] & jsonRefVersionMask
	}
	return ref, nil
}

// splitJSONDoc chunks a document payload. The caller checks the 16MB limit
// before calling; chunkCount > maxJSONDocChunks is rejected here as well.
func splitJSONDoc(payload []byte, capacity int) ([][]byte, error) {
	if len(payload) > maxJSONDocumentBytes {
		return nil, fmt.Errorf("JSON document too large: %d bytes (max %d)", len(payload), maxJSONDocumentBytes)
	}
	if capacity <= 0 {
		return nil, fmt.Errorf("invalid JSON chunk capacity %d", capacity)
	}
	count := (len(payload) + capacity - 1) / capacity
	if count == 0 {
		count = 1
	}
	if count > maxJSONDocChunksFor(capacity) {
		return nil, fmt.Errorf("JSON document needs %d chunks (max %d)", count, maxJSONDocChunksFor(capacity))
	}
	chunks := make([][]byte, 0, count)
	for off := 0; off < len(payload); off += capacity {
		end := off + capacity
		if end > len(payload) {
			end = len(payload)
		}
		chunks = append(chunks, payload[off:end])
	}
	if len(chunks) == 0 {
		chunks = append(chunks, nil)
	}
	return chunks, nil
}

// writeJSONChunk fills one chunk page.
func writeJSONChunk(p Page, docID uint64, chunkOffset uint32, data []byte, next uint64) error {
	if cap := len(p) - pageHeaderSize - jsonChunkHeaderSize; len(data) > cap {
		return fmt.Errorf("JSON chunk too large: %d bytes (max %d)", len(data), cap)
	}
	h := p.header()
	h.PageType = jsonChunkPageType
	h.HeaderVersion = 1
	h.PayloadSize = uint32(jsonChunkHeaderSize + len(data))
	p.setHeader(h)
	putU64(p, pageHeaderSize, docID)
	putU32(p, pageHeaderSize+8, chunkOffset)
	putU32(p, pageHeaderSize+12, uint32(len(data)))
	putU64(p, pageHeaderSize+16, next)
	copy(p[pageHeaderSize+jsonChunkHeaderSize:], data)
	for i := pageHeaderSize + jsonChunkHeaderSize + len(data); i < len(p); i++ {
		p[i] = 0
	}
	return nil
}

// writeJSONCompressedChunk fills one compressed-stream chunk page.
func writeJSONCompressedChunk(p Page, docID uint64, chunkOffset uint32, data []byte, next uint64) error {
	if cap := len(p) - pageHeaderSize - jsonChunkHeaderSize; len(data) > cap {
		return fmt.Errorf("compressed JSON chunk too large: %d bytes", len(data))
	}
	h := p.header()
	h.PageType = jsonChunkCompressedPageType
	h.HeaderVersion = 1
	h.PayloadSize = uint32(jsonChunkHeaderSize + len(data))
	p.setHeader(h)
	putU64(p, pageHeaderSize, docID)
	putU32(p, pageHeaderSize+8, chunkOffset)
	putU32(p, pageHeaderSize+12, uint32(len(data)))
	putU64(p, pageHeaderSize+16, next)
	copy(p[pageHeaderSize+jsonChunkHeaderSize:], data)
	for i := pageHeaderSize + jsonChunkHeaderSize + len(data); i < len(p); i++ {
		p[i] = 0
	}
	return nil
}

// compressJSONDoc compresses the whole payload; nil means "not worthwhile".
func compressJSONDoc(payload []byte) []byte {
	if len(payload) < 512 {
		return nil
	}
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.BestSpeed)
	if err != nil {
		return nil
	}
	if _, err := w.Write(payload); err != nil {
		return nil
	}
	if err := w.Close(); err != nil {
		return nil
	}
	if buf.Len() >= len(payload)*9/10 {
		return nil
	}
	return buf.Bytes()
}

// readJSONChunk decodes one raw chunk page.
func readJSONChunk(p Page) (docID uint64, chunkOffset uint32, data []byte, next uint64, err error) {
	h := p.header()
	if h.PageType != jsonChunkPageType {
		return 0, 0, nil, 0, fmt.Errorf("page is not a raw JSON chunk (type %d)", h.PageType)
	}
	docID = getU64(p, pageHeaderSize)
	chunkOffset = getU32(p, pageHeaderSize+8)
	used := int(getU32(p, pageHeaderSize+12))
	next = getU64(p, pageHeaderSize+16)
	if cap := len(p) - pageHeaderSize - jsonChunkHeaderSize; used < 0 || used > cap {
		return 0, 0, nil, 0, fmt.Errorf("invalid JSON chunk length %d", used)
	}
	start := pageHeaderSize + jsonChunkHeaderSize
	return docID, chunkOffset, p[start : start+used], next, nil
}

// readJSONChunkMeta reads chain metadata for raw and compressed pages.
func readJSONChunkMeta(p Page) (docID uint64, chunkOffset uint32, rawLen int, next uint64, compressed bool, err error) {
	h := p.header()
	switch h.PageType {
	case jsonChunkPageType, jsonChunkCompressedPageType:
		docID = getU64(p, pageHeaderSize)
		chunkOffset = getU32(p, pageHeaderSize+8)
		rawLen = int(getU32(p, pageHeaderSize+12))
		next = getU64(p, pageHeaderSize+16)
		return docID, chunkOffset, rawLen, next, h.PageType == jsonChunkCompressedPageType, nil
	default:
		return 0, 0, 0, 0, false, fmt.Errorf("page is not a JSON chunk (type %d)", h.PageType)
	}
}

// docHasCompressedChunk reports whether the chain uses compressed-stream pages.
func (pf *PagedFile) docHasCompressedChunk(root uint64) (bool, error) {
	next := root
	for count := 0; validPageID(next); count++ {
		if count >= maxJSONDocChunksFor(pf.jsonChunkCapacity()) {
			return false, fmt.Errorf("JSON chunk chain exceeds %d pages", maxJSONDocChunksFor(pf.jsonChunkCapacity()))
		}
		p, err := pf.readPage(next)
		if err != nil {
			return false, err
		}
		_, _, _, n, compressed, err := readJSONChunkMeta(p)
		if err != nil {
			return false, err
		}
		if compressed {
			return true, nil
		}
		next = n
	}
	return false, nil
}

// jsonDocChecksum is the document CRC stored in DocRef.
func jsonDocChecksum(payload []byte) uint32 { return calculateChecksum(payload) }

// writeJSONDoc writes payload as a chunk chain and returns the root page id.
// Pages are allocated first so a mid-way failure can return them to the free
// set instead of leaking; writes go through writePageDirty so the caller's WAL
// hook (J prefix) records the page images.
func (pf *PagedFile) writeJSONDoc(docID uint64, payload []byte) (uint64, error) {
	data := payload
	compressed := false
	if comp := compressJSONDoc(payload); comp != nil {
		data = comp
		compressed = true
	}
	chunks, err := splitJSONDoc(data, pf.jsonChunkCapacity())
	if err != nil {
		return 0, err
	}
	type chunkPage struct {
		id uint64
		p  Page
	}
	pages := make([]chunkPage, 0, len(chunks))
	release := func() {
		ids := make([]uint64, 0, len(pages))
		for _, cp := range pages {
			ids = append(ids, cp.id)
		}
		pf.releasePages(ids)
	}
	for range chunks {
		id, p, err := pf.allocatePage()
		if err != nil {
			release()
			return 0, err
		}
		pages = append(pages, chunkPage{id: id, p: p})
	}
	for i := range chunks {
		next := invalidPageID
		if i+1 < len(pages) {
			next = pages[i+1].id
		}
		offset := uint32(i * pf.jsonChunkCapacity())
		var werr error
		if compressed {
			werr = writeJSONCompressedChunk(pages[i].p, docID, offset, chunks[i], next)
		} else {
			werr = writeJSONChunk(pages[i].p, docID, offset, chunks[i], next)
		}
		if werr != nil {
			release()
			return 0, werr
		}
		if err := pf.writePageDirty(pages[i].id, pages[i].p); err != nil {
			release()
			return 0, err
		}
	}
	return pages[0].id, nil
}

// readJSONDoc validates and reassembles a document chunk chain.
func (pf *PagedFile) readJSONDoc(docID uint64, ref jsonDocRef) ([]byte, error) {
	if ref.slab {
		p, err := pf.readPage(ref.chunkRoot)
		if err != nil {
			return nil, err
		}
		hdr, err := readJSONSlabHeader(p)
		if err != nil {
			return nil, err
		}
		payload, ok, err := readJSONSlabBlock(p, hdr.bucket, int(ref.slot), docID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("JSON slab block for document %d is missing", docID)
		}
		if uint32(len(payload)) != ref.totalLen {
			return nil, fmt.Errorf("JSON document length %d, want %d", len(payload), ref.totalLen)
		}
		if got := jsonDocChecksum(payload); got != ref.crc {
			return nil, fmt.Errorf("JSON document checksum mismatch")
		}
		return payload, nil
	}
	if !validPageID(ref.chunkRoot) {
		return nil, fmt.Errorf("invalid JSON chunk root %d", ref.chunkRoot)
	}
	first, err := pf.readPage(ref.chunkRoot)
	if err != nil {
		return nil, err
	}
	compressed := first.header().PageType == jsonChunkCompressedPageType
	if !compressed && first.header().PageType != jsonChunkPageType {
		return nil, fmt.Errorf("JSON chunk %d is not a chunk page", ref.chunkRoot)
	}
	next := ref.chunkRoot
	want := uint32(0)
	raw := make([]byte, 0, ref.totalLen)
	var stored []byte
	for count := 0; validPageID(next); count++ {
		if count >= maxJSONDocChunksFor(pf.jsonChunkCapacity()) {
			return nil, fmt.Errorf("JSON chunk chain exceeds %d pages", maxJSONDocChunksFor(pf.jsonChunkCapacity()))
		}
		p, err := pf.readPage(next)
		if err != nil {
			return nil, err
		}
		if compressed {
			pageDoc, chunkOff, used, n, cmp, err := readJSONChunkMeta(p)
			if err != nil || !cmp {
				return nil, fmt.Errorf("JSON chunk %d: mixed chunk encodings", next)
			}
			if pageDoc != docID {
				return nil, fmt.Errorf("JSON chunk %d belongs to document %d, want %d", next, pageDoc, docID)
			}
			if chunkOff != uint32(len(stored)) {
				return nil, fmt.Errorf("JSON chunk %d offset %d, want %d", next, chunkOff, len(stored))
			}
			start := pageHeaderSize + jsonChunkHeaderSize
			stored = append(stored, p[start:start+used]...)
			want += uint32(used)
			next = n
		} else {
			pageDoc, chunkOff, data, n, err := readJSONChunk(p)
			if err != nil {
				return nil, fmt.Errorf("JSON chunk %d: %v", next, err)
			}
			if pageDoc != docID {
				return nil, fmt.Errorf("JSON chunk %d belongs to document %d, want %d", next, pageDoc, docID)
			}
			if chunkOff != want {
				return nil, fmt.Errorf("JSON chunk %d offset %d, want %d", next, chunkOff, want)
			}
			raw = append(raw, data...)
			want += uint32(len(data))
			next = n
		}
	}
	if compressed {
		r := flate.NewReader(bytes.NewReader(stored))
		raw, err = io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			return nil, fmt.Errorf("decompress JSON document: %v", err)
		}
	}
	if uint32(len(raw)) != ref.totalLen {
		return nil, fmt.Errorf("JSON document length %d, want %d", len(raw), ref.totalLen)
	}
	if got := jsonDocChecksum(raw); got != ref.crc {
		return nil, fmt.Errorf("JSON document checksum mismatch")
	}
	return raw, nil
}

// freeJSONDoc releases every chunk page of a document.
func (pf *PagedFile) freeJSONDoc(chunkRoot uint64) error {
	var ids []uint64
	next := chunkRoot
	for count := 0; validPageID(next); count++ {
		if count >= maxJSONDocChunksFor(pf.jsonChunkCapacity()) {
			return fmt.Errorf("JSON chunk chain exceeds %d pages", maxJSONDocChunksFor(pf.jsonChunkCapacity()))
		}
		p, err := pf.readPage(next)
		if err != nil {
			return err
		}
		_, _, _, n, _, err := readJSONChunkMeta(p)
		if err != nil {
			return fmt.Errorf("JSON chunk %d: %v", next, err)
		}
		ids = append(ids, next)
		next = n
	}
	pf.releasePages(ids)
	return nil
}
