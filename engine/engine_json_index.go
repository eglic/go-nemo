// SPDX-License-Identifier: MIT

package engine

// JSON path indexes (P2): index definition is stored in the JSC1 catalog, the
// entries live in each collection's own B+ tree. Keys are order-preserving so
// equality and future range scans share one encoding:
//
//	1B value tag | value bytes | u64 docID (big endian)
//
// Paths support $.field, $.a.b, $.a[0] and multi-key arrays via $[*].

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	jsonIndexTagNull   byte = 0
	jsonIndexTagFalse  byte = 1
	jsonIndexTagTrue   byte = 2
	jsonIndexTagInt    byte = 3
	jsonIndexTagDouble byte = 4
	jsonIndexTagString byte = 6
	maxJSONPathDepth        = 32
)

type jsonIndex struct {
	Name   string
	Path   string
	Root   uint64
	Unique bool
}

type jsonPathSeg struct {
	field    string
	index    int  // >=0 explicit index, -1 none
	wildcard bool // [*] expands to every element (multikey)
}

// parseJSONIndexPath splits "$.a.b[0].c[*]" into segments.
func parseJSONIndexPath(path string) ([]jsonPathSeg, error) {
	p := strings.TrimSpace(path)
	if !strings.HasPrefix(p, "$") {
		return nil, fmt.Errorf("JSON index path must start with $: %q", path)
	}
	p = p[1:]
	var segs []jsonPathSeg
	for len(p) > 0 {
		switch p[0] {
		case '.':
			p = p[1:]
			end := 0
			for end < len(p) && p[end] != '.' && p[end] != '[' {
				end++
			}
			if end == 0 {
				return nil, fmt.Errorf("invalid JSON index path %q", path)
			}
			segs = append(segs, jsonPathSeg{field: p[:end], index: -1})
			p = p[end:]
		case '[':
			end := strings.IndexByte(p, ']')
			if end < 0 {
				return nil, fmt.Errorf("invalid JSON index path %q", path)
			}
			inner := p[1:end]
			p = p[end+1:]
			if inner == "*" {
				segs = append(segs, jsonPathSeg{index: -1, wildcard: true})
				continue
			}
			n, err := strconv.Atoi(inner)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("invalid JSON array index in %q", path)
			}
			segs = append(segs, jsonPathSeg{index: n})
		default:
			return nil, fmt.Errorf("invalid JSON index path %q", path)
		}
		if len(segs) > maxJSONPathDepth {
			return nil, fmt.Errorf("JSON index path too deep: %q", path)
		}
	}
	if len(segs) == 0 {
		return nil, fmt.Errorf("JSON index path must reference a field: %q", path)
	}
	return segs, nil
}

// collectJSONPath expands a path into scalar values (wildcards produce many).
func collectJSONPath(node *jsonNode, segs []jsonPathSeg, depth int) []*jsonNode {
	if node == nil || depth > maxJSONPathDepth {
		return nil
	}
	if len(segs) == 0 {
		if node.tag == jsonTagObject || node.tag == jsonTagArray {
			return nil
		}
		return []*jsonNode{node}
	}
	seg := segs[0]
	rest := segs[1:]
	switch {
	case seg.field != "":
		if node.tag != jsonTagObject {
			return nil
		}
		for i := range node.obj {
			if node.obj[i].key == seg.field {
				return collectJSONPath(node.obj[i].value, rest, depth+1)
			}
		}
		return nil
	case seg.wildcard:
		if node.tag != jsonTagArray {
			return nil
		}
		var out []*jsonNode
		for _, item := range node.arr {
			out = append(out, collectJSONPath(item, rest, depth+1)...)
		}
		return out
	default:
		if node.tag != jsonTagArray || seg.index < 0 || seg.index >= len(node.arr) {
			return nil
		}
		return collectJSONPath(node.arr[seg.index], rest, depth+1)
	}
}

// encodeJSONIndexKey builds the order-preserving key for one scalar value.
func encodeJSONIndexKey(node *jsonNode, docID uint64) ([]byte, error) {
	var b []byte
	switch node.tag {
	case jsonTagNull:
		b = append(b, jsonIndexTagNull)
	case jsonTagFalse:
		b = append(b, jsonIndexTagFalse)
	case jsonTagTrue:
		b = append(b, jsonIndexTagTrue)
	case jsonTagInt:
		b = append(b, jsonIndexTagInt)
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], uint64(node.i)^(1<<63))
		b = append(b, buf[:]...)
	case jsonTagDouble:
		b = append(b, jsonIndexTagDouble)
		bits := math.Float64bits(node.f)
		if bits&(1<<63) != 0 {
			bits = ^bits
		} else {
			bits ^= 1 << 63
		}
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], bits)
		b = append(b, buf[:]...)
	case jsonTagString:
		b = append(b, jsonIndexTagString)
		b = append(b, node.s...)
	default:
		return nil, nil // composite values are not indexed
	}
	if len(b) > btreeMaxKeyLen-8 {
		return nil, fmt.Errorf("JSON index key too long")
	}
	var id [8]byte
	binary.BigEndian.PutUint64(id[:], docID)
	return append(b, id[:]...), nil
}

func decodeJSONIndexDocID(key []byte) (uint64, error) {
	if len(key) < 9 {
		return 0, fmt.Errorf("invalid JSON index key")
	}
	return binary.BigEndian.Uint64(key[len(key)-8:]), nil
}

// jsonIndexDocID returns the docID suffix of an encoded key plus the value part.
func splitJSONIndexKey(key []byte) ([]byte, uint64) {
	if len(key) < 9 {
		return key, 0
	}
	return key[:len(key)-8], binary.BigEndian.Uint64(key[len(key)-8:])
}

// indexDocEntries computes the encoded keys a document contributes.
func (j *jsonEngine) indexDocEntries(c *jsonCollection, idx *jsonIndex, docID uint64, doc *jsonNode) ([][]byte, error) {
	segs, err := parseJSONIndexPath(idx.Path)
	if err != nil {
		return nil, err
	}
	values := collectJSONPath(doc, segs, 0)
	out := make([][]byte, 0, len(values))
	for _, v := range values {
		key, err := encodeJSONIndexKey(v, docID)
		if err != nil {
			return nil, err
		}
		if key != nil {
			out = append(out, key)
		}
	}
	return out, nil
}

// uniqueValueIDs returns doc ids stored under the same indexed value (keys are
// value bytes + 8-byte docID, so compare by prefix).
func (j *jsonEngine) uniqueValueIDs(idx *jsonIndex, key []byte) ([]uint64, error) {
	if idx.Root == 0 || len(key) < 9 {
		return nil, nil
	}
	return j.pf.btreePrefix(idx.Root, key[:len(key)-8])
}

// checkUniqueConflicts rejects new index entries that collide with another doc.
func (j *jsonEngine) checkUniqueConflicts(c *jsonCollection, docID uint64, doc *jsonNode) error {
	for i := range c.Indexes {
		idx := &c.Indexes[i]
		if !idx.Unique {
			continue
		}
		keys, err := j.indexDocEntries(c, idx, docID, doc)
		if err != nil {
			return err
		}
		for _, key := range keys {
			existing, err := j.uniqueValueIDs(idx, key)
			if err != nil {
				return err
			}
			for _, id := range existing {
				if id != docID {
					return wrapError(ErrorConstraint, ErrConstraint, "duplicate key for unique JSON index %q", idx.Name)
				}
			}
		}
	}
	return nil
}

func (j *jsonEngine) indexDocAdd(c *jsonCollection, docID uint64, doc *jsonNode) error {
	for i := range c.Indexes {
		idx := &c.Indexes[i]
		keys, err := j.indexDocEntries(c, idx, docID, doc)
		if err != nil {
			return err
		}
		for _, key := range keys {
			if idx.Unique {
				existing, err := j.uniqueValueIDs(idx, key)
				if err != nil {
					return err
				}
				for _, id := range existing {
					if id != docID {
						return wrapError(ErrorConstraint, ErrConstraint, "duplicate key for unique JSON index %q", idx.Name)
					}
				}
			}
			root, err := j.pf.btreePut(idx.Root, string(key), []uint64{docID}, false)
			if err != nil {
				return err
			}
			idx.Root = root
		}
	}
	return nil
}

func (j *jsonEngine) indexDocRemove(c *jsonCollection, docID uint64, doc *jsonNode) error {
	for i := range c.Indexes {
		idx := &c.Indexes[i]
		keys, err := j.indexDocEntries(c, idx, docID, doc)
		if err != nil {
			return err
		}
		for _, key := range keys {
			root, err := j.pf.btreeRemove(idx.Root, string(key), []uint64{docID})
			if err != nil {
				return err
			}
			idx.Root = root
		}
	}
	return nil
}

// CreateIndex builds an index from existing documents and stores its metadata.
// hiddenJSONKeyIndexPrefix marks the index that enforces a JSON table's
// prototype PRIMARY KEY field, so dumps can skip it and users can tell it
// apart from explicit CREATE INDEX.
const hiddenJSONKeyIndexPrefix = "__json_key__"

func hiddenJSONKeyIndexName(coll, key string) string {
	return hiddenJSONKeyIndexPrefix + coll + "__" + key
}

func (j *jsonEngine) CreateIndex(coll, name, path string, unique bool) error {
	if _, err := parseJSONIndexPath(path); err != nil {
		return err
	}
	return j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		for _, idx := range c.Indexes {
			if idx.Name == name {
				return wrapError(ErrorAlreadyExists, ErrAlreadyExists, "JSON index %q already exists", name)
			}
		}
		idx := jsonIndex{Name: name, Path: path, Unique: unique}
		if err := j.forEachDoc(c, func(docID uint64, doc *jsonNode) error {
			return j.indexDocAddTo(c, &idx, docID, doc)
		}); err != nil {
			j.pf.btreeReleaseTree(idx.Root)
			return err
		}
		c.Indexes = append(c.Indexes, idx)
		return j.persistCatalog()
	})
}

// indexDocAddTo is indexDocAdd for a not-yet-registered index.
func (j *jsonEngine) indexDocAddTo(c *jsonCollection, idx *jsonIndex, docID uint64, doc *jsonNode) error {
	keys, err := j.indexDocEntries(c, idx, docID, doc)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if idx.Unique {
			existing, err := j.uniqueValueIDs(idx, key)
			if err != nil {
				return err
			}
			for _, id := range existing {
				if id != docID {
					return wrapError(ErrorConstraint, ErrConstraint, "duplicate key for unique JSON index %q", idx.Name)
				}
			}
		}
		root, err := j.pf.btreePut(idx.Root, string(key), []uint64{docID}, false)
		if err != nil {
			return err
		}
		idx.Root = root
	}
	return nil
}

func trimDollarPath(path string, segs []jsonPathSeg) string {
	_ = segs
	p := strings.TrimSpace(path)
	return strings.TrimPrefix(p, "$.")
}

// DropIndex releases an index tree and removes its definition.
func (j *jsonEngine) DropIndex(coll, name string) error {
	return j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		for i := range c.Indexes {
			if c.Indexes[i].Name == name {
				j.deferFreeTree(c.Indexes[i].Root)
				c.Indexes = append(c.Indexes[:i], c.Indexes[i+1:]...)
				return j.persistCatalog()
			}
		}
		return wrapError(ErrorNotFound, ErrNotFound, "JSON index %q does not exist", name)
	})
}

// DropIndexByName searches all collections for an index name.
func (j *jsonEngine) DropIndexByName(name string) error {
	for _, c := range j.collections {
		for i := range c.Indexes {
			if c.Indexes[i].Name == name {
				return j.DropIndex(c.Name, name)
			}
		}
	}
	return wrapError(ErrorNotFound, ErrNotFound, "index %q does not exist", name)
}

// LookupIndex returns document ids whose indexed value equals want.
func (j *jsonEngine) LookupIndex(coll, indexName string, want *jsonNode) ([]uint64, error) {
	j.readMu.RLock()
	defer j.readMu.RUnlock()
	j.beginRead()
	defer j.endRead()
	c, err := j.Collection(coll)
	if err != nil {
		return nil, err
	}
	var idx *jsonIndex
	for i := range c.Indexes {
		if c.Indexes[i].Name == indexName {
			idx = &c.Indexes[i]
			break
		}
	}
	if idx == nil {
		return nil, wrapError(ErrorNotFound, ErrNotFound, "JSON index %q does not exist", indexName)
	}
	key, err := encodeJSONIndexKey(want, 0)
	if err != nil || key == nil {
		return nil, err
	}
	prefix := key[:len(key)-8]
	ids, err := j.pf.btreePrefix(idx.Root, prefix)
	if err != nil {
		return nil, err
	}
	// 混合类型比较按文本进行（compareValues 不做数值/字符串强制转换）：
	// 数值/布尔字面量也可能等于同文本的字符串值，并集补齐。
	if want.tag == jsonTagInt || want.tag == jsonTagDouble || want.tag == jsonTagTrue || want.tag == jsonTagFalse {
		textKey := append([]byte{jsonIndexTagString}, jsonNodeText(want)...)
		extra, err := j.pf.btreePrefix(idx.Root, textKey)
		if err != nil {
			return nil, err
		}
		ids = unionIDs(ids, extra)
	}
	return ids, nil
}

// LookupIndexRange returns document ids for a comparison on a numeric literal.
// Because cross-type comparisons use text order, all non-numeric tag groups
// (null/bool/string) must be included as candidates; the SQL WHERE pass then
// rechecks the exact comparison.
func (j *jsonEngine) LookupIndexRange(coll, indexName string, node *jsonNode, op string) ([]uint64, error) {
	j.readMu.RLock()
	defer j.readMu.RUnlock()
	j.beginRead()
	defer j.endRead()
	c, err := j.Collection(coll)
	if err != nil {
		return nil, err
	}
	var idx *jsonIndex
	for i := range c.Indexes {
		if c.Indexes[i].Name == indexName {
			idx = &c.Indexes[i]
			break
		}
	}
	if idx == nil {
		return nil, wrapError(ErrorNotFound, ErrNotFound, "JSON index %q does not exist", indexName)
	}
	if node.tag == jsonTagString {
		return j.lookupStringRange(idx, node.s, op)
	}
	if node.tag != jsonTagInt && node.tag != jsonTagDouble {
		return nil, nil
	}
	key, err := encodeJSONIndexKey(node, 0)
	if err != nil || key == nil {
		return nil, err
	}
	prefix := key[:len(key)-8]
	minSuffix := make([]byte, 8)
	maxSuffix := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	var lo, hi []byte
	var loInc, hiInc bool
	switch op {
	case ">":
		lo = append(append([]byte(nil), prefix...), maxSuffix...)
	case ">=":
		lo = append(append([]byte(nil), prefix...), minSuffix...)
		loInc = true
	case "<":
		hi = append(append([]byte(nil), prefix...), minSuffix...)
	case "<=":
		hi = append(append([]byte(nil), prefix...), maxSuffix...)
		hiInc = true
	default:
		return nil, fmt.Errorf("unsupported JSON index comparison %q", op)
	}
	ids, err := j.pf.btreeScanRange(idx.Root, lo, hi, loInc, hiInc)
	if err != nil {
		return nil, err
	}
	for _, tag := range []byte{jsonIndexTagNull, jsonIndexTagFalse, jsonIndexTagTrue, jsonIndexTagString} {
		extra, err := j.pf.btreePrefix(idx.Root, []byte{tag})
		if err != nil {
			return nil, err
		}
		ids = unionIDs(ids, extra)
	}
	return ids, nil
}

func unionIDs(a, b []uint64) []uint64 {
	if len(b) == 0 {
		return a
	}
	seen := make(map[uint64]bool, len(a)+len(b))
	out := make([]uint64, 0, len(a)+len(b))
	for _, id := range a {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, id := range b {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// forEachDoc decodes every document payload for index building.
func (j *jsonEngine) forEachDoc(c *jsonCollection, fn func(docID uint64, doc *jsonNode) error) error {
	return j.forEachRef(c, func(docID uint64, ref jsonDocRef) error {
		payload, err := j.pf.readJSONDoc(docID, ref)
		if err != nil {
			return err
		}
		doc, err := decodeJSONDocument(payload)
		if err != nil {
			return err
		}
		return fn(docID, doc)
	})
}

// lookupStringRange scans string-tag entries by text order. Other scalar types
// (bool/number) are candidates because cross-type comparisons use their text
// form; the SQL WHERE pass rechecks them.
func (j *jsonEngine) lookupStringRange(idx *jsonIndex, want, op string) ([]uint64, error) {
	ids, err := j.scanIndexValues(idx.Root, func(value []byte, _ uint64) (bool, bool) {
		if len(value) == 0 {
			return false, false
		}
		if value[0] != jsonIndexTagString {
			// null 与任何值比较都是 NULL，跳过；bool/number 按文本可能命中。
			return value[0] != jsonIndexTagNull, false
		}
		cmp := bytesCompare(value[1:], []byte(want))
		switch op {
		case ">":
			return cmp > 0, false
		case ">=":
			return cmp >= 0, false
		case "<":
			return cmp < 0, cmp >= 0
		case "<=":
			return cmp <= 0, cmp > 0
		}
		return false, true
	})
	return ids, err
}

// scanIndexValues walks leaf entries in key order.
func (j *jsonEngine) scanIndexValues(root uint64, fn func(value []byte, docID uint64) (collect bool, stop bool)) ([]uint64, error) {
	if root == 0 {
		return nil, nil
	}
	node, err := j.pf.btreeFirstLeaf(root)
	if err != nil {
		return nil, err
	}
	var ids []uint64
	for node != nil {
		for _, e := range node.entries {
			value, docID := splitJSONIndexKey([]byte(e.key))
			collect, stop := fn(value, docID)
			if collect {
				ids = append(ids, docID)
			}
			if stop {
				return ids, nil
			}
		}
		if !validPageID(node.next) {
			break
		}
		p, err := j.pf.readPage(node.next)
		if err != nil {
			return nil, err
		}
		if node, err = btreeNodeFromPage(p); err != nil {
			return nil, err
		}
	}
	return ids, nil
}
