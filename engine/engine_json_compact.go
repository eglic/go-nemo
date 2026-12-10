// SPDX-License-Identifier: MIT

package engine

// Tree compaction for JSON collections. Deletes merge empty pages eagerly, but
// partially-filled leaves still accumulate; a rebuild from live documents
// restores a balanced tree. Close compacts collections with enough deletions.

const jsonCompactionDeleteThreshold = 64

func (j *jsonEngine) compactOnClose() error {
	for _, c := range j.collections {
		if c.dirtyDeletes >= jsonCompactionDeleteThreshold {
			return j.Compact()
		}
	}
	return nil
}

// Compact rebuilds every collection's document tree and index trees from the
// live documents in one write group.
func (j *jsonEngine) Compact() error {
	var truncateSize int64
	err := j.commit(func() error {
		for _, name := range sortedKeys(j.collections) {
			if err := j.rebuildCollectionLocked(j.collections[name]); err != nil {
				return err
			}
		}
		// 重建后的旧树/已删文档先归还空闲位图（写锁内没有读者）。
		j.flushRetiredForce()
		if err := j.persistCatalog(); err != nil {
			return err
		}
		// 计划尾部截断；commit 会先把新 header/位图落盘。
		size, err := j.pf.planTruncateFreeTail()
		if err != nil {
			return err
		}
		truncateSize = size
		return nil
	})
	if err != nil {
		return err
	}
	// header 已落盘后再截文件：即使这里失败，数据库仍然一致（只是多留了尾部）。
	if truncateSize > 0 {
		if err := j.pf.file.Truncate(truncateSize); err != nil {
			return err
		}
	}
	return nil
}

// rebuildCollectionLocked rebuilds c's trees; callers hold the write group.
func (j *jsonEngine) rebuildCollectionLocked(c *jsonCollection) error {
	type docEntry struct {
		key string
		ref jsonDocRef
		id  uint64
	}
	entries := make([]docEntry, 0)
	if err := j.forEachRef(c, func(id uint64, ref jsonDocRef) error {
		entries = append(entries, docEntry{key: jsonDocKey(id), ref: ref, id: id})
		return nil
	}); err != nil {
		return err
	}
	// 文档树：值是不透明 DocRef 列表，用 btreePutRaw 逐条重建。
	newRoot := uint64(0)
	for _, e := range entries {
		root, err := j.pf.btreePutRaw(newRoot, e.key, e.ref.encode(), true)
		if err != nil {
			return err
		}
		newRoot = root
	}
	oldRoot := c.DocRoot
	c.DocRoot = newRoot
	j.deferFreeTree(oldRoot)

	// 索引树：值是 docID，可用批量构建。
	for i := range c.Indexes {
		idx := &c.Indexes[i]
		inputs := make([]btreeBuildInput, 0, len(entries))
		if err := j.forEachRef(c, func(id uint64, ref jsonDocRef) error {
			payload, err := j.pf.readJSONDoc(id, ref)
			if err != nil {
				return err
			}
			doc, err := decodeJSONDocument(payload)
			if err != nil {
				return err
			}
			keys, err := j.indexDocEntries(c, idx, id, doc)
			if err != nil {
				return err
			}
			for _, key := range keys {
				inputs = append(inputs, btreeBuildInput{key: string(key), rowID: id})
			}
			return nil
		}); err != nil {
			return err
		}
		newIdxRoot, _, err := j.pf.btreeBuild(inputs)
		if err != nil {
			return err
		}
		oldIdx := idx.Root
		idx.Root = newIdxRoot
		j.deferFreeTree(oldIdx)
	}
	c.dirtyDeletes = 0
	return nil
}
