// SPDX-License-Identifier: MIT

package engine

// JSON engine assembly (P1): json.nm page file + J*.wal redo + collection
// catalog + minimal document CRUD. No MVCC/transactions: each write is one
// committed redo group (single-document atomicity), matches docs/json-engine.md.

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var jsonCatalogMagic = [4]byte{'J', 'S', 'C', '1'}

// errJSONCASMiss is internal: the expected version did not match.
var (
	errJSONCASMiss    = fmt.Errorf("json cas version mismatch")
	errJSONCASDecline = fmt.Errorf("json in-place patch declined")
)

const jsonCatalogVersion uint32 = 4

// jsonCollection is one JSON table: prototype text plus its document tree.
type jsonCollection struct {
	Name      string
	Prototype string
	NextDocID uint64
	DocRoot   uint64
	Indexes   []jsonIndex
	// SlabHeads maps a slab bucket size to the head of its partial-page list.
	SlabHeads map[uint32]uint64
	// dirtyDeletes counts removals since the last rebuild; used to decide
	// whether Close should compact the trees. Not persisted.
	dirtyDeletes int
}

// jsonEngine owns json.nm and its J-prefixed WAL.
type jsonEngine struct {
	dir         string
	pf          *PagedFile
	wal         *walManager
	walTxn      uint64
	nextTxn     uint64
	catalogRoot uint64
	// spaceID is the master-assigned id of this JSON space; page images
	// carry it so one WAL prefix can route back to the right file.
	spaceID     uint64
	collections map[string]*jsonCollection
	writeMu     sync.Mutex
	// retireMu guards activeReaders + the deferred page lists (see
	// engine_json_concurrent.go).
	retireMu      sync.Mutex
	activeReaders int
	// readMu gives readers a consistent view against writers (commits hold the
	// write side; it also covers the collections map and tree/page mutation).
	readMu       sync.RWMutex
	retiredDocs  []uint64
	retiredTrees []uint64
	readOnly     bool
	closed       bool
}

func jsonEnginePath(dir string) string { return filepath.Join(dir, "main.jb") }

// openJSONEngine opens (or creates) the JSON engine files under dir.
func openJSONEngine(dir string) (*jsonEngine, error) {
	return openJSONEngineWithPageSize(dir, jsonDefaultPageSize)
}

func openJSONEngineWithPageSize(dir string, pageSize int) (*jsonEngine, error) {
	return openJSONEngineAt(dir, jsonEnginePath(dir), filepath.Join(dir, "wal"), pageSize)
}

// openJSONEngineAt opens one JSON space file with its own WAL directory. A
// custom space gets wal/<json-id> so recovery never mixes space records.
func openJSONEngineAt(dir, path, walDir string, pageSize int) (*jsonEngine, error) {
	fresh := false
	if st, err := os.Stat(path); err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		fresh = true
	} else if st.Size() == 0 {
		fresh = true
	}
	var pf *PagedFile
	var err error
	if fresh {
		pf, err = createPagedFileSized(path, pageSize)
	} else {
		pf, err = openPagedFile(path)
	}
	if err != nil {
		return nil, err
	}
	if pf.pageSize%jsonSlabMinBucket != 0 {
		_ = pf.close()
		return nil, fmt.Errorf("JSON page size %d must be a multiple of %d", pf.pageSize, jsonSlabMinBucket)
	}
	configurePageCache(pf, "json")
	if !fresh {
		if err := recoverJSONEngine(pf, walDir); err != nil {
			_ = pf.close()
			return nil, err
		}
	}
	if err := pf.initFreePages(); err != nil {
		_ = pf.close()
		return nil, err
	}
	wm, err := newWALManager(walDir, walPrefixJSON)
	if err != nil {
		_ = pf.close()
		return nil, err
	}
	j := &jsonEngine{
		dir:         dir,
		pf:          pf,
		wal:         wm,
		nextTxn:     wm.maxTransactionID(),
		collections: make(map[string]*jsonCollection),
	}
	pf.setWALHook(j.logPageWrite)
	j.catalogRoot = pf.header.MetadataRootPage
	if j.catalogRoot != 0 {
		cols, err := j.loadCatalog()
		if err != nil {
			_ = j.Close()
			return nil, err
		}
		j.collections = cols
	}
	return j, nil
}

// openJSONEngineReadOnly opens json.nm without writing. Recovery needs page
// writes, so a database with non-empty J WAL must be opened writable once.
func openJSONEngineReadOnly(dir string) (*jsonEngine, error) {
	return openJSONEngineReadOnlyAt(dir, jsonEnginePath(dir), filepath.Join(dir, "wal"))
}

// openJSONEngineReadOnlyAt is the read-only variant for one space file.
func openJSONEngineReadOnlyAt(dir, path, walDir string) (*jsonEngine, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	if err := ensureJSONWALClean(walDir); err != nil {
		return nil, err
	}
	pf, err := openPagedFileReadOnly(path)
	if err != nil {
		return nil, err
	}
	configurePageCache(pf, "json")
	if err := pf.initFreePages(); err != nil {
		_ = pf.file.Close()
		return nil, err
	}
	j := &jsonEngine{
		dir:         dir,
		pf:          pf,
		readOnly:    true,
		collections: make(map[string]*jsonCollection),
	}
	j.catalogRoot = pf.header.MetadataRootPage
	if j.catalogRoot != 0 {
		cols, err := j.loadCatalog()
		if err != nil {
			_ = pf.file.Close()
			return nil, err
		}
		j.collections = cols
	}
	return j, nil
}

// ensureJSONWALClean rejects read-only opens when commits may still need replay.
func ensureJSONWALClean(walDir string) error {
	if _, err := os.ReadDir(walDir); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	records, _, _, err := readWALRecordsFor(walDir, walPrefixJSON)
	if err != nil {
		return fmt.Errorf("JSON WAL needs recovery: %w", err)
	}
	if len(records) > 0 {
		return fmt.Errorf("JSON WAL has %d record(s); open the database writable once to recover before using read-only mode", len(records))
	}
	return nil
}

// Close checkpoints (header + free bitmap already persisted per commit) and
// removes the J segments, leaving json.nm as the complete database.
func (j *jsonEngine) Close() error {
	if j.closed {
		return nil
	}
	if err := j.compactOnClose(); err != nil {
		return err
	}
	j.closed = true
	// 先把延迟回收的页归入空闲位图，否则重开后这些页不可复用。
	j.flushRetiredForce()
	if err := j.pf.persistFreeBitmap(); err != nil {
		_ = j.pf.file.Close()
		return err
	}
	j.pf.setWALHook(nil)
	if err := j.pf.flushHeader(); err != nil {
		_ = j.pf.file.Close()
		return err
	}
	_ = j.wal.close()
	removeJSONSegments(filepath.Join(j.dir, "wal"))
	return j.pf.close()
}

// logPageWrite is the WAL hook for json.nm page images.
func (j *jsonEngine) logPageWrite(id uint64, before, after Page) (uint64, error) {
	payload := makePageImagePayload(j.spaceImageID(), id, before, after)
	return j.wal.appendBatched(walTypePageWrite, j.walTxn, payload)
}

// commit runs one atomic write group: begin → fn → free bitmap → header →
// commit record. A failed fn aborts the group (earlier page writes are redone
// only if a commit record exists, so the group is invisible after recovery).
func (j *jsonEngine) commit(fn func() error) error {
	if j.readOnly {
		return fmt.Errorf("JSON engine is read-only")
	}
	if j.closed {
		return fmt.Errorf("JSON engine is closed")
	}
	j.readMu.Lock()
	defer j.readMu.Unlock()
	// 写操作串行化：CAS 的"读版本→写文档"必须是一个不可插队的过程。
	j.writeMu.Lock()
	defer j.writeMu.Unlock()
	// 上一批被替换/删除的页在无读者时才真正回收。
	if err := j.tryFlushRetired(); err != nil {
		return err
	}
	j.nextTxn++
	txn := j.nextTxn
	if _, err := j.wal.appendBatched(walTypeTxnBegin, txn, nil); err != nil {
		return err
	}
	old := j.walTxn
	j.walTxn = txn
	err := fn()
	if err == nil {
		err = j.pf.persistFreeBitmap()
	}
	if err == nil {
		err = j.pf.flushHeader()
	}
	j.walTxn = old
	if err != nil {
		_, _ = j.wal.appendBatched(walTypeTxnAbort, txn, nil)
		_ = j.wal.flushPending()
		return err
	}
	if _, err := j.wal.appendBatched(walTypeTxnCommit, txn, nil); err != nil {
		return err
	}
	// 组提交：整组记录一次 fsync，页图与 commit 顺序由文件追加顺序保证。
	if err := j.wal.flushPending(); err != nil {
		return err
	}
	// 提交前已 flushHeader（数据文件整体 fsync），旧段内容已由数据文件承载，
	// 直接删掉已关闭的段，避免长会话累积 J*.wal。
	_ = j.wal.truncateCheckpointed()
	return nil
}

// ---- catalog --------------------------------------------------------------

func encodeJSONCatalog(cols map[string]*jsonCollection) ([]byte, error) {
	w := &binWriter{}
	w.u32(jsonCatalogVersion)
	names := sortedKeys(cols)
	w.u32(uint32(len(names)))
	for _, name := range names {
		c := cols[name]
		w.str(c.Name)
		w.str(c.Prototype)
		w.u64(c.NextDocID)
		w.u64(c.DocRoot)
		w.u32(uint32(len(c.Indexes)))
		for _, idx := range c.Indexes {
			w.str(idx.Name)
			w.str(idx.Path)
			w.u64(idx.Root)
			if idx.Unique {
				w.u8(1)
			} else {
				w.u8(0)
			}
		}
		buckets := make([]uint32, 0, len(c.SlabHeads))
		for bucket := range c.SlabHeads {
			buckets = append(buckets, bucket)
		}
		sort.Slice(buckets, func(i, j int) bool { return buckets[i] < buckets[j] })
		w.u32(uint32(len(buckets)))
		for _, bucket := range buckets {
			w.u32(bucket)
			w.u64(c.SlabHeads[bucket])
		}
	}
	return w.b, nil
}

func decodeJSONCatalog(data []byte) (map[string]*jsonCollection, error) {
	r := &binReader{b: data}
	version := r.u32()
	if version != 1 && version != 2 && version != jsonCatalogVersion {
		return nil, fmt.Errorf("unsupported JSON catalog version %d", version)
	}
	count := r.u32()
	// A catalog entry takes at least a few bytes; bound counts by the payload
	// size so a corrupt header cannot force a huge allocation or loop.
	if count > uint32(len(data)) {
		return nil, fmt.Errorf("JSON catalog collection count %d exceeds payload", count)
	}
	cols := make(map[string]*jsonCollection, count)
	for i := uint32(0); i < count; i++ {
		c := &jsonCollection{}
		var err error
		if c.Name, err = r.str(); err != nil {
			return nil, err
		}
		if c.Prototype, err = r.str(); err != nil {
			return nil, err
		}
		c.NextDocID = r.u64()
		c.DocRoot = r.u64()
		if version >= 2 {
			idxCount := r.u32()
			if idxCount > uint32(len(data)) {
				return nil, fmt.Errorf("JSON catalog index count %d exceeds payload", idxCount)
			}
			for i := uint32(0); i < idxCount; i++ {
				var idx jsonIndex
				if idx.Name, err = r.str(); err != nil {
					return nil, err
				}
				if idx.Path, err = r.str(); err != nil {
					return nil, err
				}
				idx.Root = r.u64()
				if version >= 3 {
					idx.Unique = r.u8() != 0
				}
				c.Indexes = append(c.Indexes, idx)
			}
		}
		if version >= 4 {
			bucketCount := int(r.u32())
			if bucketCount > len(data) {
				return nil, fmt.Errorf("JSON catalog bucket count %d exceeds payload", bucketCount)
			}
			c.SlabHeads = make(map[uint32]uint64, bucketCount)
			for i := 0; i < bucketCount; i++ {
				bucket := r.u32()
				c.SlabHeads[bucket] = r.u64()
			}
		}
		cols[c.Name] = c
	}
	if !r.empty() {
		return nil, fmt.Errorf("trailing bytes in JSON catalog")
	}
	return cols, nil
}

func (j *jsonEngine) loadCatalog() (map[string]*jsonCollection, error) {
	pages, err := j.pf.chainPages(j.catalogRoot, jsonCatalogMagic)
	if err != nil {
		return nil, err
	}
	data, err := readChainBytes(pages)
	if err != nil {
		return nil, err
	}
	return decodeJSONCatalog(data)
}

// persistCatalog rewrites the catalog chain inside the current write group.
func (j *jsonEngine) persistCatalog() error {
	data, err := encodeJSONCatalog(j.collections)
	if err != nil {
		return err
	}
	pages, err := writeChainBytes(j.pf, j.catalogRoot, jsonCatalogMagic, data)
	if err != nil {
		return err
	}
	for _, p := range pages {
		id := p.header().PageID
		if err := j.pf.writePageDirty(id, p); err != nil {
			return err
		}
	}
	if len(pages) > 0 {
		j.catalogRoot = pages[0].header().PageID
		j.pf.header.MetadataRootPage = j.catalogRoot
	}
	return nil
}

// ---- document keys --------------------------------------------------------

// jsonDocKey encodes a document id order-preservingly for the B+ tree.
func jsonDocKey(id uint64) string {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], id)
	return string(b[:])
}

func jsonKeyDocID(key string) (uint64, error) {
	if len(key) != 8 {
		return 0, fmt.Errorf("invalid JSON document key length %d", len(key))
	}
	return binary.BigEndian.Uint64([]byte(key)), nil
}

// ---- CRUD -----------------------------------------------------------------

func (j *jsonEngine) CreateCollection(name string, prototype []byte) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("JSON collection name is empty")
	}
	return j.commit(func() error {
		if _, exists := j.collections[name]; exists {
			return wrapError(ErrorAlreadyExists, ErrAlreadyExists, "JSON collection %q already exists", name)
		}
		j.collections[name] = &jsonCollection{Name: name, Prototype: string(prototype)}
		return j.persistCatalog()
	})
}

func (j *jsonEngine) DropCollection(name string) error {
	return j.commit(func() error {
		c, ok := j.collections[name]
		if !ok {
			return wrapError(ErrorNotFound, ErrNotFound, "JSON collection %q does not exist", name)
		}
		if err := j.forEachRef(c, func(_ uint64, ref jsonDocRef) error {
			return j.freeDocRef(c, ref)
		}); err != nil {
			return err
		}
		j.deferFreeTree(c.DocRoot)
		for _, idx := range c.Indexes {
			j.deferFreeTree(idx.Root)
		}
		delete(j.collections, name)
		return j.persistCatalog()
	})
}

// SetPrototype replaces a collection prototype (ALTER JSON TABLE).
func (j *jsonEngine) SetPrototype(name, prototype string) error {
	return j.commit(func() error {
		c, err := j.Collection(name)
		if err != nil {
			return err
		}
		c.Prototype = prototype
		return j.persistCatalog()
	})
}

func (j *jsonEngine) Collection(name string) (*jsonCollection, error) {
	c, ok := j.collections[name]
	if !ok {
		return nil, wrapError(ErrorNotFound, ErrNotFound, "JSON collection %q does not exist", name)
	}
	return c, nil
}

// writeDocument stores payload in a slab block when it fits, otherwise in a
// chunk chain. Compression keeps larger documents in chunk pages.
func (j *jsonEngine) writeDocument(c *jsonCollection, docID uint64, payload []byte) (jsonDocRef, error) {
	if compressJSONDoc(payload) == nil {
		alloc := newJSONSlabAllocator(j.pf, c.SlabHeads)
		if ref, handled, err := alloc.writeDocument(docID, payload); err != nil {
			return jsonDocRef{}, err
		} else if handled {
			c.SlabHeads = alloc.heads
			return ref, nil
		}
	}
	root, err := j.pf.writeJSONDoc(docID, payload)
	if err != nil {
		return jsonDocRef{}, err
	}
	return jsonDocRef{chunkRoot: root, version: 1, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload)}, nil
}

// freeDocRef releases a document: slab blocks are cleared immediately (the
// write group holds the read lock), chunk pages go through the deferred list.
func (j *jsonEngine) freeDocRef(c *jsonCollection, ref jsonDocRef) error {
	if ref.slab {
		alloc := newJSONSlabAllocator(j.pf, c.SlabHeads)
		if err := alloc.freeSlab(ref); err != nil {
			return err
		}
		c.SlabHeads = alloc.heads
		return nil
	}
	j.deferFreeDoc(ref.chunkRoot)
	return nil
}

// insertLocked stores one new document inside the caller's write group.
func (j *jsonEngine) insertLocked(c *jsonCollection, payload []byte) (uint64, error) {
	id := c.NextDocID
	if id == 0 {
		id = 1
	}
	c.NextDocID = id + 1
	var newDoc *jsonNode
	if len(c.Indexes) > 0 {
		var err error
		newDoc, err = decodeJSONDocument(payload)
		if err != nil {
			return 0, err
		}
		// 唯一约束在写入前检查，避免报错后文档已落树。
		if err := j.checkUniqueConflicts(c, id, newDoc); err != nil {
			return 0, err
		}
	}
	ref, err := j.writeDocument(c, id, payload)
	if err != nil {
		return 0, err
	}
	newRoot, err := j.pf.btreePutRaw(c.DocRoot, jsonDocKey(id), ref.encode(), true)
	if err != nil {
		_ = j.freeDocRef(c, ref)
		return 0, err
	}
	c.DocRoot = newRoot
	if len(c.Indexes) > 0 {
		if err := j.indexDocAdd(c, id, newDoc); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// replaceLocked upserts one document inside the caller's write group.
func (j *jsonEngine) replaceLocked(c *jsonCollection, id uint64, payload []byte, expectedVersion uint64) (uint64, bool, error) {
	oldRef, oldErr := j.lookupRef(c, id)
	if expectedVersion != 0 && (oldErr != nil || oldRef.version != expectedVersion) {
		return 0, false, nil
	}
	version := uint64(1)
	var oldDoc *jsonNode
	if oldErr == nil {
		version = oldRef.version + 1
		if len(c.Indexes) > 0 {
			oldPayload, err := j.pf.readJSONDoc(id, oldRef)
			if err != nil {
				return 0, false, err
			}
			if oldDoc, err = decodeJSONDocument(oldPayload); err != nil {
				return 0, false, err
			}
		}
	}
	var newDoc *jsonNode
	if len(c.Indexes) > 0 {
		var err error
		newDoc, err = decodeJSONDocument(payload)
		if err != nil {
			return 0, false, err
		}
		if err := j.checkUniqueConflicts(c, id, newDoc); err != nil {
			return 0, false, err
		}
	}
	ref, err := j.writeDocument(c, id, payload)
	if err != nil {
		return 0, false, err
	}
	ref.version = version
	newRoot, err := j.pf.btreePutRaw(c.DocRoot, jsonDocKey(id), ref.encode(), true)
	if err != nil {
		_ = j.freeDocRef(c, ref)
		return 0, false, err
	}
	c.DocRoot = newRoot
	if len(c.Indexes) > 0 {
		if oldDoc != nil {
			if err := j.indexDocRemove(c, id, oldDoc); err != nil {
				return 0, false, err
			}
		}
		if err := j.indexDocAdd(c, id, newDoc); err != nil {
			return 0, false, err
		}
	}
	if oldErr == nil {
		if err := j.freeDocRef(c, oldRef); err != nil {
			return 0, false, err
		}
	}
	return version, true, nil
}

// deleteLocked removes one document inside the caller's write group.
func (j *jsonEngine) deleteLocked(c *jsonCollection, id uint64, expectedVersion uint64) (bool, error) {
	ref, err := j.lookupRef(c, id)
	if err != nil {
		// 不存在的文档按"未删除"处理，批量删除不应因个别 id 失败。
		return false, nil
	}
	if expectedVersion != 0 && ref.version != expectedVersion {
		return false, nil
	}
	if len(c.Indexes) > 0 {
		payload, err := j.pf.readJSONDoc(id, ref)
		if err != nil {
			return false, err
		}
		doc, err := decodeJSONDocument(payload)
		if err != nil {
			return false, err
		}
		if err := j.indexDocRemove(c, id, doc); err != nil {
			return false, err
		}
	}
	newRoot, err := j.pf.btreeRemove(c.DocRoot, jsonDocKey(id), nil)
	if err != nil {
		return false, err
	}
	c.DocRoot = newRoot
	if err := j.freeDocRef(c, ref); err != nil {
		return false, err
	}
	c.dirtyDeletes++
	return true, nil
}

// NewDocument allocates an id and stores payload atomically.
func (j *jsonEngine) NewDocument(coll string, payload []byte) (uint64, error) {
	var id uint64
	err := j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		if id, err = j.insertLocked(c, payload); err != nil {
			return err
		}
		return j.persistCatalog()
	})
	return id, err
}

// InsertDocuments inserts many payloads in one write group (one WAL commit).
func (j *jsonEngine) InsertDocuments(coll string, payloads [][]byte) ([]uint64, error) {
	ids := make([]uint64, len(payloads))
	err := j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		for i, payload := range payloads {
			if ids[i], err = j.insertLocked(c, payload); err != nil {
				return err
			}
		}
		return j.persistCatalog()
	})
	return ids, err
}

// jsonDocUpdate is one document update in a batch.
type jsonDocUpdate struct {
	ID              uint64
	Sets            map[string]*jsonNode
	Document        *jsonNode
	ExpectedVersion uint64
}

// UpdateDocuments applies many updates in one write group.
func (j *jsonEngine) UpdateDocuments(coll string, updates []jsonDocUpdate) ([]bool, error) {
	applied := make([]bool, len(updates))
	err := j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		for i, up := range updates {
			if up.Document != nil {
				payload, err := encodeJSONDocument(up.Document)
				if err != nil {
					return err
				}
				ok := false
				if _, ok, err = j.replaceLocked(c, up.ID, payload, up.ExpectedVersion); err != nil {
					return err
				}
				applied[i] = ok
				continue
			}
			patched, declined, err := j.patchDocLocked(c, up.ID, up.Sets, up.ExpectedVersion)
			if err != nil {
				return err
			}
			if patched {
				applied[i] = true
				continue
			}
			if !declined {
				continue // CAS mismatch
			}
			ref, err := j.lookupRef(c, up.ID)
			if err != nil {
				return err
			}
			if up.ExpectedVersion != 0 && ref.version != up.ExpectedVersion {
				continue
			}
			payload, err := j.pf.readJSONDoc(up.ID, ref)
			if err != nil {
				return err
			}
			doc, err := decodeJSONDocument(payload)
			if err != nil {
				return err
			}
			for name, node := range up.Sets {
				setJSONField(doc, name, node)
			}
			newPayload, err := encodeJSONDocument(doc)
			if err != nil {
				return err
			}
			ok := false
			if _, ok, err = j.replaceLocked(c, up.ID, newPayload, up.ExpectedVersion); err != nil {
				return err
			}
			applied[i] = ok
		}
		return j.persistCatalog()
	})
	return applied, err
}

// DeleteDocuments deletes many ids in one write group.
func (j *jsonEngine) DeleteDocuments(coll string, ids []uint64, expectedVersion uint64) ([]bool, error) {
	deleted := make([]bool, len(ids))
	err := j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		for i, id := range ids {
			if deleted[i], err = j.deleteLocked(c, id, expectedVersion); err != nil {
				return err
			}
		}
		return j.persistCatalog()
	})
	return deleted, err
}

func (j *jsonEngine) PutDocument(coll string, id uint64, payload []byte) (uint64, error) {
	v, _, err := j.PutDocumentCAS(coll, id, payload, 0)
	return v, err
}

// PutDocumentCAS is PutDocument with optimistic concurrency: expectedVersion
// (when non-zero) must match the stored version, otherwise nothing is written
// and applied=false.
func (j *jsonEngine) PutDocumentCAS(coll string, id uint64, payload []byte, expectedVersion uint64) (uint64, bool, error) {
	var version uint64
	applied := false
	err := j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		if version, applied, err = j.replaceLocked(c, id, payload, expectedVersion); err != nil {
			return err
		}
		return j.persistCatalog()
	})
	return version, applied, err
}

func (j *jsonEngine) GetDocument(coll string, id uint64) ([]byte, uint64, error) {
	j.readMu.RLock()
	defer j.readMu.RUnlock()
	deadline := time.Now().Add(200 * time.Millisecond)
	for {
		j.beginRead()
		c, err := j.Collection(coll)
		if err != nil {
			j.endRead()
			return nil, 0, err
		}
		ref, err := j.lookupRef(c, id)
		if err != nil {
			j.endRead()
			return nil, 0, err
		}
		payload, err := j.pf.readJSONDoc(id, ref)
		j.endRead()
		if err == nil {
			return payload, ref.version, nil
		}
		// 写者可能正在原地补丁：页已改、DocRef 未换，读到短暂不一致时
		// 重新取最新 ref 再读。其它错误（不存在）直接返回。
		if isJSONNotFound(err) || time.Now().After(deadline) {
			return nil, 0, err
		}
		time.Sleep(200 * time.Microsecond)
	}
}

func (j *jsonEngine) DeleteDocument(coll string, id uint64) error {
	_, err := j.DeleteDocumentCAS(coll, id, 0)
	return err
}

// DeleteDocumentCAS deletes only when the stored version matches (non-zero).
func (j *jsonEngine) DeleteDocumentCAS(coll string, id uint64, expectedVersion uint64) (bool, error) {
	var deleted bool
	err := j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		var err2 error
		deleted, err2 = j.deleteLocked(c, id, expectedVersion)
		if err2 != nil {
			return err2
		}
		return j.persistCatalog()
	})
	return deleted, err
}

func (j *jsonEngine) lookupRef(c *jsonCollection, id uint64) (jsonDocRef, error) {
	if c.DocRoot == 0 {
		return jsonDocRef{}, wrapError(ErrorNotFound, ErrNotFound, "JSON document %d not found", id)
	}
	vals, err := j.pf.btreeLookup(c.DocRoot, jsonDocKey(id))
	if err != nil {
		return jsonDocRef{}, err
	}
	if len(vals) == 0 {
		return jsonDocRef{}, wrapError(ErrorNotFound, ErrNotFound, "JSON document %d not found", id)
	}
	return decodeJSONDocRef(vals)
}

// forEachRef walks the document tree in id order.
func (j *jsonEngine) forEachRef(c *jsonCollection, fn func(id uint64, ref jsonDocRef) error) error {
	if c.DocRoot == 0 {
		return nil
	}
	node, err := j.pf.btreeFirstLeaf(c.DocRoot)
	if err != nil {
		return err
	}
	for node != nil {
		for _, e := range node.entries {
			id, err := jsonKeyDocID(e.key)
			if err != nil {
				return err
			}
			ref, err := decodeJSONDocRef(e.rowIDs)
			if err != nil {
				return err
			}
			if err := fn(id, ref); err != nil {
				return err
			}
		}
		if !validPageID(node.next) {
			return nil
		}
		p, err := j.pf.readPage(node.next)
		if err != nil {
			return err
		}
		if node, err = btreeNodeFromPage(p); err != nil {
			return err
		}
	}
	return nil
}

// ScanDocuments walks every doc in id order and hands the payload to fn.
func (j *jsonEngine) ScanDocuments(coll string, fn func(id, version uint64, payload []byte) error) error {
	j.readMu.RLock()
	defer j.readMu.RUnlock()
	deadline := time.Now().Add(200 * time.Millisecond)
	for {
		err := j.scanDocumentsOnce(coll, fn)
		if err == nil {
			return nil
		}
		if isJSONNotFound(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(200 * time.Microsecond)
	}
}

func (j *jsonEngine) scanDocumentsOnce(coll string, fn func(id, version uint64, payload []byte) error) error {
	j.beginRead()
	defer j.endRead()
	c, err := j.Collection(coll)
	if err != nil {
		return err
	}
	return j.forEachRef(c, func(id uint64, ref jsonDocRef) error {
		payload, err := j.pf.readJSONDoc(id, ref)
		if err != nil {
			return err
		}
		return fn(id, ref.version, payload)
	})
}

// isJSONNotFound reports lookup misses (not transient read inconsistencies).
func isJSONNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not found")
}

// ---- recovery -------------------------------------------------------------

// recoverJSONEngine replays committed page images from J segments, then drops
// the segments (the per-commit header flush makes json.nm the checkpoint).
func recoverJSONEngine(pf *PagedFile, walDir string) error {
	records, _, _, err := readWALRecordsFor(walDir, walPrefixJSON)
	if err != nil {
		return err
	}
	committed := make(map[uint64]bool)
	for _, r := range records {
		if r.Type == walTypeTxnCommit {
			committed[r.TxnID] = true
		}
	}
	applied := 0
	// 1) 回滚未提交/已中止事务：倒序把 before 页图写回，避免崩溃前已落盘的
	//    脏页（flushHeader 之后、commit 之前崩溃）留下半截文档。
	for i := len(records) - 1; i >= 0; i-- {
		r := records[i]
		if r.Type != walTypePageWrite || committed[r.TxnID] {
			continue
		}
		img, err := parsePageImage(r)
		if err != nil {
			return err
		}
		if err := pf.writeRecoveryPage(img.PageID, Page(append([]byte(nil), img.Before...))); err != nil {
			return err
		}
	}
	// 2) 重放已提交事务的 after 页图（正序）。
	for _, r := range records {
		if r.Type != walTypePageWrite || !committed[r.TxnID] {
			continue
		}
		if err := redoPage(pf, r); err != nil {
			return err
		}
		applied++
	}
	removeJSONSegments(walDir)
	if applied > 0 {
		return pf.reloadHeader()
	}
	return nil
}

func removeJSONSegments(walDir string) {
	entries, err := os.ReadDir(walDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), walPrefixJSON) {
			continue
		}
		_ = os.Remove(filepath.Join(walDir, e.Name()))
	}
}
