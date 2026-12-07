// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"sort"
)

// The free page bitmap mirrors nemo::storage::DiskManager's NFR1 chain:
//
//	payload[0:4]   magic "NFR1"
//	payload[4:8]   chunk length (u32)
//	payload[8:16]  next page id (u64)
//	payload[16:24] total pages (u64, repeated on every chunk)
//	payload[24:32] byte offset of this chunk in the bitmap (u64)
//	payload[32:]   bitmap bytes
//
// Page type is PageFreeSpace and header version is 1. Bit N marks page N free;
// page 0 is never free, and bitmap pages themselves are never marked free.
var freeBitmapMagic = [4]byte{'N', 'F', 'R', '1'}

const freeBitmapHeaderSize = 32

// freeBitmapBitsPerPage is the number of page ids one bitmap page can track.
func freeBitmapBitsPerPage() uint64 {
	return uint64(pageSize-pageHeaderSize-freeBitmapHeaderSize) * 8
}

// initFreePages loads the free page stack from disk. It is called once from
// openPagedFile before any allocation.
func (pf *PagedFile) initFreePages() error {
	pf.freePages = nil
	pf.freeSet = make(map[uint64]bool)
	root := pf.header.FreePageRoot
	if root == 0 {
		return nil
	}

	var pages []Page
	seen := map[uint64]bool{}
	for id := root; validPageID(id); {
		if id == 0 || seen[id] {
			return fmt.Errorf("cyclic free page bitmap chain at %d", id)
		}
		seen[id] = true
		p, err := pf.readPage(id)
		if err != nil {
			return fmt.Errorf("read free bitmap page %d: %w", id, err)
		}
		h := p.header()
		if h.PageID != id || h.PageType != PageFreeSpace {
			return fmt.Errorf("invalid free bitmap page %d", id)
		}
		payload := p.payload()
		if len(payload) < freeBitmapHeaderSize || string(payload[:4]) != string(freeBitmapMagic[:]) {
			return fmt.Errorf("bad free bitmap magic at page %d", id)
		}
		chunk := getU32(payload, 4)
		if uint64(chunk) > uint64(len(payload)-freeBitmapHeaderSize) {
			return fmt.Errorf("bad free bitmap chunk size at page %d", id)
		}
		pages = append(pages, p)
		id = getU64(payload, 8)
	}
	if len(pages) == 0 {
		return nil
	}

	total := getU64(pages[0].payload(), 16)
	if total == 0 || total > pf.header.NextPageID {
		return fmt.Errorf("invalid free bitmap page count %d", total)
	}
	bitmap := make([]byte, (total+7)/8)
	copied := uint64(0)
	for _, p := range pages {
		payload := p.payload()
		chunk := uint64(getU32(payload, 4))
		start := getU64(payload, 24)
		if start != copied || uint64(getU64(payload, 16)) != total || chunk > uint64(len(bitmap))-copied {
			return fmt.Errorf("inconsistent free bitmap chunk")
		}
		copy(bitmap[start:], payload[freeBitmapHeaderSize:freeBitmapHeaderSize+int(chunk)])
		copied += chunk
	}
	if copied != uint64(len(bitmap)) {
		return fmt.Errorf("incomplete free bitmap")
	}

	for id := uint64(1); id < total; id++ {
		if bitmap[id/8]&(1<<(id%8)) == 0 {
			continue
		}
		if seen[id] {
			return fmt.Errorf("free bitmap marks metadata page %d free", id)
		}
		pf.pushFree(id)
	}
	return nil
}

func (pf *PagedFile) pushFree(id uint64) {
	if id == 0 || pf.freeSet[id] {
		return
	}
	pf.freeSet[id] = true
	pf.freePages = append(pf.freePages, id)
	// The page is still on disk until reuse overwrites it, but no reader
	// should observe the old chain through the cache after it is freed.
	pf.cache.drop(id)
}

// releasePage returns a page to the free set. Metadata pages and page 0 are
// rejected, matching legacy disk manager::deallocate_page.
func (pf *PagedFile) releasePage(id uint64) error {
	if id == 0 {
		return fmt.Errorf("cannot free page 0")
	}
	p, err := pf.readPage(id)
	if err != nil {
		return err
	}
	if p.header().PageType == PageFreeSpace {
		return fmt.Errorf("cannot free bitmap page %d", id)
	}
	pf.pushFree(id)
	return nil
}

// releasePages releases a chain of table/metadata pages.
func (pf *PagedFile) releasePages(ids []uint64) {
	for _, id := range ids {
		if id == 0 || pf.freeSet[id] {
			continue
		}
		p, err := pf.readPage(id)
		if err != nil || p.header().PageType == PageFreeSpace {
			continue
		}
		pf.pushFree(id)
	}
}

// tablePageIDs walks a table page chain and returns every page id in it.
func (pf *PagedFile) tablePageIDs(root uint64) []uint64 {
	var ids []uint64
	seen := map[uint64]bool{}
	for id := root; validPageID(id); {
		if seen[id] {
			break
		}
		seen[id] = true
		p, err := pf.readPage(id)
		if err != nil || p.header().PageType != PageTable {
			break
		}
		ids = append(ids, id)
		id = asTablePage(p).next()
	}
	return ids
}

// releaseTableChain marks every page of a table's chain reusable. It is used
// by DROP TABLE and TRUNCATE, whose old pages would otherwise leak forever.
func (pf *PagedFile) releaseTableChain(root uint64) {
	pf.releasePages(pf.tablePageIDs(root))
}

func pageIDs(pages []Page) []uint64 {
	ids := make([]uint64, 0, len(pages))
	for _, p := range pages {
		ids = append(ids, p.header().PageID)
	}
	return ids
}

// allocatePage reuses a freed page when one is available; otherwise it extends
// the file, matching legacy disk manager::allocate_page.
func (pf *PagedFile) allocatePage() (uint64, Page, error) {
	for len(pf.freePages) > 0 {
		id := pf.freePages[len(pf.freePages)-1]
		pf.freePages = pf.freePages[:len(pf.freePages)-1]
		delete(pf.freeSet, id)
		return id, newPage(id), nil
	}
	id := pf.header.NextPageID
	pf.header.NextPageID++
	p := newPage(id)
	if err := pf.writePage(id, p); err != nil {
		return 0, nil, err
	}
	return id, p, nil
}

// bitmapPageIDs returns the current bitmap chain page ids.
func (pf *PagedFile) bitmapPageIDs() []uint64 {
	var ids []uint64
	seen := map[uint64]bool{}
	for id := pf.header.FreePageRoot; validPageID(id); {
		if seen[id] {
			break
		}
		seen[id] = true
		ids = append(ids, id)
		p, err := pf.readPage(id)
		if err != nil {
			break
		}
		id = getU64(p.payload(), 8)
	}
	return ids
}

// persistFreeBitmap writes the NFR1 chain. It must run inside the same WAL
// transaction as the page writes it describes, so a crash leaves the bitmap
// and the data pages consistent after recovery.
func (pf *PagedFile) persistFreeBitmap() error {
	total := pf.header.NextPageID
	if total == 0 {
		total = 1
	}
	bitsPerPage := freeBitmapBitsPerPage()
	needed := (total + bitsPerPage - 1) / bitsPerPage
	ids := pf.bitmapPageIDs()
	for uint64(len(ids)) < needed {
		id, _, err := pf.allocatePage()
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	// Bitmap pages are metadata: never mark them free and never reuse one that
	// is already part of the chain.
	bitmapPageSet := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		bitmapPageSet[id] = true
	}

	bitmap := make([]byte, (total+7)/8)
	for id := range pf.freeSet {
		if id > 0 && id < total && !bitmapPageSet[id] {
			bitmap[id/8] |= 1 << (id % 8)
		}
	}
	for _, id := range ids {
		if id < total {
			bitmap[id/8] &^= 1 << (id % 8)
		}
	}
	if len(ids) == 0 {
		return fmt.Errorf("no free bitmap pages")
	}
	pf.header.FreePageRoot = ids[0]

	chunkCap := int(bitsPerPage / 8)
	offset := 0
	for i, id := range ids {
		chunk := chunkCap
		if chunk > len(bitmap)-offset {
			chunk = len(bitmap) - offset
		}
		p := newPage(id)
		// Preserve the on-disk LSN for an existing bitmap page. The checksum
		// is computed over the LSN, so dropping it to zero would make every
		// no-op flush look like a dirty page and defeat writePageDirty.
		if old, err := pf.readPage(id); err == nil && old.header().PageType == PageFreeSpace {
			h := p.header()
			h.LSN = old.header().LSN
			p.setHeader(h)
		}
		payload := p.payload()
		copy(payload[:4], freeBitmapMagic[:])
		putU32(payload, 4, uint32(chunk))
		next := invalidPageID
		if i+1 < len(ids) {
			next = ids[i+1]
		}
		putU64(payload, 8, next)
		putU64(payload, 16, total)
		putU64(payload, 24, uint64(offset))
		copy(payload[freeBitmapHeaderSize:], bitmap[offset:offset+chunk])
		h := p.header()
		h.PageType = PageFreeSpace
		h.HeaderVersion = 1
		h.PayloadSize = uint32(freeBitmapHeaderSize + chunk)
		p.setHeader(h)
		if err := pf.writePageDirty(id, p); err != nil {
			return err
		}
		offset += chunk
	}
	return nil
}

// freePageCount is used by tests and diagnostics.
func (pf *PagedFile) freePageCount() int { return len(pf.freePages) }

// sortedFreePages returns the free set in stable order for assertions.
func (pf *PagedFile) sortedFreePages() []uint64 {
	out := append([]uint64(nil), pf.freePages...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
