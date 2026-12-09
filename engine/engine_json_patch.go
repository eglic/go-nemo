// SPDX-License-Identifier: MIT

package engine

// JSON v2 in-place document patch: scalar fields live in fixed 32B cells and
// strings reserve 10% slack, so top-level field updates can overwrite bytes in
// the existing chunk page instead of rewriting the whole document chain.
// Anything that does not fit (longer string, type change, new field, crossing
// a chunk boundary) falls back to the full rewrite path.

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

// PatchDocument tries to apply top-level field updates in place. It returns
// false (and not an error) when the update is not patchable, so callers can
// fall back to decoding + re-encoding the document.
func (j *jsonEngine) PatchDocument(coll string, id uint64, updates map[string]*jsonNode) (bool, error) {
	if len(updates) == 0 {
		return false, nil
	}
	c, err := j.Collection(coll)
	if err != nil {
		return false, err
	}
	ref, err := j.lookupRef(c, id)
	if err != nil {
		return false, err
	}
	payload, err := j.pf.readJSONDoc(id, ref)
	if err != nil {
		return false, err
	}
	names := sortedKeys(updates)
	ups := make([]jsonPatchUpdate, 0, len(names))
	for _, name := range names {
		ups = append(ups, jsonPatchUpdate{field: name, value: updates[name]})
	}
	patched, spans, err := jsonBuildPatchSpans(payload, ups)
	if err != nil {
		return false, nil
	}
	for _, span := range spans {
		if span.start < 1 || span.end > len(patched) || span.start >= span.end {
			return false, nil
		}
		// ponytail: 不跨 chunk 才原地改；跨块或变长就整文档重写。
		if span.start/jsonChunkCapacity != (span.end-1)/jsonChunkCapacity {
			return false, nil
		}
	}
	newRef := jsonDocRef{
		chunkRoot: ref.chunkRoot,
		version:   ref.version + 1,
		totalLen:  uint32(len(patched)),
		crc:       jsonDocChecksum(patched),
	}
	// ponytail: 页先写、树后改；中途失败会留下已改的 chunk，靠下次整文档
	// 重写自愈，不引入 undo。
	if err := j.commit(func() error {
		for _, span := range spans {
			chunkIdx := span.start / jsonChunkCapacity
			pageID, err := j.chunkPageAt(ref.chunkRoot, chunkIdx)
			if err != nil {
				return err
			}
			p, err := j.pf.readPage(pageID)
			if err != nil {
				return err
			}
			off := pageHeaderSize + jsonChunkHeaderSize + span.start%jsonChunkCapacity
			copy(p[off:off+(span.end-span.start)], patched[span.start:span.end])
			if err := j.pf.writePageDirty(pageID, p); err != nil {
				return err
			}
		}
		newRoot, err := j.pf.btreePutRaw(c.DocRoot, jsonDocKey(id), newRef.encode(), true)
		if err != nil {
			return err
		}
		c.DocRoot = newRoot
		return j.persistCatalog()
	}); err != nil {
		return false, err
	}
	return true, nil
}
