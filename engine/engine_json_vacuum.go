// SPDX-License-Identifier: MIT

package engine

// Full JSON vacuum: rebuild json.nm into a temp file (compact live docs and
// indexes), fsync, then atomically rename. No readers/writers may run during
// the rebuild; the old file stays intact until the rename.

import (
	"os"
	"path/filepath"
)

func (j *jsonEngine) VacuumFull() error {
	if j.readOnly {
		return wrapError(ErrorReadOnly, ErrReadOnly, "JSON vacuum requires a writable engine")
	}
	j.readMu.Lock()
	defer j.readMu.Unlock()
	j.writeMu.Lock()
	defer j.writeMu.Unlock()
	if j.closed {
		return wrapError(ErrorInvalid, ErrInvalid, "JSON engine is closed")
	}
	j.flushRetiredForce()

	path := jsonEnginePath(j.dir)
	tmp := path + ".vacuum"
	_ = os.Remove(tmp)
	newPF, err := createPagedFileSized(tmp, j.pf.pageSize)
	if err != nil {
		return err
	}
	configurePageCache(newPF, "json")
	cleanup := func() {
		_ = newPF.file.Close()
		_ = os.Remove(tmp)
	}
	newCols := make(map[string]*jsonCollection, len(j.collections))
	for _, name := range sortedKeys(j.collections) {
		c := j.collections[name]
		nc := &jsonCollection{Name: c.Name, Prototype: c.Prototype, NextDocID: c.NextDocID}
		alloc := newJSONSlabAllocator(newPF, nil)
		idxInputs := make([][]btreeBuildInput, len(c.Indexes))
		err := j.forEachRef(c, func(id uint64, ref jsonDocRef) error {
			payload, err := j.pf.readJSONDoc(id, ref)
			if err != nil {
				return err
			}
			doc, err := decodeJSONDocument(payload)
			if err != nil {
				return err
			}
			newRef, handled, err := alloc.writeDocument(id, payload)
			if err != nil {
				return err
			}
			if !handled {
				root, werr := newPF.writeJSONDoc(id, payload)
				if werr != nil {
					return werr
				}
				newRef = jsonDocRef{chunkRoot: root, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload)}
			}
			newRef.version = ref.version
			newRoot, err := newPF.btreePutRaw(nc.DocRoot, jsonDocKey(id), newRef.encode(), true)
			if err != nil {
				if newRef.slab {
					_ = alloc.freeSlab(newRef)
				} else {
					_ = newPF.freeJSONDoc(newRef.chunkRoot)
				}
				return err
			}
			nc.DocRoot = newRoot
			for i := range c.Indexes {
				keys, err := j.indexDocEntries(c, &c.Indexes[i], id, doc)
				if err != nil {
					return err
				}
				for _, key := range keys {
					idxInputs[i] = append(idxInputs[i], btreeBuildInput{key: string(key), rowID: id})
				}
			}
			return nil
		})
		if err != nil {
			cleanup()
			return err
		}
		nc.SlabHeads = alloc.heads
		for i := range c.Indexes {
			root, _, err := newPF.btreeBuild(idxInputs[i])
			if err != nil {
				cleanup()
				return err
			}
			nc.Indexes = append(nc.Indexes, jsonIndex{Name: c.Indexes[i].Name, Path: c.Indexes[i].Path, Root: root, Unique: c.Indexes[i].Unique})
		}
		newCols[name] = nc
	}

	data, err := encodeJSONCatalog(newCols)
	if err != nil {
		cleanup()
		return err
	}
	pages, err := writeChainBytes(newPF, 0, jsonCatalogMagic, data)
	if err != nil {
		cleanup()
		return err
	}
	for _, p := range pages {
		if err := newPF.writePageDirty(p.header().PageID, p); err != nil {
			cleanup()
			return err
		}
	}
	if len(pages) > 0 {
		newPF.header.MetadataRootPage = pages[0].header().PageID
	}
	// Preserve database identity/version fields from the old header.
	old := j.pf.header
	h := newPF.header
	h.DatabaseID = old.DatabaseID
	h.CreationTimestamp = old.CreationTimestamp
	h.Flags = old.Flags
	h.ContentVersion = old.ContentVersion
	h.CommitTS = old.CommitTS
	h.PublishTS = old.PublishTS
	h.CheckpointLSN = old.CheckpointLSN
	newPF.header = h
	if err := newPF.persistFreeBitmap(); err != nil {
		cleanup()
		return err
	}
	if err := newPF.flushHeader(); err != nil {
		cleanup()
		return err
	}
	if err := newPF.file.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := newPF.file.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}

	// Stop the old WAL/engine, then swap the file in.
	j.pf.setWALHook(nil)
	_ = j.wal.close()
	removeWALSegments(filepath.Join(j.dir, "wal"), walPrefixJSON)
	if err := j.pf.close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		if reopenErr := j.reopenAfterVacuum(); reopenErr != nil {
			return reopenErr
		}
		return err
	}
	return j.reopenAfterVacuumWith(newCols)
}

func (j *jsonEngine) reopenAfterVacuum() error {
	pf, err := openPagedFile(jsonEnginePath(j.dir))
	if err != nil {
		return err
	}
	configurePageCache(pf, "json")
	if err := pf.initFreePages(); err != nil {
		_ = pf.file.Close()
		return err
	}
	wm, err := newWALManager(filepath.Join(j.dir, "wal"), walPrefixJSON)
	if err != nil {
		_ = pf.file.Close()
		return err
	}
	j.pf = pf
	j.wal = wm
	j.catalogRoot = pf.header.MetadataRootPage
	pf.setWALHook(j.logPageWrite)
	cols, err := j.loadCatalog()
	if err != nil {
		return err
	}
	j.collections = cols
	return nil
}

func (j *jsonEngine) reopenAfterVacuumWith(cols map[string]*jsonCollection) error {
	pf, err := openPagedFile(jsonEnginePath(j.dir))
	if err != nil {
		return err
	}
	configurePageCache(pf, "json")
	if err := pf.initFreePages(); err != nil {
		_ = pf.file.Close()
		return err
	}
	wm, err := newWALManager(filepath.Join(j.dir, "wal"), walPrefixJSON)
	if err != nil {
		_ = pf.file.Close()
		return err
	}
	j.pf = pf
	j.wal = wm
	j.catalogRoot = pf.header.MetadataRootPage
	j.collections = cols
	pf.setWALHook(j.logPageWrite)
	return nil
}
