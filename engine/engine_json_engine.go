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
	"strings"
	"sync"
)

var jsonCatalogMagic = [4]byte{'J', 'S', 'C', '1'}

// errJSONCASMiss is internal: the expected version did not match.
var (
	errJSONCASMiss    = fmt.Errorf("json cas version mismatch")
	errJSONCASDecline = fmt.Errorf("json in-place patch declined")
)

const jsonCatalogVersion uint32 = 2

// jsonCollection is one JSON table: prototype text plus its document tree.
type jsonCollection struct {
	Name      string
	Prototype string
	NextDocID uint64
	DocRoot   uint64
	Indexes   []jsonIndex
}

// jsonEngine owns json.nm and its J-prefixed WAL.
type jsonEngine struct {
	dir         string
	pf          *PagedFile
	wal         *walManager
	walTxn      uint64
	nextTxn     uint64
	catalogRoot uint64
	collections map[string]*jsonCollection
	writeMu     sync.Mutex
	closed      bool
}

func jsonEnginePath(dir string) string { return filepath.Join(dir, "json.nm") }

// openJSONEngine opens (or creates) the JSON engine files under dir.
func openJSONEngine(dir string) (*jsonEngine, error) {
	path := jsonEnginePath(dir)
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
		pf, err = createPagedFile(path)
	} else {
		pf, err = openPagedFile(path)
	}
	if err != nil {
		return nil, err
	}
	walDir := filepath.Join(dir, "wal")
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

// Close checkpoints (header + free bitmap already persisted per commit) and
// removes the J segments, leaving json.nm as the complete database.
func (j *jsonEngine) Close() error {
	if j.closed {
		return nil
	}
	j.closed = true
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
	payload := makePageImagePayload(id, before, after)
	return j.wal.append(walTypePageWrite, j.walTxn, payload)
}

// commit runs one atomic write group: begin → fn → free bitmap → header →
// commit record. A failed fn aborts the group (earlier page writes are redone
// only if a commit record exists, so the group is invisible after recovery).
func (j *jsonEngine) commit(fn func() error) error {
	if j.closed {
		return fmt.Errorf("JSON engine is closed")
	}
	// 写操作串行化：CAS 的"读版本→写文档"必须是一个不可插队的过程。
	j.writeMu.Lock()
	defer j.writeMu.Unlock()
	j.nextTxn++
	txn := j.nextTxn
	if _, err := j.wal.append(walTypeTxnBegin, txn, nil); err != nil {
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
		_, _ = j.wal.append(walTypeTxnAbort, txn, nil)
		return err
	}
	if _, err := j.wal.append(walTypeTxnCommit, txn, nil); err != nil {
		return err
	}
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
		}
	}
	return w.b, nil
}

func decodeJSONCatalog(data []byte) (map[string]*jsonCollection, error) {
	r := &binReader{b: data}
	version := r.u32()
	if version != 1 && version != jsonCatalogVersion {
		return nil, fmt.Errorf("unsupported JSON catalog version %d", version)
	}
	count := r.u32()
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
			for i := uint32(0); i < idxCount; i++ {
				var idx jsonIndex
				if idx.Name, err = r.str(); err != nil {
					return nil, err
				}
				if idx.Path, err = r.str(); err != nil {
					return nil, err
				}
				idx.Root = r.u64()
				c.Indexes = append(c.Indexes, idx)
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
			return j.pf.freeJSONDoc(ref.chunkRoot)
		}); err != nil {
			return err
		}
		j.pf.btreeReleaseTree(c.DocRoot)
		for _, idx := range c.Indexes {
			j.pf.btreeReleaseTree(idx.Root)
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

// NewDocument allocates an id and stores payload atomically.
func (j *jsonEngine) NewDocument(coll string, payload []byte) (uint64, error) {
	var id uint64
	err := j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		id = c.NextDocID
		if id == 0 {
			id = 1
		}
		c.NextDocID = id + 1
		root, err := j.pf.writeJSONDoc(id, payload)
		if err != nil {
			return err
		}
		ref := jsonDocRef{chunkRoot: root, version: 1, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload)}
		newRoot, err := j.pf.btreePutRaw(c.DocRoot, jsonDocKey(id), ref.encode(), true)
		if err != nil {
			_ = j.pf.freeJSONDoc(root)
			return err
		}
		c.DocRoot = newRoot
		if len(c.Indexes) > 0 {
			doc, err := decodeJSONDocument(payload)
			if err != nil {
				return err
			}
			if err := j.indexDocAdd(c, id, doc); err != nil {
				return err
			}
		}
		return j.persistCatalog()
	})
	return id, err
}

// PutDocument inserts or replaces a document, bumping its version.
func (j *jsonEngine) PutDocument(coll string, id uint64, payload []byte) (uint64, error) {
	v, _, err := j.PutDocumentCAS(coll, id, payload, 0)
	return v, err
}

// PutDocumentCAS is PutDocument with optimistic concurrency: expectedVersion
// (when non-zero) must match the stored version, otherwise nothing is written
// and applied=false. Writes are serialized so check+write cannot interleave.
func (j *jsonEngine) PutDocumentCAS(coll string, id uint64, payload []byte, expectedVersion uint64) (uint64, bool, error) {
	var version uint64
	applied := false
	err := j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		oldRef, oldErr := j.lookupRef(c, id)
		if expectedVersion != 0 && (oldErr != nil || oldRef.version != expectedVersion) {
			return errJSONCASMiss
		}
		applied = true
		version = 1
		var oldDoc *jsonNode
		if oldErr == nil {
			version = oldRef.version + 1
			if len(c.Indexes) > 0 {
				oldPayload, err := j.pf.readJSONDoc(id, oldRef)
				if err != nil {
					return err
				}
				if oldDoc, err = decodeJSONDocument(oldPayload); err != nil {
					return err
				}
			}
		}
		root, err := j.pf.writeJSONDoc(id, payload)
		if err != nil {
			return err
		}
		ref := jsonDocRef{chunkRoot: root, version: version, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload)}
		newRoot, err := j.pf.btreePutRaw(c.DocRoot, jsonDocKey(id), ref.encode(), true)
		if err != nil {
			_ = j.pf.freeJSONDoc(root)
			return err
		}
		c.DocRoot = newRoot
		if len(c.Indexes) > 0 {
			doc, err := decodeJSONDocument(payload)
			if err != nil {
				return err
			}
			if oldDoc != nil {
				if err := j.indexDocRemove(c, id, oldDoc); err != nil {
					return err
				}
			}
			if err := j.indexDocAdd(c, id, doc); err != nil {
				return err
			}
		}
		if oldErr == nil {
			if err := j.pf.freeJSONDoc(oldRef.chunkRoot); err != nil {
				return err
			}
		}
		return j.persistCatalog()
	})
	if err == errJSONCASMiss {
		return 0, false, nil
	}
	return version, applied, err
}

func (j *jsonEngine) GetDocument(coll string, id uint64) ([]byte, uint64, error) {
	c, err := j.Collection(coll)
	if err != nil {
		return nil, 0, err
	}
	ref, err := j.lookupRef(c, id)
	if err != nil {
		return nil, 0, err
	}
	payload, err := j.pf.readJSONDoc(id, ref)
	if err != nil {
		return nil, 0, err
	}
	return payload, ref.version, nil
}

func (j *jsonEngine) DeleteDocument(coll string, id uint64) error {
	_, err := j.DeleteDocumentCAS(coll, id, 0)
	return err
}

// DeleteDocumentCAS deletes only when the stored version matches (non-zero).
func (j *jsonEngine) DeleteDocumentCAS(coll string, id uint64, expectedVersion uint64) (bool, error) {
	deleted := false
	err := j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		ref, err := j.lookupRef(c, id)
		if err != nil {
			return err
		}
		if expectedVersion != 0 && ref.version != expectedVersion {
			return errJSONCASMiss
		}
		if len(c.Indexes) > 0 {
			payload, err := j.pf.readJSONDoc(id, ref)
			if err != nil {
				return err
			}
			doc, err := decodeJSONDocument(payload)
			if err != nil {
				return err
			}
			if err := j.indexDocRemove(c, id, doc); err != nil {
				return err
			}
		}
		newRoot, err := j.pf.btreeRemove(c.DocRoot, jsonDocKey(id), nil)
		if err != nil {
			return err
		}
		c.DocRoot = newRoot
		if err := j.pf.freeJSONDoc(ref.chunkRoot); err != nil {
			return err
		}
		deleted = true
		return j.persistCatalog()
	})
	if err == errJSONCASMiss {
		return false, nil
	}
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
