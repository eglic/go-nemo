// SPDX-License-Identifier: MIT

package engine

// Incremental B+ tree mutation. The bulk builder (btreeBuild) can only build a
// tree from scratch; JSON documents and path indexes insert/delete single keys,
// so this file adds btreePut/btreeRemove on the same page format.
//
// Invariants kept here:
//   - internal entry key is a lower bound of its child subtree (it may be stale
//     after deletes, which is still a valid lower bound and keeps lookups
//     correct; inserts update it so new smallest keys stay routable).
//   - leaves are chained through next/prev; split stitches the chain.
//   - deletes never merge pages (an emptied leaf stays linked). Callers that
//     care about space rebuild with btreeBuild at checkpoint time.
//     ponytail: 只做分裂、不做合并；删除多的树靠 checkpoint 期重建压缩。

import (
	"sort"
	"strings"
)

// btreePut inserts key with sorted unique values (multikey path index ids).
func (pf *PagedFile) btreePut(root uint64, key string, values []uint64, replace bool) (uint64, error) {
	return pf.btreePutWith(root, key, values, replace, true)
}

// btreePutRaw stores values verbatim (id -> DocRef tuples are not id lists and
// must not be sorted). unions still sort, since they carry document ids.
func (pf *PagedFile) btreePutRaw(root uint64, key string, values []uint64, replace bool) (uint64, error) {
	return pf.btreePutWith(root, key, values, replace, false)
}

func (pf *PagedFile) btreePutWith(root uint64, key string, values []uint64, replace, sortValues bool) (uint64, error) {
	if len(key) > btreeMaxKeyLen {
		return root, wrapError(ErrorInvalid, ErrInvalid, "B+ tree key too long (%d bytes)", len(key))
	}
	vals := append([]uint64(nil), values...)
	if sortValues {
		sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
		vals = uniqueIDs(vals)
	}
	if len(vals) > btreeMaxRowIDs {
		return root, wrapError(ErrorInvalid, ErrInvalid, "B+ tree entry has too many values (%d)", len(vals))
	}
	if root == 0 {
		leaf := &btreeNode{kind: btreeLeaf, root: true, next: invalidPageID, prev: invalidPageID}
		leaf.entries = append(leaf.entries, btreeEntry{key: key, rowIDs: vals})
		id, _, err := pf.allocatePage()
		if err != nil {
			return 0, err
		}
		leaf.id = id
		p, err := pf.readPage(id)
		if err != nil {
			return 0, err
		}
		if err := btreeWriteNode(p, leaf); err != nil {
			pf.releasePages([]uint64{id})
			return 0, err
		}
		if err := pf.writePageDirty(id, p); err != nil {
			pf.releasePages([]uint64{id})
			return 0, err
		}
		return id, nil
	}

	leftFirst, sepKey, rightID, split, err := pf.btreeInsertInto(root, key, vals, replace, sortValues)
	if err != nil {
		return root, err
	}
	if !split {
		return root, nil
	}
	// Root split: two children, new internal root. Children lose the root flag.
	if err := pf.btreeSetRoot(root, false); err != nil {
		return root, err
	}
	if err := pf.btreeSetRoot(rightID, false); err != nil {
		return root, err
	}
	newRoot := &btreeNode{kind: btreeInternal, root: true}
	newRoot.entries = append(newRoot.entries,
		btreeEntry{key: leftFirst, child: root},
		btreeEntry{key: sepKey, child: rightID})
	id, _, err := pf.allocatePage()
	if err != nil {
		return root, err
	}
	newRoot.id = id
	p, err := pf.readPage(id)
	if err != nil {
		return root, err
	}
	if err := btreeWriteNode(p, newRoot); err != nil {
		pf.releasePages([]uint64{id})
		return root, err
	}
	if err := pf.writePageDirty(id, p); err != nil {
		pf.releasePages([]uint64{id})
		return root, err
	}
	return id, nil
}

// btreeInsertInto descends into id and writes the mutated page(s). It returns
// the node's first key (so the parent can keep lower bounds fresh) and, on
// split, the promoted separator key plus the new right sibling page id.
func (pf *PagedFile) btreeInsertInto(id uint64, key string, values []uint64, replace, sortValues bool) (firstKey, sepKey string, rightID uint64, split bool, err error) {
	p, err := pf.readPage(id)
	if err != nil {
		return "", "", 0, false, err
	}
	node, err := btreeNodeFromPage(p)
	if err != nil {
		return "", "", 0, false, err
	}
	if node.kind == btreeLeaf {
		pos := sort.Search(len(node.entries), func(i int) bool { return node.entries[i].key >= key })
		if pos < len(node.entries) && node.entries[pos].key == key {
			if replace {
				node.entries[pos].rowIDs = values
			} else {
				merged := append(append([]uint64(nil), node.entries[pos].rowIDs...), values...)
				sort.Slice(merged, func(i, j int) bool { return merged[i] < merged[j] })
				node.entries[pos].rowIDs = uniqueIDs(merged)
				if len(node.entries[pos].rowIDs) > btreeMaxRowIDs {
					return "", "", 0, false, wrapError(ErrorInvalid, ErrInvalid, "B+ tree entry has too many values")
				}
			}
		} else {
			node.entries = append(node.entries, btreeEntry{})
			copy(node.entries[pos+1:], node.entries[pos:])
			node.entries[pos] = btreeEntry{key: key, rowIDs: values}
		}
		if btreeNodeFits(node, pf.pageSize) {
			if err := btreeWriteNode(p, node); err != nil {
				return "", "", 0, false, err
			}
			if err := pf.writePageDirty(id, p); err != nil {
				return "", "", 0, false, err
			}
			return node.entries[0].key, "", 0, false, nil
		}
		// Split leaf roughly in half; stitch the sibling chain.
		mid := len(node.entries) / 2
		right := &btreeNode{kind: btreeLeaf, next: node.next, prev: id, id: 0}
		right.entries = append(right.entries, node.entries[mid:]...)
		node.entries = node.entries[:mid]
		node.next = 0
		rid, rp, err := pf.allocatePage()
		if err != nil {
			return "", "", 0, false, err
		}
		right.id = rid
		node.next = rid
		if err := btreeWriteNode(p, node); err != nil {
			pf.releasePages([]uint64{rid})
			return "", "", 0, false, err
		}
		if err := btreeWriteNode(rp, right); err != nil {
			pf.releasePages([]uint64{rid})
			return "", "", 0, false, err
		}
		// Old next leaf now points back to the new right sibling.
		if validPageID(right.next) {
			if np, err := pf.readPage(right.next); err == nil {
				if nn, err := btreeNodeFromPage(np); err == nil && nn.prev == id {
					nn.prev = rid
					if err := btreeWriteNode(np, nn); err == nil {
						_ = pf.writePageDirty(right.next, np)
					}
				}
			}
		}
		if err := pf.writePageDirty(id, p); err != nil {
			return "", "", 0, false, err
		}
		if err := pf.writePageDirty(rid, rp); err != nil {
			return "", "", 0, false, err
		}
		return node.entries[0].key, right.entries[0].key, rid, true, nil
	}

	// Internal: route to the rightmost child whose lower bound <= key.
	idx := 0
	for i := range node.entries {
		if node.entries[i].key <= key {
			idx = i
		}
	}
	childFirst, childSep, childRight, childSplit, err := pf.btreeInsertInto(node.entries[idx].child, key, values, replace, sortValues)
	if err != nil {
		return "", "", 0, false, err
	}
	node.entries[idx].key = childFirst
	if childSplit {
		ins := idx + 1
		node.entries = append(node.entries, btreeEntry{})
		copy(node.entries[ins+1:], node.entries[ins:])
		node.entries[ins] = btreeEntry{key: childSep, child: childRight}
	}
	if btreeNodeFits(node, pf.pageSize) {
		if err := btreeWriteNode(p, node); err != nil {
			return "", "", 0, false, err
		}
		if err := pf.writePageDirty(id, p); err != nil {
			return "", "", 0, false, err
		}
		return node.entries[0].key, "", 0, false, nil
	}
	// Split internal node; promote a copy of the right half's first key.
	mid := len(node.entries) / 2
	right := &btreeNode{kind: btreeInternal}
	right.entries = append(right.entries, node.entries[mid:]...)
	node.entries = node.entries[:mid]
	rid, rp, err := pf.allocatePage()
	if err != nil {
		return "", "", 0, false, err
	}
	right.id = rid
	if err := btreeWriteNode(p, node); err != nil {
		pf.releasePages([]uint64{rid})
		return "", "", 0, false, err
	}
	if err := btreeWriteNode(rp, right); err != nil {
		pf.releasePages([]uint64{rid})
		return "", "", 0, false, err
	}
	if err := pf.writePageDirty(id, p); err != nil {
		return "", "", 0, false, err
	}
	if err := pf.writePageDirty(rid, rp); err != nil {
		return "", "", 0, false, err
	}
	return node.entries[0].key, right.entries[0].key, rid, true, nil
}

// btreeRemove deletes key (values empty) or removes the given values from the
// key's list. Emptied leaves/pages are merged away and a one-child root is
// collapsed, so deletions do not leave empty pages behind.
func (pf *PagedFile) btreeRemove(root uint64, key string, values []uint64) (uint64, error) {
	if root == 0 {
		return 0, nil
	}
	type step struct {
		page uint64
		idx  int
	}
	var path []step
	id := root
	var leaf *btreeNode
	for {
		p, err := pf.readPage(id)
		if err != nil {
			return root, err
		}
		node, err := btreeNodeFromPage(p)
		if err != nil {
			return root, err
		}
		if node.kind == btreeLeaf {
			leaf = node
			break
		}
		if len(node.entries) == 0 {
			return root, nil
		}
		idx := 0
		for i := range node.entries {
			if node.entries[i].key <= key {
				idx = i
			}
		}
		path = append(path, step{page: id, idx: idx})
		id = node.entries[idx].child
	}
	pos := sort.Search(len(leaf.entries), func(i int) bool { return leaf.entries[i].key >= key })
	if pos >= len(leaf.entries) || leaf.entries[pos].key != key {
		return root, nil
	}
	if len(values) == 0 {
		leaf.entries = append(leaf.entries[:pos], leaf.entries[pos+1:]...)
	} else {
		remove := make(map[uint64]bool, len(values))
		for _, v := range values {
			remove[v] = true
		}
		kept := leaf.entries[pos].rowIDs[:0]
		for _, rid := range leaf.entries[pos].rowIDs {
			if !remove[rid] {
				kept = append(kept, rid)
			}
		}
		if len(kept) == 0 {
			leaf.entries = append(leaf.entries[:pos], leaf.entries[pos+1:]...)
		} else {
			leaf.entries[pos].rowIDs = kept
		}
	}
	lp, err := pf.readPage(leaf.id)
	if err != nil {
		return root, err
	}
	if err := btreeWriteNode(lp, leaf); err != nil {
		return root, err
	}
	if err := pf.writePageDirty(leaf.id, lp); err != nil {
		return root, err
	}
	if leaf.root && len(leaf.entries) == 0 {
		pf.releasePages([]uint64{leaf.id})
		return 0, nil
	}
	childID, childNode := leaf.id, leaf
	// 自底向上：更新父下界键；空子节点摘除并释放，父节点变空则继续向上。
	for depth := len(path) - 1; depth >= 0; depth-- {
		st := path[depth]
		pp, err := pf.readPage(st.page)
		if err != nil {
			return root, err
		}
		parent, err := btreeNodeFromPage(pp)
		if err != nil {
			return root, err
		}
		if len(childNode.entries) == 0 {
			pf.releasePages([]uint64{childID})
			if st.idx < len(parent.entries) {
				parent.entries = append(parent.entries[:st.idx], parent.entries[st.idx+1:]...)
			}
		} else if st.idx < len(parent.entries) {
			parent.entries[st.idx].key = childNode.entries[0].key
		}
		if len(parent.entries) == 0 {
			pf.releasePages([]uint64{st.page})
			childID, childNode = st.page, parent
			continue
		}
		if err := btreeWriteNode(pp, parent); err != nil {
			return root, err
		}
		if err := pf.writePageDirty(st.page, pp); err != nil {
			return root, err
		}
		childID, childNode = st.page, parent
	}
	// 根只剩一个孩子时折叠一层，避免空壳根。
	for childNode != nil && childNode.kind == btreeInternal && len(childNode.entries) == 1 {
		child := childNode.entries[0].child
		if err := pf.btreeSetRoot(child, true); err != nil {
			return root, err
		}
		pf.releasePages([]uint64{childID})
		childID = child
		cp, err := pf.readPage(child)
		if err != nil {
			return root, err
		}
		if childNode, err = btreeNodeFromPage(cp); err != nil {
			return root, err
		}
	}
	if childNode != nil && len(childNode.entries) == 0 {
		pf.releasePages([]uint64{childID})
		return 0, nil
	}
	return childID, nil
}

// btreeSetRoot rewrites one page's root flag.
func (pf *PagedFile) btreeSetRoot(id uint64, root bool) error {
	p, err := pf.readPage(id)
	if err != nil {
		return err
	}
	node, err := btreeNodeFromPage(p)
	if err != nil {
		return err
	}
	if node.root == root {
		return nil
	}
	node.root = root
	if err := btreeWriteNode(p, node); err != nil {
		return err
	}
	return pf.writePageDirty(id, p)
}

// btreeNodeFits reports whether a node still fits one page.
func btreeNodeFits(n *btreeNode, pageSize int) bool {
	scratch := newPageSized(n.id, pageSize)
	return btreeWriteNode(scratch, n) == nil
}

func uniqueIDs(ids []uint64) []uint64 {
	if len(ids) < 2 {
		return ids
	}
	out := ids[:1]
	for _, id := range ids[1:] {
		if id != out[len(out)-1] {
			out = append(out, id)
		}
	}
	return out
}

// btreePrefix returns the values of every key starting with prefix, in key
// order. Leaf-chain scan; used by JSON path index equality lookups.
func (pf *PagedFile) btreePrefix(root uint64, prefix []byte) ([]uint64, error) {
	if root == 0 {
		return nil, nil
	}
	// 从可能包含前缀的叶子开始，避免每次前缀查询都从最左叶扫描。
	node, err := pf.btreeFindLeaf(root, string(prefix))
	if err != nil {
		return nil, err
	}
	if node == nil {
		return nil, nil
	}
	var out []uint64
	for node != nil {
		for _, e := range node.entries {
			key := []byte(e.key)
			if len(key) < len(prefix) {
				if string(key) < string(prefix) {
					continue
				}
			}
			if len(key) < len(prefix) || string(key[:len(prefix)]) != string(prefix) {
				if string(key) > string(prefix) && !hasPrefixBytes(key, prefix) {
					return out, nil
				}
				continue
			}
			out = append(out, e.rowIDs...)
		}
		if !validPageID(node.next) {
			break
		}
		p, err := pf.readPage(node.next)
		if err != nil {
			return nil, err
		}
		if node, err = btreeNodeFromPage(p); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// btreeScanPrefix walks the leaf chain from the prefix position and invokes fn
// for every key that starts with prefix. Returning false stops the scan.
func (pf *PagedFile) btreeScanPrefix(root uint64, prefix string, fn func(key string, ids []uint64) bool) error {
	if root == 0 {
		return nil
	}
	node, err := pf.btreeFindLeaf(root, prefix)
	if err != nil {
		return err
	}
	for node != nil {
		for _, e := range node.entries {
			if strings.HasPrefix(e.key, prefix) {
				if !fn(e.key, e.rowIDs) {
					return nil
				}
				continue
			}
			if e.key > prefix {
				return nil
			}
		}
		if !validPageID(node.next) {
			return nil
		}
		p, err := pf.readPage(node.next)
		if err != nil {
			return err
		}
		if node, err = btreeNodeFromPage(p); err != nil {
			return err
		}
	}
	return nil
}

func hasPrefixBytes(b, prefix []byte) bool {
	return len(b) >= len(prefix) && string(b[:len(prefix)]) == string(prefix)
}

// btreeScanRange returns every value whose full key falls in [lo,hi]. nil
// bounds mean unbounded on that side; inclusivity flags control the ends.
func (pf *PagedFile) btreeScanRange(root uint64, lo, hi []byte, loInc, hiInc bool) ([]uint64, error) {
	if root == 0 {
		return nil, nil
	}
	node, err := pf.btreeFirstLeaf(root)
	if err != nil {
		return nil, err
	}
	var out []uint64
	for node != nil {
		for _, e := range node.entries {
			key := []byte(e.key)
			if lo != nil {
				c := bytesCompare(key, lo)
				if c < 0 || (c == 0 && !loInc) {
					continue
				}
			}
			if hi != nil {
				c := bytesCompare(key, hi)
				if c > 0 || (c == 0 && !hiInc) {
					return out, nil
				}
			}
			out = append(out, e.rowIDs...)
		}
		if !validPageID(node.next) {
			break
		}
		p, err := pf.readPage(node.next)
		if err != nil {
			return nil, err
		}
		if node, err = btreeNodeFromPage(p); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func bytesCompare(a, b []byte) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	}
	return 0
}
