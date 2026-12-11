// SPDX-License-Identifier: MIT

package engine

// JSON document storage v3: small documents are packed into shared slab pages.
// A slab page is dedicated to one bucket size; each block carries its own
// docID/len header, so a document occupying one block can grow into the rest
// of the block without moving. Documents larger than the biggest bucket keep
// using the existing chunk-chain layout.

import (
	"fmt"
	"sort"
)

const (
	// jsonSlabPageType is PageType 9 (DocSlab).
	jsonSlabPageType PageType = 9
	// magic "JSLB" + bucket u32 + used u32 + prev u64 + next u64 (padded to 32).
	jsonSlabHeaderSize = 32
	// block header: docID u64 (0 = free) + len u32.
	jsonSlabBlockHeaderSize = 12
	jsonSlabMinBucket       = 64
)

// jsonSlabBuckets returns the ascending block sizes for a page: pageSize/2,
// pageSize/4, ... down to >=64 bytes, plus 64 itself as the minimum class.
func jsonSlabBuckets(pageSize int) []int {
	var out []int
	for b := pageSize / 2; b >= jsonSlabMinBucket; b /= 2 {
		out = append(out, b)
	}
	if len(out) == 0 || out[len(out)-1] != jsonSlabMinBucket {
		out = append(out, jsonSlabMinBucket)
	}
	sort.Ints(out)
	return out
}

func jsonSlabBlockCapacity(bucket int) int { return bucket - jsonSlabBlockHeaderSize }

// jsonSlabBucketFor picks the smallest bucket that can hold payload.
func jsonSlabBucketFor(payloadLen, pageSize int) (int, bool) {
	for _, b := range jsonSlabBuckets(pageSize) {
		if jsonSlabBlockCapacity(b) >= payloadLen {
			return b, true
		}
	}
	return 0, false
}

func jsonSlabSlots(pageSize, bucket int) int {
	if bucket <= 0 {
		return 0
	}
	return (pageSize - pageHeaderSize - jsonSlabHeaderSize) / bucket
}

func jsonSlabBlockOffset(pageSize, bucket, slot int) int {
	return pageHeaderSize + jsonSlabHeaderSize + slot*bucket
}

func initJSONSlabPage(p Page, bucket int) error {
	slots := jsonSlabSlots(len(p), bucket)
	if slots <= 0 {
		return fmt.Errorf("JSON slab bucket %d does not fit page %d", bucket, len(p))
	}
	h := p.header()
	h.PageType = jsonSlabPageType
	h.HeaderVersion = 1
	h.PayloadSize = jsonSlabHeaderSize
	p.setHeader(h)
	base := pageHeaderSize
	copy(p[base:base+4], []byte(jsonSlabMagic))
	putU32(p, base+4, uint32(bucket))
	putU32(p, base+8, 0) // used blocks
	putU64(p, base+12, 0)
	putU64(p, base+20, 0)
	for i := base + jsonSlabHeaderSize; i < len(p); i++ {
		p[i] = 0
	}
	return nil
}

var jsonSlabMagic = "JSLB"

type jsonSlabHeader struct {
	bucket int
	used   int
	prev   uint64
	next   uint64
}

func readJSONSlabHeader(p Page) (jsonSlabHeader, error) {
	h := p.header()
	if h.PageType != jsonSlabPageType {
		return jsonSlabHeader{}, fmt.Errorf("page %d is not a JSON slab page", h.PageID)
	}
	base := pageHeaderSize
	if string(p[base:base+4]) != jsonSlabMagic {
		return jsonSlabHeader{}, fmt.Errorf("page %d has bad JSON slab magic", h.PageID)
	}
	return jsonSlabHeader{
		bucket: int(getU32(p, base+4)),
		used:   int(getU32(p, base+8)),
		prev:   getU64(p, base+12),
		next:   getU64(p, base+20),
	}, nil
}

func setJSONSlabHeader(p Page, hdr jsonSlabHeader) {
	base := pageHeaderSize
	putU32(p, base+4, uint32(hdr.bucket))
	putU32(p, base+8, uint32(hdr.used))
	putU64(p, base+12, hdr.prev)
	putU64(p, base+20, hdr.next)
	ph := p.header()
	ph.PayloadSize = uint32(jsonSlabHeaderSize + hdr.used*hdr.bucket)
	p.setHeader(ph)
}

func jsonSlabBlockDocID(p Page, off int) uint64 { return getU64(p, off) }
func jsonSlabBlockLen(p Page, off int) int      { return int(getU32(p, off+8)) }

func writeJSONSlabBlock(p Page, bucket, slot int, docID uint64, payload []byte) error {
	if len(payload) > jsonSlabBlockCapacity(bucket) {
		return fmt.Errorf("JSON document %d does not fit slab bucket %d", docID, bucket)
	}
	off := jsonSlabBlockOffset(len(p), bucket, slot)
	putU64(p, off, docID)
	putU32(p, off+8, uint32(len(payload)))
	copy(p[off+jsonSlabBlockHeaderSize:], payload)
	for i := off + jsonSlabBlockHeaderSize + len(payload); i < off+bucket; i++ {
		p[i] = 0
	}
	return nil
}

// readJSONSlabBlock returns the stored payload; ok=false means the slot is free
// or belongs to another document.
func readJSONSlabBlock(p Page, bucket, slot int, docID uint64) ([]byte, bool, error) {
	slots := jsonSlabSlots(len(p), bucket)
	if slot >= slots {
		return nil, false, fmt.Errorf("JSON slab slot %d out of range", slot)
	}
	off := jsonSlabBlockOffset(len(p), bucket, slot)
	if got := jsonSlabBlockDocID(p, off); got != docID {
		return nil, false, nil
	}
	n := jsonSlabBlockLen(p, off)
	if n > jsonSlabBlockCapacity(bucket) {
		return nil, false, fmt.Errorf("JSON slab block length %d exceeds bucket %d", n, bucket)
	}
	out := make([]byte, n)
	copy(out, p[off+jsonSlabBlockHeaderSize:off+jsonSlabBlockHeaderSize+n])
	return out, true, nil
}

// jsonSlabAllocator packs documents into slab pages. heads maps a bucket to the
// head of its partial-page list (all heads are pages with a free block).
type jsonSlabAllocator struct {
	pf    *PagedFile
	heads map[uint32]uint64
}

func newJSONSlabAllocator(pf *PagedFile, heads map[uint32]uint64) *jsonSlabAllocator {
	if heads == nil {
		heads = make(map[uint32]uint64)
	}
	return &jsonSlabAllocator{pf: pf, heads: heads}
}

func (s *jsonSlabAllocator) head(bucket int) uint64 { return s.heads[uint32(bucket)] }

func (s *jsonSlabAllocator) setHead(bucket int, id uint64) {
	if id == 0 {
		delete(s.heads, uint32(bucket))
		return
	}
	s.heads[uint32(bucket)] = id
}

// insertPartial links pageID at the head of its bucket's partial list.
func (s *jsonSlabAllocator) insertPartial(p Page, bucket int) error {
	hdr, err := readJSONSlabHeader(p)
	if err != nil {
		return err
	}
	head := s.head(bucket)
	if head == p.header().PageID {
		return nil
	}
	hdr.prev = 0
	hdr.next = head
	setJSONSlabHeader(p, hdr)
	if validPageID(head) {
		hp, err := s.pf.readPage(head)
		if err != nil {
			return err
		}
		hh, err := readJSONSlabHeader(hp)
		if err != nil {
			return err
		}
		hh.prev = p.header().PageID
		setJSONSlabHeader(hp, hh)
		if err := s.pf.writePageDirty(head, hp); err != nil {
			return err
		}
	}
	s.setHead(bucket, p.header().PageID)
	return nil
}

// unlinkPartial removes pageID from its bucket's partial list.
func (s *jsonSlabAllocator) unlinkPartial(p Page, hdr jsonSlabHeader) error {
	id := p.header().PageID
	if validPageID(hdr.prev) {
		pp, err := s.pf.readPage(hdr.prev)
		if err != nil {
			return err
		}
		ph, err := readJSONSlabHeader(pp)
		if err != nil {
			return err
		}
		ph.next = hdr.next
		setJSONSlabHeader(pp, ph)
		if err := s.pf.writePageDirty(hdr.prev, pp); err != nil {
			return err
		}
	} else {
		s.setHead(hdr.bucket, hdr.next)
	}
	if validPageID(hdr.next) {
		np, err := s.pf.readPage(hdr.next)
		if err != nil {
			return err
		}
		nh, err := readJSONSlabHeader(np)
		if err != nil {
			return err
		}
		nh.prev = hdr.prev
		setJSONSlabHeader(np, nh)
		if err := s.pf.writePageDirty(hdr.next, np); err != nil {
			return err
		}
	}
	hdr.prev, hdr.next = 0, 0
	setJSONSlabHeader(p, hdr)
	_ = id
	return nil
}

func (s *jsonSlabAllocator) firstFreeSlot(p Page, bucket int) int {
	slots := jsonSlabSlots(len(p), bucket)
	for slot := 0; slot < slots; slot++ {
		if jsonSlabBlockDocID(p, jsonSlabBlockOffset(len(p), bucket, slot)) == 0 {
			return slot
		}
	}
	return -1
}

// writeDocument stores payload in a slab block. handled=false means the payload
// needs the chunk-chain path (too big or compression applies).
func (s *jsonSlabAllocator) writeDocument(docID uint64, payload []byte) (jsonDocRef, bool, error) {
	bucket, ok := jsonSlabBucketFor(len(payload), s.pf.pageSize)
	if !ok {
		return jsonDocRef{}, false, nil
	}
	// Existing partial page?
	for id := s.head(bucket); validPageID(id); {
		p, err := s.pf.readPage(id)
		if err != nil {
			return jsonDocRef{}, false, err
		}
		hdr, err := readJSONSlabHeader(p)
		if err != nil {
			return jsonDocRef{}, false, err
		}
		if hdr.bucket != bucket {
			return jsonDocRef{}, false, fmt.Errorf("JSON slab page %d bucket %d, want %d", id, hdr.bucket, bucket)
		}
		slot := s.firstFreeSlot(p, bucket)
		if slot < 0 {
			// Stale partial entry (should not happen); drop it from the list.
			if err := s.unlinkPartial(p, hdr); err != nil {
				return jsonDocRef{}, false, err
			}
			id = hdr.next
			continue
		}
		if err := writeJSONSlabBlock(p, bucket, slot, docID, payload); err != nil {
			return jsonDocRef{}, false, err
		}
		hdr.used++
		if hdr.used == jsonSlabSlots(s.pf.pageSize, bucket) {
			if err := s.unlinkPartial(p, hdr); err != nil {
				return jsonDocRef{}, false, err
			}
		} else {
			setJSONSlabHeader(p, hdr)
		}
		if err := s.pf.writePageDirty(id, p); err != nil {
			return jsonDocRef{}, false, err
		}
		return jsonDocRef{chunkRoot: id, version: 1, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload), slab: true, slot: uint32(slot)}, true, nil
	}
	// New page.
	id, p, err := s.pf.allocatePage()
	if err != nil {
		return jsonDocRef{}, false, err
	}
	if err := initJSONSlabPage(p, bucket); err != nil {
		_ = s.pf.freeJSONDoc(id)
		return jsonDocRef{}, false, err
	}
	if err := writeJSONSlabBlock(p, bucket, 0, docID, payload); err != nil {
		return jsonDocRef{}, false, err
	}
	hdr := jsonSlabHeader{bucket: bucket, used: 1}
	setJSONSlabHeader(p, hdr)
	if hdr.used < jsonSlabSlots(s.pf.pageSize, bucket) {
		if err := s.insertPartial(p, bucket); err != nil {
			return jsonDocRef{}, false, err
		}
	}
	if err := s.pf.writePageDirty(id, p); err != nil {
		return jsonDocRef{}, false, err
	}
	return jsonDocRef{chunkRoot: id, version: 1, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload), slab: true, slot: 0}, true, nil
}

// freeSlab clears one block; empty pages leave the partial list and are
// released to the free bitmap.
func (s *jsonSlabAllocator) freeSlab(ref jsonDocRef) error {
	if !validPageID(ref.chunkRoot) {
		return nil
	}
	p, err := s.pf.readPage(ref.chunkRoot)
	if err != nil {
		return err
	}
	hdr, err := readJSONSlabHeader(p)
	if err != nil {
		return err
	}
	slots := jsonSlabSlots(s.pf.pageSize, hdr.bucket)
	if int(ref.slot) >= slots {
		return fmt.Errorf("JSON slab slot %d out of range", ref.slot)
	}
	off := jsonSlabBlockOffset(s.pf.pageSize, hdr.bucket, int(ref.slot))
	putU64(p, off, 0)
	putU32(p, off+8, 0)
	wasFull := hdr.used == slots
	hdr.used--
	if hdr.used == 0 {
		if !wasFull {
			if err := s.unlinkPartial(p, hdr); err != nil {
				return err
			}
		}
		s.pf.releasePages([]uint64{ref.chunkRoot})
		return nil
	}
	if wasFull {
		setJSONSlabHeader(p, hdr)
		if err := s.insertPartial(p, hdr.bucket); err != nil {
			return err
		}
		return s.pf.writePageDirty(ref.chunkRoot, p)
	}
	setJSONSlabHeader(p, hdr)
	return s.pf.writePageDirty(ref.chunkRoot, p)
}
