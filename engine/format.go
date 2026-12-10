// SPDX-License-Identifier: MIT

package engine

// Binary-format primitives mirroring nemo::storage.
//
// Layout facts taken from the legacy implementation:
//   - all multi-byte integers are little endian
//   - page size is 8192 bytes (core::DEFAULT_PAGE_SIZE)
//   - page 0 is a 128-byte DatabaseHeader, not a regular PageHeader
//   - checksums are CRC32C (Castagnoli) with the checksum field zeroed

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"time"
)

const (
	// pageSize is the default/NEMO page size. Each PagedFile records its own
	// size in the header (data.nm stays 8192; json.nm defaults to 2048).
	pageSize       = 8192
	pageHeaderSize = 36
	dbHeaderSize   = 128
	invalidPageID  = ^uint64(0) // nemo::PageID::invalid_value()
)

func validPageID(id uint64) bool { return id != 0 && id != invalidPageID }

var magicBytes = [8]byte{'N', 'E', 'M', 'O', 'D', 'B', 0, 0}

func putU16(b []byte, off int, v uint16) { binary.LittleEndian.PutUint16(b[off:], v) }
func putU32(b []byte, off int, v uint32) { binary.LittleEndian.PutUint32(b[off:], v) }
func putU64(b []byte, off int, v uint64) { binary.LittleEndian.PutUint64(b[off:], v) }
func getU16(b []byte, off int) uint16    { return binary.LittleEndian.Uint16(b[off:]) }
func getU32(b []byte, off int) uint32    { return binary.LittleEndian.Uint32(b[off:]) }
func getU64(b []byte, off int) uint64    { return binary.LittleEndian.Uint64(b[off:]) }

var crc32cTable [256]uint32

func init() {
	for i := uint32(0); i < 256; i++ {
		c := i
		for j := 0; j < 8; j++ {
			if c&1 != 0 {
				c = 0x82f63b78 ^ (c >> 1)
			} else {
				c >>= 1
			}
		}
		crc32cTable[i] = c
	}
}

func calculateChecksum(data []byte) uint32 {
	crc := uint32(0xffffffff)
	for _, b := range data {
		crc = crc32cTable[byte(crc^uint32(b))] ^ (crc >> 8)
	}
	return crc ^ 0xffffffff
}

// PageType mirrors nemo::storage::PageType.
type PageType uint8

const (
	PageInvalid   PageType = 0
	PageMetadata  PageType = 1
	PageTable     PageType = 2
	PageIndex     PageType = 3
	PageFreeSpace PageType = 4
	PageOverflow  PageType = 5
	PageInternal  PageType = 6
)

// DatabaseHeader mirrors nemo::storage::DatabaseHeader (128 bytes).
type DatabaseHeader struct {
	Magic             [8]byte
	FormatVersion     uint32
	PageSize          uint32
	DatabaseID        [16]byte
	CreationTimestamp uint64
	CatalogRootPage   uint64
	MetadataRootPage  uint64
	FreePageRoot      uint64
	NextPageID        uint64
	Flags             uint64
	Checksum          uint32
	CheckpointLSN     uint64
	// CommitTS / PublishTS occupy previously unused header bytes (92..107).
	// Persisting the MVCC watermark lets version chains survive reopen.
	CommitTS  uint64
	PublishTS uint64
	// VersionLogRoot points at the persistent MVCC version chain.
	VersionLogRoot uint64
	// ContentVersion advances once per committed mutation, not on checkpoint.
	ContentVersion uint64
}

const headerFlagErrorLogDisabled uint64 = 1 << 0

func newDatabaseHeader(size int) DatabaseHeader {
	h := DatabaseHeader{
		Magic:             magicBytes,
		FormatVersion:     2,
		PageSize:          uint32(size),
		CreationTimestamp: uint64(time.Now().Unix()),
		NextPageID:        1,
	}
	_, _ = rand.Read(h.DatabaseID[:])
	return h
}

func (h DatabaseHeader) serialize(b []byte) {
	copy(b[0:8], h.Magic[:])
	putU32(b, 8, h.FormatVersion)
	putU32(b, 12, h.PageSize)
	copy(b[16:32], h.DatabaseID[:])
	putU64(b, 32, h.CreationTimestamp)
	putU64(b, 40, h.CatalogRootPage)
	putU64(b, 48, h.FreePageRoot)
	putU64(b, 56, h.NextPageID)
	putU64(b, 64, h.Flags)
	putU32(b, 72, h.Checksum)
	putU64(b, 76, h.CheckpointLSN)
	putU64(b, 84, h.MetadataRootPage)
	putU64(b, 92, h.CommitTS)
	putU64(b, 100, h.PublishTS)
	putU64(b, 108, h.VersionLogRoot)
	putU64(b, 116, h.ContentVersion)
}

func (h *DatabaseHeader) deserialize(b []byte) error {
	copy(h.Magic[:], b[0:8])
	if h.Magic != magicBytes {
		return fmt.Errorf("invalid database magic")
	}
	h.FormatVersion = getU32(b, 8)
	h.PageSize = getU32(b, 12)
	if h.FormatVersion != 2 {
		return fmt.Errorf("unsupported format version %d", h.FormatVersion)
	}
	if h.PageSize < 512 || h.PageSize > 65536 {
		return fmt.Errorf("unsupported page size %d", h.PageSize)
	}
	copy(h.DatabaseID[:], b[16:32])
	h.CreationTimestamp = getU64(b, 32)
	h.CatalogRootPage = getU64(b, 40)
	h.FreePageRoot = getU64(b, 48)
	h.NextPageID = getU64(b, 56)
	h.Flags = getU64(b, 64)
	h.Checksum = getU32(b, 72)
	h.CheckpointLSN = getU64(b, 76)
	if len(b) >= 92 {
		h.MetadataRootPage = getU64(b, 84)
	}
	if len(b) >= 108 {
		h.CommitTS = getU64(b, 92)
		h.PublishTS = getU64(b, 100)
	}
	if len(b) >= 116 {
		h.VersionLogRoot = getU64(b, 108)
	}
	if len(b) >= 124 {
		h.ContentVersion = getU64(b, 116)
	}
	if h.FormatVersion == 1 {
		// legacy format upgrades v1 in memory: metadata root was stored in catalog_root_page.
		h.MetadataRootPage = h.CatalogRootPage
		h.CatalogRootPage = 0
		h.FormatVersion = 2
	}
	return nil
}

// PageHeader mirrors nemo::storage::PageHeader (36 bytes).
type PageHeader struct {
	PageID        uint64
	PageType      PageType
	Flags         uint8
	HeaderVersion uint16
	LSN           uint64
	Generation    uint64
	PayloadSize   uint32
	Checksum      uint32
}

func (h PageHeader) serialize(b []byte) {
	putU64(b, 0, h.PageID)
	b[8] = byte(h.PageType)
	b[9] = h.Flags
	putU16(b, 10, h.HeaderVersion)
	putU64(b, 12, h.LSN)
	putU64(b, 20, h.Generation)
	putU32(b, 28, h.PayloadSize)
	putU32(b, 32, h.Checksum)
}

func (h *PageHeader) deserialize(b []byte) {
	h.PageID = getU64(b, 0)
	h.PageType = PageType(b[8])
	h.Flags = b[9]
	h.HeaderVersion = getU16(b, 10)
	h.LSN = getU64(b, 12)
	h.Generation = getU64(b, 20)
	h.PayloadSize = getU32(b, 28)
	h.Checksum = getU32(b, 32)
}

// Page is one 8192-byte disk page.
type Page []byte

func newPage(id uint64) Page { return newPageSized(id, pageSize) }

func newPageSized(id uint64, size int) Page {
	p := make(Page, size)
	var h PageHeader
	h.PageID = id
	h.PageType = PageInvalid
	h.serialize(p)
	return p
}

func (p Page) header() PageHeader {
	var h PageHeader
	h.deserialize(p)
	return h
}

func (p Page) setHeader(h PageHeader) {
	h.serialize(p)
}

func (p Page) payload() []byte { return p[pageHeaderSize:] }

func (p Page) seal() {
	h := p.header()
	h.Checksum = 0
	p.setHeader(h)
	h.Checksum = calculateChecksum(p)
	p.setHeader(h)
}

// pageWriteHook logs a page image before the page is written to data.nm.
// It returns the WAL LSN that must be stamped into the page header.
type pageWriteHook func(id uint64, before, after Page) (uint64, error)

// PagedFile owns data.nm. Pages are read/written by absolute page number.
type PagedFile struct {
	path     string
	file     *os.File
	header   DatabaseHeader
	walHook  pageWriteHook
	readOnly bool
	pageSize int
	// freePages/freeSet track reusable page ids from the NFR1 bitmap chain.
	// They are rebuilt from disk on open and persisted on every flush.
	freePages []uint64
	freeSet   map[uint64]bool
	// cache is a write-through LRU of sealed page images. It removes redundant
	// ReadAt + CRC work but deliberately does not change the engine's memory
	// model: Table.Rows is still fully resident.
	cache *pageCache
}

// CacheStats reports the read-through cache counters.
func (pf *PagedFile) CacheStats() pageCacheStats { return pf.cache.snapshot() }

// ResetCacheStats clears the cache counters, used to measure an operation.
func (pf *PagedFile) ResetCacheStats() { pf.cache.resetStats() }

func (pf *PagedFile) setWALHook(h pageWriteHook) { pf.walHook = h }

func (pf *PagedFile) newPage(id uint64) Page { return newPageSized(id, pf.pageSize) }

func createPagedFile(path string) (*PagedFile, error) {
	return createPagedFileSized(path, pageSize)
}

func createPagedFileSized(path string, size int) (*PagedFile, error) {
	if size < 512 || size > 65536 {
		return nil, fmt.Errorf("unsupported page size %d", size)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	pf := &PagedFile{path: path, file: f, pageSize: size, header: newDatabaseHeader(size), freeSet: make(map[uint64]bool), cache: newPageCache(0)}
	page0 := make(Page, size)
	pf.header.Checksum = 0
	pf.header.serialize(page0)
	pf.header.Checksum = calculateChecksum(page0[:dbHeaderSize])
	pf.header.serialize(page0)
	if err := pf.writePage(0, page0); err != nil {
		_ = f.Close()
		return nil, err
	}
	return pf, nil
}

// openPagedFileReadOnly opens an existing page file without write access. It
// is used by the JSON engine's read-only mode, where recovery/undo is refused.
func openPagedFileReadOnly(path string) (*PagedFile, error) {
	return openPagedFileMode(path, true)
}

func openPagedFile(path string) (*PagedFile, error) {
	return openPagedFileMode(path, false)
}

func openPagedFileMode(path string, readOnly bool) (*PagedFile, error) {
	size, err := readPageSizeHint(path)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Size()%int64(size) != 0 {
		return nil, fmt.Errorf("database file size is not page aligned")
	}
	flags := os.O_RDWR
	if readOnly {
		flags = os.O_RDONLY
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return nil, err
	}
	pf := &PagedFile{path: path, file: f, pageSize: size, readOnly: readOnly, freeSet: make(map[uint64]bool), cache: newPageCache(0)}
	page0 := make(Page, size)
	if _, err := pf.file.ReadAt(page0, 0); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := pf.header.deserialize(page0); err != nil {
		_ = f.Close()
		return nil, err
	}
	if int(pf.header.PageSize) != size {
		_ = f.Close()
		return nil, fmt.Errorf("page size mismatch: header %d, file %d", pf.header.PageSize, size)
	}
	stored := pf.header.Checksum
	pf.header.Checksum = 0
	pf.header.serialize(page0)
	actual := calculateChecksum(page0[:dbHeaderSize])
	if stored != actual {
		_ = f.Close()
		return nil, fmt.Errorf("database header checksum mismatch")
	}
	pf.header.Checksum = stored
	return pf, nil
}

// readPageSizeHint reads the header's PageSize field (offset 12) before the
// full first page can be sized.
func readPageSizeHint(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var buf [16]byte
	if _, err := io.ReadFull(f, buf[:]); err != nil {
		return 0, err
	}
	size := int(binary.LittleEndian.Uint32(buf[12:16]))
	if size < 512 || size > 65536 {
		return 0, fmt.Errorf("unsupported page size %d", size)
	}
	return size, nil
}

// readPageReadOnly returns a page that callers must not mutate. It avoids the
// defensive 8KB copy that readPage makes for every cache hit, which matters
// when rowAt decodes many rows from the same table page.
func (pf *PagedFile) readPageReadOnly(id uint64) (Page, error) {
	if p, ok := pf.cache.borrow(id); ok {
		return p, nil
	}
	return pf.readPage(id)
}

func (pf *PagedFile) readPage(id uint64) (Page, error) {
	// Page 0 has its own checksum domain (128-byte DatabaseHeader), so it is
	// intentionally kept out of the cache.
	if id != 0 {
		if p, ok := pf.cache.get(id); ok {
			return p, nil
		}
	}
	p := make(Page, pf.pageSize)
	if _, err := pf.file.ReadAt(p, int64(id)*int64(pf.pageSize)); err != nil {
		return nil, err
	}
	pf.cache.mu.Lock()
	pf.cache.stats.ReadAt++
	pf.cache.mu.Unlock()
	if id != 0 {
		h := p.header()
		stored := h.Checksum
		h.Checksum = 0
		p.setHeader(h)
		actual := calculateChecksum(p)
		pf.cache.mu.Lock()
		pf.cache.stats.CRC++
		pf.cache.mu.Unlock()
		if stored != actual {
			return nil, fmt.Errorf("page %d checksum mismatch", id)
		}
		h.Checksum = stored
		p.setHeader(h)
		pf.cache.put(id, p)
	}
	return p, nil
}

// pageBeforeImage mirrors DiskManager::write_page_impl: read the current on-disk
// page, or synthesize the invalid empty page legacy layout uses when extending the file.
func (pf *PagedFile) pageBeforeImage(id uint64) (Page, error) {
	if id != 0 {
		if p, ok := pf.cache.peek(id); ok {
			return p, nil
		}
	}
	p := make(Page, pf.pageSize)
	off := int64(id) * int64(pf.pageSize)
	n, err := pf.file.ReadAt(p, off)
	if err != nil && err != io.EOF {
		return nil, err
	}
	pf.cache.mu.Lock()
	pf.cache.stats.ReadAt++
	pf.cache.mu.Unlock()
	if n == pf.pageSize {
		return p, nil
	}
	if n > 0 {
		return nil, fmt.Errorf("partial page %d on disk", id)
	}
	if id == 0 {
		return p, nil
	}
	before := newPageSized(id, pf.pageSize)
	h := before.header()
	h.PageType = PageInvalid
	before.setHeader(h)
	h.Checksum = calculateChecksum(before)
	before.setHeader(h)
	return before, nil
}

func (pf *PagedFile) writePage(id uint64, p Page) error {
	if pf.readOnly {
		return fmt.Errorf("page file is read-only")
	}
	if pf.walHook != nil {
		before, err := pf.pageBeforeImage(id)
		if err != nil {
			return err
		}
		lsn, err := pf.walHook(id, before, p)
		if err != nil {
			return err
		}
		if id != 0 && lsn != 0 {
			h := p.header()
			h.LSN = lsn
			p.setHeader(h)
		}
	}
	if id != 0 {
		p.seal()
	}
	_, err := pf.file.WriteAt(p, int64(id)*int64(pf.pageSize))
	if err == nil {
		pf.cache.mu.Lock()
		pf.cache.stats.WriteAt++
		pf.cache.mu.Unlock()
		if id != 0 {
			pf.cache.put(id, p)
		}
	}
	return err
}

// writePageDirty skips the write entirely when the page image already matches
// the on-disk bytes. persistPages rewrites every table on each commit, so most
// pages are byte-identical; skipping them removes the largest source of WAL
// write amplification without changing a single byte of the disk format.
//
// The comparison uses the sealed image (with its checksum) because that is
// exactly what a reader would see. The page LSN is excluded: it is assigned by
// the WAL hook only after this decision, and redo already treats a higher LSN
// on disk as "already applied".
func (pf *PagedFile) writePageDirty(id uint64, p Page) error {
	if id == 0 {
		return pf.writePage(id, p)
	}
	sealed := append(Page(nil), p...)
	sealed.seal()
	before, err := pf.pageBeforeImage(id)
	if err != nil {
		return err
	}
	if pageImageEqual(before, sealed) {
		return nil
	}
	return pf.writePage(id, p)
}

func pageImageEqual(a, b Page) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		// PageHeader.LSN occupies bytes 12..20 and is set by the WAL hook
		// after the dirty check, so it is intentionally ignored here.
		if i >= 12 && i < 20 {
			continue
		}
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// writeRecoveryPage bypasses WAL and sealing; recovery has already stamped
// the page LSN and checksum into the after image.
func (pf *PagedFile) writeRecoveryPage(id uint64, p Page) error {
	_, err := pf.file.WriteAt(p, int64(id)*int64(pf.pageSize))
	if err == nil {
		pf.cache.mu.Lock()
		pf.cache.stats.WriteAt++
		pf.cache.mu.Unlock()
		if id != 0 {
			pf.cache.put(id, p)
		}
	}
	return err
}

func (pf *PagedFile) reloadHeader() error {
	p, err := pf.readPage(0)
	if err != nil {
		return err
	}
	var h DatabaseHeader
	if err := h.deserialize(p); err != nil {
		return err
	}
	stored := h.Checksum
	h.Checksum = 0
	h.serialize(p)
	actual := calculateChecksum(p[:dbHeaderSize])
	if stored != actual {
		return fmt.Errorf("database header checksum mismatch after recovery")
	}
	h.Checksum = stored
	if h.FormatVersion == 1 {
		h.MetadataRootPage = h.CatalogRootPage
		h.CatalogRootPage = 0
		h.FormatVersion = 2
	}
	pf.header = h
	return nil
}

func (pf *PagedFile) flushHeader() error {
	page0, err := pf.readPage(0)
	if err != nil {
		return err
	}
	before := append(Page(nil), page0...)
	pf.header.Checksum = 0
	pf.header.serialize(page0)
	pf.header.Checksum = calculateChecksum(page0[:dbHeaderSize])
	pf.header.serialize(page0)

	// Page 0 is replayed in WAL order by the legacy reference implementation.
	// Logging its before/after image closes the 8 KB in-place write window
	// that otherwise left the database header torn after a crash.
	if pf.walHook != nil {
		if _, err := pf.walHook(0, before, page0); err != nil {
			return err
		}
	}
	if _, err := pf.file.WriteAt(page0, 0); err != nil {
		return err
	}
	return pf.file.Sync()
}

func (pf *PagedFile) close() error {
	// The final header write must not append to a WAL that the owner may have
	// already closed; checkpointLocked has already logged the header image.
	pf.setWALHook(nil)
	if pf.readOnly {
		return pf.file.Close()
	}
	if err := pf.flushHeader(); err != nil {
		_ = pf.file.Close()
		return err
	}
	return pf.file.Close()
}
