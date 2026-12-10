// SPDX-License-Identifier: MIT

package engine

// On-disk B+ tree index pages. Each index owns a root page stored in a
// state payload, so the index and its rows commit in one WAL transaction.
// and the legacy reference engine can still open the database. The tree stores
// normalised key strings mapped to logical row IDs; row values live in the
// table pages and MVCC visibility is resolved after a tree lookup.
//
// Page layout (8192 bytes, PageHeader first):
//
//	payload[0:4]  magic "NBTR"
//	payload[4]    node kind: 1 = leaf, 2 = internal
//	payload[5]    flags (bit 0 = root)
//	payload[6:8]  key count
//	payload[8:16] = leaf next; unused for internal
//	payload[16:24] = leaf prev; unused for internal
//	entries start at 24:
//	  leaf entry:     u16 keyLen, key bytes, u16 rowIDCount, rowIDCount*u64
//	  internal entry: u16 keyLen, key bytes, u64 child page
//	Internal keys are the smallest key in the corresponding child subtree.
//	A search picks the rightmost entry whose key <= search key.

import (
	"encoding/binary"
	"fmt"
	"sort"
)

const (
	btreeMagicBytes = "NBTR"
	btreeLeaf       = byte(1)
	btreeInternal   = byte(2)
	btreeRootFlag   = byte(1)
	btreeEntryStart = 24
	btreeMaxKeyLen  = 4096
	btreeMaxRowIDs  = 1024
)

var btreeMagic = [4]byte{'N', 'B', 'T', 'R'}

type btreeEntry struct {
	key    string
	rowIDs []uint64 // leaf payload
	child  uint64   // internal payload
}

type btreeNode struct {
	id      uint64
	kind    byte
	root    bool
	next    uint64 // leaf sibling chain
	prev    uint64
	entries []btreeEntry
}

func asBTreePage(p Page, kind byte, root bool) Page {
	h := p.header()
	h.PageType = PageIndex
	h.HeaderVersion = 1
	h.PayloadSize = uint32(len(p) - pageHeaderSize)
	p.setHeader(h)
	payload := p.payload()
	copy(payload[:4], btreeMagic[:])
	payload[4] = kind
	if root {
		payload[5] = btreeRootFlag
	} else {
		payload[5] = 0
	}
	putU16(payload, 6, 0)
	return p
}

func btreeNodeFromPage(p Page) (*btreeNode, error) {
	h := p.header()
	if h.PageType != PageIndex {
		return nil, fmt.Errorf("page %d is not a B+ tree index page", h.PageID)
	}
	payload := p.payload()
	if len(payload) < btreeEntryStart || string(payload[:4]) != btreeMagicBytes {
		return nil, fmt.Errorf("page %d has no B+ tree magic", h.PageID)
	}
	kind := payload[4]
	if kind != btreeLeaf && kind != btreeInternal {
		return nil, fmt.Errorf("page %d has invalid B+ tree node kind %d", h.PageID, kind)
	}
	n := &btreeNode{
		id:   h.PageID,
		kind: kind,
		root: payload[5]&btreeRootFlag != 0,
		next: getU64(payload, 8),
		prev: getU64(payload, 16),
	}
	count := int(getU16(payload, 6))
	off := btreeEntryStart
	for i := 0; i < count; i++ {
		if off+2 > len(payload) {
			return nil, fmt.Errorf("truncated B+ tree entry on page %d", h.PageID)
		}
		keyLen := int(getU16(payload, off))
		off += 2
		if keyLen > btreeMaxKeyLen || off+keyLen > len(payload) {
			return nil, fmt.Errorf("invalid B+ tree key length on page %d", h.PageID)
		}
		key := string(payload[off : off+keyLen])
		off += keyLen
		if kind == btreeLeaf {
			if off+2 > len(payload) {
				return nil, fmt.Errorf("truncated B+ tree row ids on page %d", h.PageID)
			}
			countIDs := int(getU16(payload, off))
			off += 2
			if countIDs > btreeMaxRowIDs || off+countIDs*8 > len(payload) {
				return nil, fmt.Errorf("invalid B+ tree row id count on page %d", h.PageID)
			}
			ids := make([]uint64, countIDs)
			for j := 0; j < countIDs; j++ {
				ids[j] = binary.LittleEndian.Uint64(payload[off:])
				off += 8
			}
			n.entries = append(n.entries, btreeEntry{key: key, rowIDs: ids})
		} else {
			if off+8 > len(payload) {
				return nil, fmt.Errorf("truncated B+ tree child on page %d", h.PageID)
			}
			child := binary.LittleEndian.Uint64(payload[off:])
			off += 8
			n.entries = append(n.entries, btreeEntry{key: key, child: child})
		}
	}
	return n, nil
}

// btreeWriteNode serialises a node into its page. Callers handle WAL hook and
// page allocation; this function only writes bytes.
func btreeWriteNode(p Page, n *btreeNode) error {
	asBTreePage(p, n.kind, n.root)
	payload := p.payload()
	if len(n.entries) > 0xffff {
		return fmt.Errorf("B+ tree node has too many entries")
	}
	putU16(payload, 6, uint16(len(n.entries)))
	if n.kind == btreeLeaf {
		putU64(payload, 8, n.next)
		putU64(payload, 16, n.prev)
	}
	off := btreeEntryStart
	for _, e := range n.entries {
		if len(e.key) > btreeMaxKeyLen {
			return fmt.Errorf("B+ tree key too long")
		}
		if off+2+len(e.key) > len(payload) {
			return fmt.Errorf("B+ tree page %d overflows", n.id)
		}
		putU16(payload, off, uint16(len(e.key)))
		off += 2
		copy(payload[off:], e.key)
		off += len(e.key)
		if n.kind == btreeLeaf {
			if len(e.rowIDs) > btreeMaxRowIDs || off+2+len(e.rowIDs)*8 > len(payload) {
				return fmt.Errorf("B+ tree page %d overflows", n.id)
			}
			putU16(payload, off, uint16(len(e.rowIDs)))
			off += 2
			for _, id := range e.rowIDs {
				binary.LittleEndian.PutUint64(payload[off:], id)
				off += 8
			}
		} else {
			if off+8 > len(payload) {
				return fmt.Errorf("B+ tree page %d overflows", n.id)
			}
			binary.LittleEndian.PutUint64(payload[off:], e.child)
			off += 8
		}
	}
	return nil
}

// btreeFindLeaf descends from root to a leaf. Internal entries hold the
// smallest key of each child subtree, so the route is the last entry whose
// key is <= the search key (or the first entry when the key is smaller).
func (pf *PagedFile) btreeFindLeaf(root uint64, key string) (*btreeNode, error) {
	id := root
	seen := map[uint64]bool{}
	for validPageID(id) {
		if seen[id] {
			return nil, fmt.Errorf("cyclic B+ tree at page %d", id)
		}
		seen[id] = true
		p, err := pf.readPage(id)
		if err != nil {
			return nil, err
		}
		n, err := btreeNodeFromPage(p)
		if err != nil {
			return nil, err
		}
		if n.kind == btreeLeaf {
			return n, nil
		}
		if len(n.entries) == 0 {
			return nil, fmt.Errorf("B+ tree node %d has no children", id)
		}
		idx := sort.Search(len(n.entries), func(i int) bool { return compareIndexKeys(n.entries[i].key, key) > 0 })
		if idx > 0 {
			idx--
		}
		id = n.entries[idx].child
	}
	return nil, fmt.Errorf("invalid B+ tree child page")
}

// btreeLookup returns the row ids for one exact key.
func (pf *PagedFile) btreeLookup(root uint64, key string) ([]uint64, error) {
	leaf, err := pf.btreeFindLeaf(root, key)
	if err != nil {
		return nil, err
	}
	for _, e := range leaf.entries {
		if e.key == key {
			return append([]uint64(nil), e.rowIDs...), nil
		}
	}
	return nil, nil
}

// btreeFirstLeaf descends to the leftmost leaf of the tree.
func (pf *PagedFile) btreeFirstLeaf(root uint64) (*btreeNode, error) {
	id := root
	seen := map[uint64]bool{}
	for validPageID(id) {
		if seen[id] {
			return nil, fmt.Errorf("cyclic B+ tree at page %d", id)
		}
		seen[id] = true
		p, err := pf.readPage(id)
		if err != nil {
			return nil, err
		}
		n, err := btreeNodeFromPage(p)
		if err != nil {
			return nil, err
		}
		if n.kind == btreeLeaf {
			return n, nil
		}
		if len(n.entries) == 0 {
			return nil, fmt.Errorf("B+ tree node %d has no children", id)
		}
		id = n.entries[0].child
	}
	return nil, fmt.Errorf("invalid B+ tree child page")
}

// btreeRange walks the leaf chain and collects every key satisfying probe.
// Comparisons with an upper bound start at the leftmost leaf; other operators
// start at the leaf containing the lower bound. Leaf keys are sorted, so the
// walk stops as soon as a key can no longer satisfy the predicate.
func (pf *PagedFile) btreeRange(root uint64, probe *indexProbe) ([]uint64, error) {
	if !validPageID(root) {
		return nil, nil
	}
	var (
		leaf *btreeNode
		err  error
	)
	switch probe.op {
	case "<", "<=":
		leaf, err = pf.btreeFirstLeaf(root)
	default:
		leaf, err = pf.btreeFindLeaf(root, indexValueKey(probe.lo))
	}
	if err != nil {
		return nil, err
	}
	var out []uint64
	seen := map[uint64]bool{}
	for validPageID(leaf.id) {
		if seen[leaf.id] {
			return nil, fmt.Errorf("cyclic B+ tree leaf chain at %d", leaf.id)
		}
		seen[leaf.id] = true
		stop := false
		for _, e := range leaf.entries {
			if keyInRange(e.key, probe) {
				out = append(out, e.rowIDs...)
				continue
			}
			// Once a key is beyond the probe's bound, later keys cannot match.
			switch probe.op {
			case "<", "<=":
				if compareIndexKeys(e.key, indexValueKey(probe.lo)) >= 0 {
					stop = true
				}
			case "BETWEEN":
				if compareIndexKeys(e.key, indexValueKey(probe.hi)) > 0 {
					stop = true
				}
			}
			if stop {
				break
			}
		}
		if stop || !validPageID(leaf.next) {
			break
		}
		p, err := pf.readPage(leaf.next)
		if err != nil {
			return nil, err
		}
		leaf, err = btreeNodeFromPage(p)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// btreeBuildInput is one index entry to insert into a freshly built tree.
type btreeBuildInput struct {
	key   string
	rowID uint64
}

// btreeBuild writes a balanced B+ tree for sorted inputs. It returns the new
// root page id and every page id it allocated, so callers can release the old
// tree on commit. Leaves are linked left-to-right for range scans.
func (pf *PagedFile) btreeBuild(inputs []btreeBuildInput) (uint64, []uint64, error) {
	sort.Slice(inputs, func(i, j int) bool {
		if c := compareIndexKeys(inputs[i].key, inputs[j].key); c != 0 {
			return c < 0
		}
		return inputs[i].rowID < inputs[j].rowID
	})

	// Group by key into leaf entries. Each leaf entry carries every row id
	// for one key; entries are packed into leaves without splitting a key.
	type group struct {
		key    string
		rowIDs []uint64
		size   int
	}
	groups := make([]group, 0, len(inputs))
	for _, in := range inputs {
		if len(groups) > 0 && groups[len(groups)-1].key == in.key {
			g := &groups[len(groups)-1]
			duplicate := false
			for _, id := range g.rowIDs {
				if id == in.rowID {
					duplicate = true
					break
				}
			}
			if duplicate {
				continue
			}
			g.rowIDs = append(g.rowIDs, in.rowID)
			g.size += 8
		} else {
			groups = append(groups, group{key: in.key, rowIDs: []uint64{in.rowID}, size: 2 + len(in.key) + 2 + 8})
		}
	}
	for i := range groups {
		sort.Slice(groups[i].rowIDs, func(a, b int) bool { return groups[i].rowIDs[a] < groups[i].rowIDs[b] })
	}

	allocated := make([]uint64, 0)
	newLeaf := func() (uint64, Page, error) {
		id, p, err := pf.allocatePage()
		if err != nil {
			return 0, nil, err
		}
		allocated = append(allocated, id)
		return id, p, nil
	}
	writeLeaf := func(id uint64, p Page, entries []btreeEntry, next, prev uint64, root bool) error {
		n := &btreeNode{id: id, kind: btreeLeaf, root: root, next: next, prev: prev, entries: entries}
		if err := btreeWriteNode(p, n); err != nil {
			return err
		}
		return pf.writePage(id, p)
	}

	// Pack leaf entries. An empty tree still gets one empty leaf root.
	type leafRef struct {
		id      uint64
		first   string
		entries []btreeEntry
	}
	leaves := make([]leafRef, 0)
	// Sizes are measured in payload bytes; entries start at btreeEntryStart
	// within the payload, whose length is pageSize - pageHeaderSize.
	payloadSize := pf.pageSize - pageHeaderSize
	cur := make([]btreeEntry, 0)
	curSize := btreeEntryStart
	flushLeaf := func(root bool) error {
		id, p, err := newLeaf()
		if err != nil {
			return err
		}
		prev := uint64(0)
		if len(leaves) > 0 {
			prev = leaves[len(leaves)-1].id
		}
		if err := writeLeaf(id, p, cur, invalidPageID, prev, root); err != nil {
			return err
		}
		if prev != 0 {
			pp, err := pf.readPage(prev)
			if err != nil {
				return err
			}
			pn, err := btreeNodeFromPage(pp)
			if err != nil {
				return err
			}
			pn.next = id
			if err := btreeWriteNode(pp, pn); err != nil {
				return err
			}
			if err := pf.writePage(prev, pp); err != nil {
				return err
			}
		}
		first := ""
		if len(cur) > 0 {
			first = cur[0].key
		}
		leaves = append(leaves, leafRef{id: id, first: first, entries: cur})
		cur = nil
		curSize = btreeEntryStart
		return nil
	}
	for _, g := range groups {
		entry := btreeEntry{key: g.key, rowIDs: g.rowIDs}
		need := 2 + len(g.key) + 2 + len(g.rowIDs)*8
		if len(cur) > 0 && curSize+need > payloadSize {
			if err := flushLeaf(false); err != nil {
				return 0, nil, err
			}
		}
		cur = append(cur, entry)
		curSize += need
	}
	if len(leaves) == 0 || len(cur) > 0 {
		if err := flushLeaf(true); err != nil {
			return 0, nil, err
		}
	}

	// Build internal levels upward until a single root remains.
	level := make([]leafRef, len(leaves))
	copy(level, leaves)
	for len(level) > 1 {
		nextLevel := make([]leafRef, 0)
		curEntries := make([]btreeEntry, 0)
		curBytes := btreeEntryStart
		flushInternal := func(root bool) error {
			id, p, err := pf.allocatePage()
			if err != nil {
				return err
			}
			allocated = append(allocated, id)
			n := &btreeNode{id: id, kind: btreeInternal, root: root, entries: curEntries}
			if err := btreeWriteNode(p, n); err != nil {
				return err
			}
			if err := pf.writePage(id, p); err != nil {
				return err
			}
			first := ""
			if len(curEntries) > 0 {
				first = curEntries[0].key
			}
			nextLevel = append(nextLevel, leafRef{id: id, first: first})
			curEntries = nil
			curBytes = btreeEntryStart
			return nil
		}
		for _, child := range level {
			need := 2 + len(child.first) + 8
			if len(curEntries) > 0 && curBytes+need > payloadSize {
				if err := flushInternal(false); err != nil {
					return 0, nil, err
				}
			}
			curEntries = append(curEntries, btreeEntry{key: child.first, child: child.id})
			curBytes += need
		}
		if len(curEntries) > 0 {
			if err := flushInternal(true); err != nil {
				return 0, nil, err
			}
		}
		level = nextLevel
	}
	return level[0].id, allocated, nil
}

// btreeReleaseTree frees every page of a tree rooted at root.
func (pf *PagedFile) btreeReleaseTree(root uint64) {
	seen := map[uint64]bool{}
	var walk func(uint64)
	walk = func(id uint64) {
		if !validPageID(id) || seen[id] {
			return
		}
		seen[id] = true
		p, err := pf.readPage(id)
		if err != nil {
			return
		}
		n, err := btreeNodeFromPage(p)
		if err != nil {
			return
		}
		if n.kind == btreeInternal {
			for _, e := range n.entries {
				walk(e.child)
			}
		}
		pf.pushFree(id)
	}
	walk(root)
}
