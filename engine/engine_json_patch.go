// SPDX-License-Identifier: MIT

package engine

// JSON v2 in-place document patch: scalar fields live in fixed 32B cells and
// strings reserve 10% slack, so top-level field updates can overwrite bytes in
// the existing chunk page instead of rewriting the whole document chain.
// Anything that does not fit falls back to the full rewrite path.

import (
	"fmt"
)

func (j *jsonEngine) chunkPageAt(root uint64, index int) (uint64, error) {
	if index < 0 {
		return 0, fmt.Errorf("invalid JSON chunk index %d", index)
	}
	id := root
	for i := 0; i < index; i++ {
		if !validPageID(id) {
			return 0, fmt.Errorf("JSON chunk chain ended at chunk %d", i)
		}
		p, err := j.pf.readPage(id)
		if err != nil {
			return 0, err
		}
		_, _, _, next, err := readJSONChunk(p)
		if err != nil {
			return 0, err
		}
		id = next
	}
	if !validPageID(id) {
		return 0, fmt.Errorf("JSON chunk chain ended before chunk %d", index)
	}
	return id, nil
}

// patchSlabDocLocked rewrites one slab block in place. It declines (and lets
// the caller do a full rewrite) when the encoded document outgrows its bucket.
func (j *jsonEngine) patchSlabDocLocked(c *jsonCollection, id uint64, ref jsonDocRef, updates map[string]*jsonNode) (bool, bool, error) {
	p, err := j.pf.readPage(ref.chunkRoot)
	if err != nil {
		return false, false, err
	}
	hdr, err := readJSONSlabHeader(p)
	if err != nil {
		return false, false, err
	}
	payload, ok, err := readJSONSlabBlock(p, hdr.bucket, int(ref.slot), id)
	if err != nil {
		return false, false, err
	}
	if !ok {
		return false, false, fmt.Errorf("JSON slab block for document %d is missing", id)
	}
	names := sortedKeys(updates)
	ups := make([]jsonPatchUpdate, 0, len(names))
	for _, name := range names {
		ups = append(ups, jsonPatchUpdate{field: name, value: updates[name]})
	}
	patchedPayload, _, err := jsonBuildPatchSpans(payload, ups)
	if err != nil {
		return false, true, nil
	}
	if len(patchedPayload) > jsonSlabBlockCapacity(hdr.bucket) {
		return false, true, nil
	}
	if len(c.Indexes) > 0 {
		oldDoc, err := decodeJSONDocument(payload)
		if err != nil {
			return false, false, err
		}
		newDoc, err := decodeJSONDocument(patchedPayload)
		if err != nil {
			return false, false, err
		}
		if err := j.checkUniqueConflicts(c, id, newDoc); err != nil {
			return false, false, err
		}
		if err := j.indexDocRemove(c, id, oldDoc); err != nil {
			return false, false, err
		}
		if err := j.indexDocAdd(c, id, newDoc); err != nil {
			return false, false, err
		}
	}
	if err := writeJSONSlabBlock(p, hdr.bucket, int(ref.slot), id, patchedPayload); err != nil {
		return false, false, err
	}
	if err := j.pf.writePageDirty(ref.chunkRoot, p); err != nil {
		return false, false, err
	}
	newRef := ref
	newRef.version++
	newRef.totalLen = uint32(len(patchedPayload))
	newRef.crc = jsonDocChecksum(patchedPayload)
	newRoot, err := j.pf.btreePutRaw(c.DocRoot, jsonDocKey(id), newRef.encode(), true)
	if err != nil {
		return false, false, err
	}
	c.DocRoot = newRoot
	return true, false, nil
}

// PatchDocument applies top-level field updates in place when possible.
func (j *jsonEngine) PatchDocument(coll string, id uint64, updates map[string]*jsonNode) (bool, error) {
	patched, _, err := j.PatchDocumentCAS(coll, id, updates, 0)
	return patched, err
}

// PatchDocumentCAS is PatchDocument with an optional expected version. All
// checks and writes happen inside one serialized write group.
func (j *jsonEngine) PatchDocumentCAS(coll string, id uint64, updates map[string]*jsonNode, expectedVersion uint64) (patched, declined bool, err error) {
	if len(updates) == 0 {
		return false, true, nil
	}
	err = j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		var cerr error
		patched, declined, cerr = j.patchDocLocked(c, id, updates, expectedVersion)
		if cerr != nil {
			return cerr
		}
		return j.persistCatalog()
	})
	return patched, declined, err
}

// patchDocLocked executes the in-place patch inside the caller's write group.
// It returns declined=true when the update must go through a full rewrite.
func (j *jsonEngine) patchDocLocked(c *jsonCollection, id uint64, updates map[string]*jsonNode, expectedVersion uint64) (patched, declined bool, err error) {
	ref, err := j.lookupRef(c, id)
	if err != nil {
		return false, false, err
	}
	if expectedVersion != 0 && ref.version != expectedVersion {
		return false, false, nil
	}
	if ref.slab {
		return j.patchSlabDocLocked(c, id, ref, updates)
	}
	compressed, err := j.pf.docHasCompressedChunk(ref.chunkRoot)
	if err != nil {
		return false, false, err
	}
	if compressed {
		return false, true, nil // 压缩块不能原地补丁，回退整文档重写
	}
	payload, err := j.pf.readJSONDoc(id, ref)
	if err != nil {
		return false, false, err
	}
	names := sortedKeys(updates)
	ups := make([]jsonPatchUpdate, 0, len(names))
	for _, name := range names {
		ups = append(ups, jsonPatchUpdate{field: name, value: updates[name]})
	}
	patchedPayload, spans, err := jsonBuildPatchSpans(payload, ups)
	if err != nil {
		return false, true, nil
	}
	cap := j.pf.jsonChunkCapacity()
	for _, span := range spans {
		if span.start < 1 || span.end > len(patchedPayload) || span.start >= span.end {
			return false, true, nil
		}
		// ponytail: 不跨 chunk 才原地改；跨块或变长就整文档重写。
		if span.start/cap != (span.end-1)/cap {
			return false, true, nil
		}
	}
	// 原地补丁也要维护路径索引（含唯一约束）：先做唯一预检查，再删旧值/插新值。
	if len(c.Indexes) > 0 {
		oldDoc, err := decodeJSONDocument(payload)
		if err != nil {
			return false, false, err
		}
		newDoc, err := decodeJSONDocument(patchedPayload)
		if err != nil {
			return false, false, err
		}
		if err := j.checkUniqueConflicts(c, id, newDoc); err != nil {
			return false, false, err
		}
		if err := j.indexDocRemove(c, id, oldDoc); err != nil {
			return false, false, err
		}
		if err := j.indexDocAdd(c, id, newDoc); err != nil {
			return false, false, err
		}
	}
	newRef := jsonDocRef{
		chunkRoot: ref.chunkRoot,
		version:   ref.version + 1,
		totalLen:  uint32(len(patchedPayload)),
		crc:       jsonDocChecksum(patchedPayload),
	}
	for _, span := range spans {
		chunkIdx := span.start / cap
		pageID, err := j.chunkPageAt(ref.chunkRoot, chunkIdx)
		if err != nil {
			return false, false, err
		}
		p, err := j.pf.readPage(pageID)
		if err != nil {
			return false, false, err
		}
		off := pageHeaderSize + jsonChunkHeaderSize + span.start%cap
		copy(p[off:off+(span.end-span.start)], patchedPayload[span.start:span.end])
		if err := j.pf.writePageDirty(pageID, p); err != nil {
			return false, false, err
		}
	}
	newRoot, err := j.pf.btreePutRaw(c.DocRoot, jsonDocKey(id), newRef.encode(), true)
	if err != nil {
		return false, false, err
	}
	c.DocRoot = newRoot
	return true, false, nil
}
