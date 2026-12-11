// SPDX-License-Identifier: MIT

package engine

// Runtime index support. Index metadata is persisted in NST1/NCAT1; the
// lookup maps are rebuilt from the current table view and invalidated on
// mutation. This keeps transaction copy-on-write views independent while
// letting equality predicates and UNIQUE checks use hash lookups.

import (
	"fmt"
	"math/big"
	"sort"
	"strings"
)

const hiddenUniquePrefix = "__nemo_unique__"

// singlePrimaryKeyColumn returns the table's single PRIMARY KEY column, or ""
// for composite keys (those stay validation-only for now).
func singlePrimaryKeyColumn(t *Table) string {
	if t == nil {
		return ""
	}
	if len(t.PrimaryKey) == 1 {
		return t.PrimaryKey[0]
	}
	if len(t.PrimaryKey) > 1 {
		return ""
	}
	name := ""
	for _, c := range t.Cols {
		if !c.PrimaryKey {
			continue
		}
		if name != "" {
			return ""
		}
		name = c.Name
	}
	return name
}

func hiddenUniqueIndexName(table, column string) string {
	return hiddenUniquePrefix + bareTableName(table) + "__" + column
}

func indexValueKey(v Value) string {
	if v.IsNull() {
		return "\x00NULL"
	}
	// Text literals are TEXT while VARCHAR/CHAR columns keep their declared
	// kind; normalise all text kinds so index equality matches.
	if isTextKind(v.Kind) {
		return "T:" + v.S
	}
	// Numeric literals may be BIGINT while the stored column is INTEGER;
	// normalise numeric kinds so equality lookups match across representations.
	if isNumericKind(v.Kind) {
		if r := numericRat(v); r != nil {
			return "N:" + r.RatString()
		}
	}
	return fmt.Sprintf("%d:%s", uint16(v.Kind), v.String())
}

func (d *DB) tableIndexes(table string) []*IndexMeta {
	d.mu.RLock()
	out := make([]*IndexMeta, 0)
	for _, idx := range d.indexes {
		if idx.Table == table {
			out = append(out, idx)
		}
	}
	d.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ensureIndexCache builds hash lookups for every index declared on the table.
// The cache is tied to the table view, so a transaction-private copy never
// observes entries added by another transaction.
func (d *DB) ensureIndexCache(t *Table) {
	indexes := d.tableIndexes(t.Name)
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(indexes) == 0 {
		t.indexCache = nil
		return
	}
	if t.indexCache != nil {
		complete := true
		for _, idx := range indexes {
			if _, ok := t.indexCache[idx.Name]; !ok {
				complete = false
				break
			}
		}
		if complete {
			return
		}
	}
	cache := make(map[string]map[string][]uint64, len(indexes))
	for _, idx := range indexes {
		cache[idx.Name] = make(map[string][]uint64)
	}
	columns := make(map[string]int, len(t.Cols))
	for i, c := range t.Cols {
		columns[c.Name] = i
	}
	for row := range t.Rows {
		if !isRowVisible(t.Flags, row) {
			continue
		}
		values, err := t.rowAt(row)
		if err != nil {
			continue
		}
		for _, idx := range indexes {
			ci, ok := columns[strings.ToLower(idx.Column)]
			if !ok || ci >= len(values) {
				continue
			}
			key := indexValueKey(values[ci])
			cache[idx.Name][key] = append(cache[idx.Name][key], t.RowIDs[row])
		}
	}
	t.indexCache = cache
}

// validateIndexColumn checks the column exists and, for a unique index, that
// the current rows contain no duplicate non-NULL values.
func validateIndexColumn(t *Table, column string, unique bool) error {
	t.mu.RLock()
	defer t.mu.RUnlock()
	ci := -1
	for i, c := range t.Cols {
		if strings.EqualFold(c.Name, column) {
			ci = i
			break
		}
	}
	if ci < 0 {
		return fmt.Errorf("index column %q does not exist", column)
	}
	if !unique {
		return nil
	}
	seen := map[string]bool{}
	for i := range t.Rows {
		if !isRowVisible(t.Flags, i) {
			continue
		}
		row, err := t.rowAt(i)
		if err != nil || ci >= len(row) || row[ci].IsNull() {
			continue
		}
		key := indexValueKey(row[ci])
		if seen[key] {
			return fmt.Errorf("cannot create unique index: duplicate value %q in column %q", row[ci].String(), column)
		}
		seen[key] = true
	}
	return nil
}

func invalidateIndexCache(t *Table) {
	t.mu.Lock()
	t.indexCache = nil
	t.uniqueKeys = nil
	t.rowPos = nil
	t.rowPosValid = false
	t.mu.Unlock()
}

// uniqueGroupSignature names a unique-group cache entry by its column order.
func uniqueGroupSignature(group []int) string {
	var b strings.Builder
	for i, ci := range group {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d", ci)
	}
	return b.String()
}

// ensureUniqueKeys builds the key set of every unique group once per view, so
// the INSERT conflict check is a map lookup instead of a full table scan per
// candidate row. Callers must hold t.mu.
func (d *DB) ensureUniqueKeys(t *Table, groups [][]int) map[string]map[string]struct{} {
	if len(groups) == 0 {
		return nil
	}
	if t.uniqueKeys == nil {
		t.uniqueKeys = make(map[string]map[string]struct{}, len(groups))
	}
	for _, group := range groups {
		sig := uniqueGroupSignature(group)
		if _, ok := t.uniqueKeys[sig]; ok {
			continue
		}
		set := make(map[string]struct{})
		for k := range t.Flags {
			if !isRowVisible(t.Flags, k) {
				continue
			}
			row, err := t.rowAt(k)
			if err != nil {
				continue
			}
			if key, ok := compositeKey(row, group); ok {
				set[key] = struct{}{}
			}
		}
		t.uniqueKeys[sig] = set
	}
	return t.uniqueKeys
}

// addInsertedCaches extends the per-view caches with one freshly appended row.
// Callers must hold t.mu and must not have pending ON CONFLICT updates.
func (d *DB) addInsertedCaches(t *Table, pos int, row Row, groups [][]int, keys map[string]map[string]struct{}) {
	for _, group := range groups {
		if set := keys[uniqueGroupSignature(group)]; set != nil {
			if key, ok := compositeKey(row, group); ok {
				set[key] = struct{}{}
			}
		}
	}
	if t.indexCache == nil {
		return
	}
	for _, idx := range d.tableIndexes(t.Name) {
		cache := t.indexCache[idx.Name]
		if cache == nil {
			continue
		}
		ci := -1
		for j, c := range t.Cols {
			if strings.EqualFold(c.Name, idx.Column) {
				ci = j
				break
			}
		}
		if ci < 0 || ci >= len(row) {
			continue
		}
		key := indexValueKey(row[ci])
		cache[key] = append(cache[key], t.RowIDs[pos])
	}
	if t.rowPosValid && t.rowPos != nil {
		t.rowPos[t.RowIDs[pos]] = pos
	}
}

// indexProbe describes a recognised single-column predicate. Op is one of
// "=", ">", ">=", "<", "<=", "BETWEEN"; Lo/Hi hold the comparison bounds
// (for "=" only Lo is set).
type indexProbe struct {
	table  string
	column string
	op     string
	lo     Value
	hi     Value
}

// probeSimple extracts a column-vs-literal comparison and normalises it so the
// column is always on the left (flipping the operator when necessary).
func (d *DB) probeSimple(s *xselect, e xexpr, env *evalEnv) (*indexProbe, bool) {
	b, ok := e.(*binaryExpr)
	if !ok {
		return nil, false
	}
	flip := map[string]string{"<": ">", "<=": ">=", ">": "<", ">=": "<="}
	op := b.Op
	var col *colExpr
	var valueExpr xexpr
	if c, ok := b.L.(*colExpr); ok {
		col, valueExpr = c, b.R
	} else if c, ok := b.R.(*colExpr); ok {
		col, valueExpr = c, b.L
		if f, ok := flip[op]; ok {
			op = f
		}
	} else {
		return nil, false
	}
	switch op {
	case "=", ">", ">=", "<", "<=":
	default:
		return nil, false
	}
	switch valueExpr.(type) {
	case *litExpr, *paramExpr:
	default:
		return nil, false
	}
	alias := s.From[0].Name
	if s.From[0].Alias != "" {
		alias = s.From[0].Alias
	}
	if col.Table != "" && !strings.EqualFold(col.Table, alias) && !strings.EqualFold(col.Table, s.From[0].Name) {
		return nil, false
	}
	v, err := evalX(valueExpr, &rowCtx{}, env)
	if err != nil {
		return nil, false
	}
	for _, idx := range d.tableIndexes(s.From[0].Name) {
		if strings.EqualFold(idx.Column, col.Name) {
			return &indexProbe{table: s.From[0].Name, column: col.Name, op: op, lo: v}, true
		}
	}
	return nil, false
}

func (d *DB) probeIndex(s *xselect, args []any, tx *Tx, env *evalEnv) *indexProbe {
	if s.Where == nil || len(s.From) != 1 || s.From[0].Sub != nil {
		return nil
	}
	// Equality / range comparisons.
	if p, ok := d.probeSimple(s, s.Where, env); ok {
		return p
	}
	// BETWEEN low AND high (e.g. "score BETWEEN 10 AND 20").
	if bt, ok := s.Where.(*betweenExpr); ok && !bt.Not {
		col, ok := bt.E.(*colExpr)
		if !ok {
			return nil
		}
		switch bt.Lo.(type) {
		case *litExpr, *paramExpr:
		default:
			return nil
		}
		switch bt.Hi.(type) {
		case *litExpr, *paramExpr:
		default:
			return nil
		}
		alias := s.From[0].Name
		if s.From[0].Alias != "" {
			alias = s.From[0].Alias
		}
		if col.Table != "" && !strings.EqualFold(col.Table, alias) && !strings.EqualFold(col.Table, s.From[0].Name) {
			return nil
		}
		lo, err := evalX(bt.Lo, &rowCtx{}, env)
		if err != nil {
			return nil
		}
		hi, err := evalX(bt.Hi, &rowCtx{}, env)
		if err != nil {
			return nil
		}
		for _, idx := range d.tableIndexes(s.From[0].Name) {
			if strings.EqualFold(idx.Column, col.Name) {
				return &indexProbe{table: s.From[0].Name, column: col.Name, op: "BETWEEN", lo: lo, hi: hi}
			}
		}
	}
	_ = tx
	return nil
}

// compareIndexKeys compares two normalised index keys numerically when both
// are numeric, otherwise lexicographically. It mirrors compareValues so range
// probes return the same rows a full scan with WHERE would.
func compareIndexKeys(a, b string) int {
	an, aok := numericIndexKey(a)
	bn, bok := numericIndexKey(b)
	if aok && bok {
		return an.Cmp(bn)
	}
	return strings.Compare(a, b)
}

func numericIndexKey(key string) (*big.Rat, bool) {
	if !strings.HasPrefix(key, "N:") {
		return nil, false
	}
	r, ok := new(big.Rat).SetString(strings.TrimPrefix(key, "N:"))
	return r, ok
}

// keyInRange reports whether a normalised index key satisfies the probe.
// NULL keys never satisfy a range/equality probe (SQL three-valued logic).
func keyInRange(key string, p *indexProbe) bool {
	if key == "\x00NULL" {
		return false
	}
	cmp := compareIndexKeys(key, indexValueKey(p.lo))
	switch p.op {
	case "=":
		return cmp == 0
	case ">":
		return cmp > 0
	case ">=":
		return cmp >= 0
	case "<":
		return cmp < 0
	case "<=":
		return cmp <= 0
	case "BETWEEN":
		return cmp >= 0 && compareIndexKeys(key, indexValueKey(p.hi)) <= 0
	}
	return false
}

// indexCandidates returns the set of row positions matching the predicate, or
// nil when the query cannot use an index. An empty (non-nil) set means the
// index was used and no row matches.
func (d *DB) indexCandidates(s *xselect, args []any, tx *Tx, env *evalEnv) (map[int]bool, string) {
	probe := d.probeIndex(s, args, tx, env)
	if probe == nil {
		return nil, ""
	}
	t, err := d.readTable(probe.table, tx)
	if err != nil {
		return nil, ""
	}
	indexes := d.tableIndexes(probe.table)

	// A B+ tree is materialised at commit time. Only the shared table (the
	// current committed state) may use it: a private view with its own writes
	// or an older snapshot falls back to the in-memory hash cache so read-
	// your-own-writes and statement snapshots stay correct.
	d.mu.RLock()
	shared := d.tables[probe.table]
	d.mu.RUnlock()
	treeOK := shared != nil && t == shared
	if treeOK {
		t.mu.RLock()
		treeOK = len(t.dirty) == 0
		t.mu.RUnlock()
	}
	if treeOK {
		for _, idx := range indexes {
			if strings.EqualFold(idx.Column, probe.column) && !validPageID(idx.RootPage) {
				treeOK = false
				break
			}
		}
	}
	if !treeOK {
		d.ensureIndexCache(t)
	}
	t.mu.Lock()
	rowPos := t.ensureRowPositionsLocked()
	t.mu.Unlock()
	t.mu.RLock()
	defer t.mu.RUnlock()

	out := map[int]bool{}
	for _, idx := range indexes {
		if !strings.EqualFold(idx.Column, probe.column) {
			continue
		}
		if treeOK && validPageID(idx.RootPage) {
			var ids []uint64
			var err error
			if probe.op == "=" {
				ids, err = d.pagesOf(t).btreeLookup(idx.RootPage, indexValueKey(probe.lo))
			} else {
				ids, err = d.pagesOf(t).btreeRange(idx.RootPage, probe)
			}
			if err != nil {
				continue
			}
			for _, id := range ids {
				if pos, ok := rowPos[id]; ok {
					out[pos] = true
				}
			}
			continue
		}
		// Legacy in-memory hash fallback for indexes whose B+ tree has not
		// been built yet (e.g. a freshly created index before the first Flush).
		if t.indexCache == nil {
			continue
		}
		keys, ok := t.indexCache[idx.Name]
		if !ok {
			continue
		}
		if probe.op == "=" {
			for _, id := range keys[indexValueKey(probe.lo)] {
				if pos, ok := rowPos[id]; ok {
					out[pos] = true
				}
			}
			continue
		}
		for key, ids := range keys {
			if !keyInRange(key, probe) {
				continue
			}
			for _, id := range ids {
				if pos, ok := rowPos[id]; ok {
					out[pos] = true
				}
			}
		}
	}
	return out, probe.table
}

func (d *DB) uniqueColumnIndexes(t *Table) []int {
	d.mu.RLock()
	indexes := make([]*IndexMeta, 0, len(d.indexes))
	for _, idx := range d.indexes {
		if idx.Table == t.Name && idx.Unique {
			indexes = append(indexes, idx)
		}
	}
	d.mu.RUnlock()
	columns := []int{}
	seen := map[int]bool{}
	for i, c := range t.Cols {
		if c.PrimaryKey || c.Unique {
			if !seen[i] {
				seen[i] = true
				columns = append(columns, i)
			}
		}
	}
	for _, idx := range indexes {
		for i, c := range t.Cols {
			if strings.EqualFold(c.Name, idx.Column) && !seen[i] {
				seen[i] = true
				columns = append(columns, i)
			}
		}
	}
	return columns
}

// validateUnique checks uniqueness after UPDATE. Rows that were not touched
// cannot introduce a new conflict unless paired with a touched row.
func (d *DB) compositeUniqueGroups(name string) [][]string {
	d.mu.RLock()
	shared := d.tables[name]
	var groups [][]string
	if shared != nil {
		if len(shared.PrimaryKey) > 0 {
			groups = append(groups, append([]string(nil), shared.PrimaryKey...))
		}
		for _, g := range shared.UniqueGroups {
			groups = append(groups, append([]string(nil), g...))
		}
	}
	d.mu.RUnlock()
	return groups
}

func (d *DB) validateUnique(t *Table, changed map[int]bool) error {
	columns := d.uniqueColumnIndexes(t)
	groups := d.compositeUniqueGroups(t.Name)
	if len(columns) == 0 && len(groups) == 0 {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, ci := range columns {
		seen := map[string]int{}
		for i := range t.Rows {
			if !isRowVisible(t.Flags, i) {
				continue
			}
			row, err := t.rowAt(i)
			if err != nil || ci >= len(row) || row[ci].IsNull() {
				continue
			}
			key := indexValueKey(row[ci])
			if prev, ok := seen[key]; ok {
				if changed[i] || changed[prev] {
					return wrapError(ErrorConstraint, ErrConstraint, "UNIQUE constraint failed: %s.%s", t.Name, t.Cols[ci].Name)
				}
			} else {
				seen[key] = i
			}
		}
	}
	for _, names := range groups {
		idx := make([]int, 0, len(names))
		for _, name := range names {
			for j, c := range t.Cols {
				if strings.EqualFold(c.Name, name) {
					idx = append(idx, j)
					break
				}
			}
		}
		if len(idx) != len(names) {
			continue
		}
		seen := map[string]int{}
		for i := range t.Rows {
			if !isRowVisible(t.Flags, i) {
				continue
			}
			row, err := t.rowAt(i)
			if err != nil {
				continue
			}
			key, ok := compositeKey(row, idx)
			if !ok {
				continue
			}
			if prev, exists := seen[key]; exists {
				if changed[i] || changed[prev] {
					return wrapError(ErrorConstraint, ErrConstraint, "UNIQUE constraint failed: %s(%s)", t.Name, strings.Join(names, ", "))
				}
			} else {
				seen[key] = i
			}
		}
	}

	return nil
}

func compositeKey(row Row, cols []int) (string, bool) {
	var b strings.Builder
	for _, ci := range cols {
		if ci >= len(row) || row[ci].IsNull() {
			return "", false
		}
		b.WriteString(indexValueKey(row[ci]))
		b.WriteByte(0x1f)
	}
	return b.String(), true
}

// ensureRowPositionsLocked returns RowID -> position, rebuilding it from
// RowIDs on first use. Callers hold t.mu (write).
func (t *Table) ensureRowPositionsLocked() map[uint64]int {
	if t.rowPosValid && t.rowPos != nil {
		return t.rowPos
	}
	m := make(map[uint64]int, len(t.RowIDs))
	for i, id := range t.RowIDs {
		if id != 0 {
			m[id] = i
		}
	}
	t.rowPos = m
	t.rowPosValid = true
	return m
}

// maintainRowPositionsDeltas keeps the RowID -> position map valid across a
// commit. Deletes splice the row slices, so following positions shift by one.
// Callers hold d.mu and t.mu.
func (d *DB) maintainRowPositionsDeltas(t *Table, ds []rowDelta, before bool, removed map[uint64]int) {
	if !t.rowPosValid || t.rowPos == nil {
		return
	}
	if before {
		for _, delta := range ds {
			if delta.op != 'd' {
				continue
			}
			if pos, ok := t.rowPos[delta.rowID]; ok {
				removed[delta.rowID] = pos
			}
		}
		return
	}
	for _, delta := range ds {
		switch delta.op {
		case 'i':
			t.rowPos[delta.rowID] = len(t.RowIDs) - 1
		case 'd':
			pos, ok := removed[delta.rowID]
			if !ok {
				continue
			}
			delete(t.rowPos, delta.rowID)
			for id, p := range t.rowPos {
				if p > pos {
					t.rowPos[id] = p - 1
				}
			}
		}
	}
}

// maintainIndexCacheDeltas keeps an already-built index cache in sync with a
// commit's row deltas. before=true runs before rows change (so old update/
// delete keys can be removed); before=false runs after rows change and adds
// insert/update keys. Callers hold d.mu and t.mu.
func (d *DB) maintainIndexCacheDeltas(t *Table, ds []rowDelta, before bool) {
	if t.indexCache == nil || len(ds) == 0 {
		return
	}
	indexes := make([]*IndexMeta, 0)
	for _, idx := range d.indexes {
		if idx.Table == t.Name {
			indexes = append(indexes, idx)
		}
	}
	if len(indexes) == 0 {
		return
	}
	cols := make(map[string]int, len(t.Cols))
	for i, c := range t.Cols {
		cols[strings.ToLower(c.Name)] = i
	}
	for _, delta := range ds {
		switch {
		case before && (delta.op == 'u' || delta.op == 'd'):
			pos := -1
			for i, id := range t.RowIDs {
				if id == delta.rowID {
					pos = i
					break
				}
			}
			if pos < 0 {
				continue
			}
			row, err := t.rowAt(pos)
			if err != nil {
				continue
			}
			for _, idx := range indexes {
				ci, ok := cols[strings.ToLower(idx.Column)]
				if !ok || ci >= len(row) {
					continue
				}
				key := indexValueKey(row[ci])
				cache := t.indexCache[idx.Name]
				if cache == nil {
					continue
				}
				ids := cache[key][:0]
				for _, id := range cache[key] {
					if id != delta.rowID {
						ids = append(ids, id)
					}
				}
				if len(ids) == 0 {
					delete(cache, key)
				} else {
					cache[key] = ids
				}
			}
		case !before && (delta.op == 'i' || delta.op == 'u'):
			for _, idx := range indexes {
				ci, ok := cols[strings.ToLower(idx.Column)]
				if !ok || ci >= len(delta.row) {
					continue
				}
				key := indexValueKey(delta.row[ci])
				cache := t.indexCache[idx.Name]
				if cache == nil {
					continue
				}
				cache[key] = append(cache[key], delta.rowID)
			}
		}
	}
}
