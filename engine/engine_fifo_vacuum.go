// SPDX-License-Identifier: MIT

package engine

// FIFO vacuum. Quick mode truncates trailing free pages; full mode rebuilds
// fifo.nm from live ready/inflight/failed rows into a temp file and renames it.
// FIFO is offline-only (DB.Vacuum rejects FIFO when Online=true).

import (
	"os"
	"path/filepath"
)

func (f *fifoEngine) VacuumQuick() error {
	if f.readOnly {
		return wrapError(ErrorReadOnly, ErrReadOnly, "FIFO vacuum requires a writable engine")
	}
	f.readMu.Lock()
	defer f.readMu.Unlock()
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	if f.closed {
		return wrapError(ErrorInvalid, ErrInvalid, "FIFO engine is closed")
	}
	size, err := f.pf.planTruncateFreeTail()
	if err != nil {
		return err
	}
	if err := f.pf.persistFreeBitmap(); err != nil {
		return err
	}
	if err := f.pf.flushHeader(); err != nil {
		return err
	}
	if err := f.pf.file.Sync(); err != nil {
		return err
	}
	if size > 0 {
		if err := f.pf.file.Truncate(size); err != nil {
			return err
		}
	}
	return nil
}

func (f *fifoEngine) VacuumFull() error {
	if f.readOnly {
		return wrapError(ErrorReadOnly, ErrReadOnly, "FIFO vacuum requires a writable engine")
	}
	f.readMu.Lock()
	defer f.readMu.Unlock()
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	if f.closed {
		return wrapError(ErrorInvalid, ErrInvalid, "FIFO engine is closed")
	}
	path := fifoEnginePath(f.dir)
	tmp := path + ".vacuum"
	_ = os.Remove(tmp)
	newPF, err := createPagedFileSized(tmp, f.pf.pageSize)
	if err != nil {
		return err
	}
	configurePageCache(newPF, "fifo")
	cleanup := func() {
		_ = newPF.file.Close()
		_ = os.Remove(tmp)
	}
	newQueues := make(map[string]*fifoQueue, len(f.queues))
	for _, name := range sortedKeys(f.queues) {
		old := f.queues[name]
		nq := &fifoQueue{
			Name: old.Name, Columns: append([]fifoColumn(nil), old.Columns...),
			Capacity: old.Capacity, DelaySeconds: old.DelaySeconds,
			LeaseSeconds: old.LeaseSeconds, Retry: old.Retry, FailAction: old.FailAction,
			NextSeq: old.NextSeq, NextMsgID: old.NextMsgID, NextClaimToken: old.NextClaimToken,
		}
		// ready
		if err := f.forEachReady(old, func(seq uint64, ref jsonDocRef, retry, msgID uint64) error {
			payload, err := f.pf.readJSONDoc(msgID, ref)
			if err != nil {
				return err
			}
			root, err := newPF.writeJSONDoc(msgID, payload)
			if err != nil {
				return err
			}
			newRef := jsonDocRef{chunkRoot: root, version: ref.version, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload)}
			nroot, err := newPF.btreePutRaw(nq.Root, jsonDocKey(seq), encodeFIFOReady(newRef, retry, msgID), true)
			if err != nil {
				_ = newPF.freeJSONDoc(root)
				return err
			}
			nq.Root = nroot
			nq.Count++
			return nil
		}); err != nil {
			cleanup()
			return err
		}
		// inflight
		if err := f.forEachInflight(old, func(msgID uint64, v fifoInflight) error {
			payload, err := f.pf.readJSONDoc(msgID, v.ref)
			if err != nil {
				return err
			}
			root, err := newPF.writeJSONDoc(msgID, payload)
			if err != nil {
				return err
			}
			nref := jsonDocRef{chunkRoot: root, version: v.ref.version, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload)}
			nroot, err := newPF.btreePutRaw(nq.InflightRoot, jsonDocKey(msgID), encodeFIFOInflight(fifoInflight{ref: nref, token: v.token, leaseUntil: v.leaseUntil, retry: v.retry}), true)
			if err != nil {
				_ = newPF.freeJSONDoc(root)
				return err
			}
			nq.InflightRoot = nroot
			nq.InflightCount++
			return nil
		}); err != nil {
			cleanup()
			return err
		}
		// failed
		if err := f.forEachFailed(old, func(msgID uint64, v fifoFailed) error {
			payload, err := f.pf.readJSONDoc(msgID, v.ref)
			if err != nil {
				return err
			}
			root, err := newPF.writeJSONDoc(msgID, payload)
			if err != nil {
				return err
			}
			nref := jsonDocRef{chunkRoot: root, version: v.ref.version, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload)}
			nroot, err := newPF.btreePutRaw(nq.FailedRoot, jsonDocKey(msgID), encodeFIFOFailed(fifoFailed{ref: nref, retry: v.retry, failedAt: v.failedAt}), true)
			if err != nil {
				_ = newPF.freeJSONDoc(root)
				return err
			}
			nq.FailedRoot = nroot
			nq.FailedCount++
			return nil
		}); err != nil {
			cleanup()
			return err
		}
		newQueues[name] = nq
	}
	data, err := encodeFIFOCatalog(newQueues)
	if err != nil {
		cleanup()
		return err
	}
	pages, err := writeChainBytes(newPF, 0, fifoCatalogMagic, data)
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
	old := f.pf.header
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
	f.pf.setWALHook(nil)
	_ = f.wal.close()
	removeWALSegments(filepath.Join(f.dir, "wal"), walPrefixFIFO)
	if err := f.pf.close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		_ = f.reopenAfterVacuum()
		return err
	}
	f.queues = newQueues
	return f.reopenAfterVacuum()
}

func (f *fifoEngine) reopenAfterVacuum() error {
	pf, err := openPagedFile(fifoEnginePath(f.dir))
	if err != nil {
		return err
	}
	configurePageCache(pf, "fifo")
	if err := pf.initFreePages(); err != nil {
		_ = pf.file.Close()
		return err
	}
	wm, err := newWALManager(filepath.Join(f.dir, "wal"), walPrefixFIFO)
	if err != nil {
		_ = pf.file.Close()
		return err
	}
	f.pf = pf
	f.wal = wm
	pf.setWALHook(f.logPageWrite)
	return nil
}
