// SPDX-License-Identifier: MIT

package engine

// Runtime index support. Index metadata is persisted in NST1/NCAT1; the
// lookup maps are rebuilt from the current table view and invalidated on
// mutation. This keeps transaction copy-on-write views independent while
// letting equality predicates and UNIQUE checks use hash lookups.

import (
	"fmt"
	"git.ziima.cn/eglic/nss-core/consts"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

const hiddenUniquePrefix = consts.NEMO_HIDDEN_UNIQUE_PREFIX

// primaryKeyColumns returns the PRIMARY KEY columns in declaration order,
// including composite table-level keys.
func primaryKeyColumns(t *Table) []string {
	if t == nil {
		return nil
	}
	if len(t.PrimaryKey) > 0 {
		return append([]string(nil), t.PrimaryKey...)
	}
	var out []string
	for _, c := range t.Cols {
		if c.PrimaryKey {
			out = append(out, c.Name)
		}
	}
	return out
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
	if isTextKind(v.Kind) || v.Kind == TypeEnum {
		return "T:" + v.String()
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

// columns returns the index key columns in order.
func (idx *IndexMeta) columns() []string {
	if len(idx.Columns) > 0 {
		return idx.Columns
	}
	if idx.Column != "" {
		return []string{idx.Column}
	}
	return nil
}

func sameColumns(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

// indexKey encodes one row's values for an index. A single column keeps the
// historic normalised key; composite keys length-prefix each part so adjacent
// values cannot run together.
func indexKey(values []Value) (string, bool) {
	if len(values) == 1 {
		return indexValueKey(values[0]), true
	}
	return encodeCompositeKey(values)
}

// encodeCompositeKey always length-prefixes each part; prefix probes reuse it
// for a leading subset of an index's columns.
func encodeCompositeKey(values []Value) (string, bool) {
	var b strings.Builder
	for _, v := range values {
		if v.IsNull() {
			return "", false
		}
		k := indexValueKey(v)
		fmt.Fprintf(&b, "%d:%s", len(k), k)
	}
	return b.String(), true
}

// splitIndexKey decodes a length-prefixed composite key into its parts.
func splitIndexKey(key string) ([]string, bool) {
	parts := make([]string, 0, 4)
	for len(key) > 0 {
		i := strings.IndexByte(key, ':')
		if i <= 0 {
			return nil, false
		}
		n, err := strconv.Atoi(key[:i])
		if err != nil || n < 0 || i+1+n > len(key) {
			return nil, false
		}
		parts = append(parts, key[i+1:i+1+n])
		key = key[i+1+n:]
	}
	return parts, true
}

// filtersMatch applies equality/range filters to decoded composite-key parts.
func filtersMatch(parts []string, filters []indexFilter) bool {
	for _, f := range filters {
		if f.pos < 0 || f.pos >= len(parts) {
			return false
		}
		cmp := compareIndexKeys(parts[f.pos], indexValueKey(f.lo))
		switch f.op {
		case "=":
			if cmp != 0 {
				return false
			}
		case ">":
			if cmp <= 0 {
				return false
			}
		case ">=":
			if cmp < 0 {
				return false
			}
		case "<":
			if cmp >= 0 {
				return false
			}
		case "<=":
			if cmp > 0 {
				return false
			}
		case "BETWEEN":
			if cmp < 0 || compareIndexKeys(parts[f.pos], indexValueKey(f.hi)) > 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// indexRowKey resolves idx's columns against a row; ok=false means the row is
// not indexable (missing column or a NULL part in a composite key).
func indexRowKey(idx *IndexMeta, row Row, cols []Column) (string, bool) {
	names := idx.columns()
	if len(names) == 0 {
		return "", false
	}
	values := make([]Value, len(names))
	for i, name := range names {
		ci := -1
		for j := range cols {
			if strings.EqualFold(cols[j].Name, name) {
				ci = j
				break
			}
		}
		if ci < 0 || ci >= len(row) {
			return "", false
		}
		values[i] = row[ci]
	}
	return indexKey(values)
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
	for row := range t.Rows {
		if !isRowVisible(t.Flags, row) {
			continue
		}
		values, err := t.rowAt(row)
		if err != nil {
			continue
		}
		for _, idx := range indexes {
			key, ok := indexRowKey(idx, values, t.Cols)
			if !ok {
				continue
			}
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

// validateCompositeUnique scans existing rows for duplicate composite keys
// before a multi-column UNIQUE index is created.
func validateCompositeUnique(t *Table, columns []string) error {
	t.mu.RLock()
	defer t.mu.RUnlock()
	idx := make([]int, 0, len(columns))
	for _, name := range columns {
		ci := -1
		for j, c := range t.Cols {
			if strings.EqualFold(c.Name, name) {
				ci = j
				break
			}
		}
		if ci < 0 {
			return fmt.Errorf("index column %q does not exist", name)
		}
		idx = append(idx, ci)
	}
	seen := map[string]bool{}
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
		if seen[key] {
			return fmt.Errorf("cannot create unique index: duplicate value in (%s)", strings.Join(columns, ", "))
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
		key, ok := indexRowKey(idx, row, t.Cols)
		if !ok {
			continue
		}
		cache[key] = append(cache[key], t.RowIDs[pos])
	}
	if t.rowPosValid && t.rowPos != nil {
		t.rowPos[t.RowIDs[pos]] = pos
	}
}

// indexProbe describes a recognised single-column predicate. Op is one of
// "=", ">", ">=", "<", "<=", "BETWEEN"; Lo/Hi hold the comparison bounds
// (for "=" only Lo is set).
const incrementalIndexMaxDeltas = 32

// indexDeltaOp is one incremental B+ tree maintenance step.
type indexDeltaOp struct {
	key    string
	rowID  uint64
	remove bool
}

type indexProbe struct {
	table  string
	column string
	// columns/values are set for a composite equality probe.
	columns []string
	values  []Value
	// filters apply to columns after the equality prefix, including skipped
	// columns ("a=? AND c>?" over index (a,b,c)).
	filters []indexFilter
	op      string
	lo      Value
	hi      Value
}

type indexFilter struct {
	pos int
	op  string
	lo  Value
	hi  Value
}

func indexMatchesProbe(idx *IndexMeta, probe *indexProbe) bool {
	if len(probe.columns) > 0 {
		cols := idx.columns()
		if len(cols) < len(probe.columns) {
			return false
		}
		return sameColumns(cols[:len(probe.columns)], probe.columns)
	}
	return strings.EqualFold(idx.Column, probe.column)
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

// collectEqualityPredicates flattens AND-ed col = literal predicates.
func collectEqualityPredicates(e xexpr, alias, table string, env *evalEnv, out map[string]Value) {
	b, ok := e.(*binaryExpr)
	if !ok {
		return
	}
	if b.Op == "AND" {
		collectEqualityPredicates(b.L, alias, table, env, out)
		collectEqualityPredicates(b.R, alias, table, env, out)
		return
	}
	if b.Op != "=" {
		return
	}
	var col *colExpr
	var valueExpr xexpr
	if c, ok := b.L.(*colExpr); ok {
		col, valueExpr = c, b.R
	} else if c, ok := b.R.(*colExpr); ok {
		col, valueExpr = c, b.L
	} else {
		return
	}
	switch valueExpr.(type) {
	case *litExpr, *paramExpr:
	default:
		return
	}
	if col.Table != "" && !strings.EqualFold(col.Table, alias) && !strings.EqualFold(col.Table, table) {
		return
	}
	v, err := evalX(valueExpr, &rowCtx{}, env)
	if err != nil || v.IsNull() {
		return
	}
	out[strings.ToLower(col.Name)] = v
}

// rangePred is one column range extracted from WHERE.
type rangePred struct {
	op string
	lo Value
	hi Value
}

// collectRangePredicates flattens AND-ed col op literal ranges.
func collectRangePredicates(e xexpr, alias, table string, env *evalEnv, out map[string]rangePred) {
	if b, ok := e.(*binaryExpr); ok {
		if b.Op == "AND" {
			collectRangePredicates(b.L, alias, table, env, out)
			collectRangePredicates(b.R, alias, table, env, out)
			return
		}
		flip := map[string]string{"<": ">", "<=": ">=", ">": "<", ">=": "<="}
		op := b.Op
		switch op {
		case ">", ">=", "<", "<=":
		default:
			return
		}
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
			return
		}
		switch valueExpr.(type) {
		case *litExpr, *paramExpr:
		default:
			return
		}
		if col.Table != "" && !strings.EqualFold(col.Table, alias) && !strings.EqualFold(col.Table, table) {
			return
		}
		v, err := evalX(valueExpr, &rowCtx{}, env)
		if err != nil {
			return
		}
		out[strings.ToLower(col.Name)] = rangePred{op: op, lo: v}
		return
	}
	if bt, ok := e.(*betweenExpr); ok && !bt.Not {
		col, ok := bt.E.(*colExpr)
		if !ok {
			return
		}
		switch bt.Lo.(type) {
		case *litExpr, *paramExpr:
		default:
			return
		}
		switch bt.Hi.(type) {
		case *litExpr, *paramExpr:
		default:
			return
		}
		if col.Table != "" && !strings.EqualFold(col.Table, alias) && !strings.EqualFold(col.Table, table) {
			return
		}
		lo, err := evalX(bt.Lo, &rowCtx{}, env)
		if err != nil {
			return
		}
		hi, err := evalX(bt.Hi, &rowCtx{}, env)
		if err != nil {
			return
		}
		out[strings.ToLower(col.Name)] = rangePred{op: "BETWEEN", lo: lo, hi: hi}
	}
}

// probeComposite matches an AND of equalities covering a prefix of a composite
// index, optionally followed by a range on the next column.
func (d *DB) probeComposite(s *xselect, env *evalEnv) *indexProbe {
	if len(s.From) != 1 || s.From[0].Sub != nil {
		return nil
	}
	alias := s.From[0].Name
	if s.From[0].Alias != "" {
		alias = s.From[0].Alias
	}
	eq := map[string]Value{}
	collectEqualityPredicates(s.Where, alias, s.From[0].Name, env, eq)
	ranges := map[string]rangePred{}
	collectRangePredicates(s.Where, alias, s.From[0].Name, env, ranges)
	// Prefer the longest composite equality prefix; remaining predicates on
	// later columns (including skipped ones) become filters over the prefix scan.
	bestLen, bestFilters := 0, -1
	var best *indexProbe
	for _, idx := range d.tableIndexes(s.From[0].Name) {
		cols := idx.columns()
		if len(cols) < 2 {
			continue
		}
		k := 0
		for k < len(cols) {
			if _, found := eq[strings.ToLower(cols[k])]; !found {
				break
			}
			k++
		}
		if k == 0 {
			continue
		}
		values := make([]Value, k)
		for i := 0; i < k; i++ {
			values[i] = eq[strings.ToLower(cols[i])]
		}
		probe := &indexProbe{table: s.From[0].Name, columns: append([]string(nil), cols[:k]...), values: values, op: "="}
		for j := k; j < len(cols); j++ {
			name := strings.ToLower(cols[j])
			if v, ok := eq[name]; ok {
				probe.filters = append(probe.filters, indexFilter{pos: j, op: "=", lo: v})
				continue
			}
			if rp, ok := ranges[name]; ok {
				probe.filters = append(probe.filters, indexFilter{pos: j, op: rp.op, lo: rp.lo, hi: rp.hi})
			}
		}
		if k < bestLen || (k == bestLen && len(probe.filters) <= bestFilters) {
			continue
		}
		bestLen, bestFilters = k, len(probe.filters)
		best = probe
	}
	return best
}

func (d *DB) probeIndex(s *xselect, args []any, tx *Tx, env *evalEnv) *indexProbe {
	if s.Where == nil || len(s.From) != 1 || s.From[0].Sub != nil {
		return nil
	}
	if p := d.probeComposite(s, env); p != nil {
		return p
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
			if indexMatchesProbe(idx, probe) && !validPageID(idx.RootPage) {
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
		if !indexMatchesProbe(idx, probe) {
			continue
		}
		key := ""
		prefix := false
		if len(probe.columns) > 0 {
			idxCols := idx.columns()
			var ok bool
			if len(probe.columns) == 1 && len(idxCols) == 1 {
				key = indexValueKey(probe.values[0])
				ok = true
			} else if len(probe.columns) == len(idxCols) {
				key, ok = encodeCompositeKey(probe.values)
			} else {
				key, ok = encodeCompositeKey(probe.values)
				prefix = true
			}
			if !ok {
				continue
			}
		} else if probe.op == "=" {
			key = indexValueKey(probe.lo)
		}
		// Equality prefix plus filters on later columns (range or skipped-column
		// equality): scan the prefix and filter decoded composite-key parts.
		if len(probe.filters) > 0 {
			var ok bool
			key, ok = encodeCompositeKey(probe.values)
			if !ok {
				continue
			}
			prefix = true
		}
		if treeOK && validPageID(idx.RootPage) && len(probe.filters) > 0 {
			err := d.pagesOf(t).btreeScanPrefix(idx.RootPage, key, func(k string, ids []uint64) bool {
				parts, ok := splitIndexKey(k)
				if !ok || !filtersMatch(parts, probe.filters) {
					return true
				}
				for _, id := range ids {
					if pos, ok := rowPos[id]; ok {
						out[pos] = true
					}
				}
				return true
			})
			if err != nil {
				continue
			}
			continue
		}
		if treeOK && validPageID(idx.RootPage) {
			var ids []uint64
			var err error
			switch {
			case prefix:
				ids, err = d.pagesOf(t).btreePrefix(idx.RootPage, []byte(key))
			case key != "":
				ids, err = d.pagesOf(t).btreeLookup(idx.RootPage, key)
			default:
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
		if len(probe.filters) > 0 {
			for k, ids := range keys {
				if !strings.HasPrefix(k, key) {
					continue
				}
				parts, ok := splitIndexKey(k)
				if !ok || !filtersMatch(parts, probe.filters) {
					continue
				}
				for _, id := range ids {
					if pos, ok := rowPos[id]; ok {
						out[pos] = true
					}
				}
			}
			continue
		}
		if key != "" {
			if prefix {
				for k, ids := range keys {
					if !strings.HasPrefix(k, key) {
						continue
					}
					for _, id := range ids {
						if pos, ok := rowPos[id]; ok {
							out[pos] = true
						}
					}
				}
				continue
			}
			for _, id := range keys[key] {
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
	for _, idx := range d.indexes {
		if idx.Table == name && idx.Unique && len(idx.columns()) > 1 {
			groups = append(groups, append([]string(nil), idx.columns()...))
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
	d.mu.RLock()
	indexes := make([]*IndexMeta, 0, len(d.indexes))
	for _, idx := range d.indexes {
		if idx.Table == t.Name && idx.Unique {
			indexes = append(indexes, idx)
		}
	}
	d.mu.RUnlock()

	t.mu.RLock()
	defer t.mu.RUnlock()

	findIndex := func(names []string) *IndexMeta {
		for _, idx := range indexes {
			if sameColumns(idx.columns(), names) && validPageID(idx.RootPage) {
				return idx
			}
		}
		return nil
	}
	// Fast path: a unique B+ tree exists for the group. Check only the changed
	// rows, tolerating other changed rows that are moving away from the key.
	treeUnique := func(idx *IndexMeta, names []string) (ok bool, conflict bool) {
		pf := d.pagesOf(t)
		newKeys := make(map[uint64]string, len(changed))
		keyToRow := make(map[string]uint64, len(changed))
		for i := range t.Flags {
			if !changed[i] || !isRowVisible(t.Flags, i) {
				continue
			}
			row, err := t.rowAt(i)
			if err != nil {
				return false, false
			}
			key, has := indexRowKey(idx, row, t.Cols)
			if !has {
				continue
			}
			rid := t.RowIDs[i]
			if other, exists := keyToRow[key]; exists && other != rid {
				return true, true
			}
			keyToRow[key] = rid
			newKeys[rid] = key
		}
		for rid, key := range newKeys {
			ids, err := pf.btreeLookup(idx.RootPage, key)
			if err != nil {
				return false, false
			}
			for _, id := range ids {
				if id == rid {
					continue
				}
				if nk, moving := newKeys[id]; moving && nk != key {
					continue
				}
				return true, true
			}
		}
		return true, false
	}

	for _, ci := range columns {
		names := []string{t.Cols[ci].Name}
		if idx := findIndex(names); idx != nil {
			ok, conflict := treeUnique(idx, names)
			if ok {
				if conflict {
					return wrapError(ErrorConstraint, ErrConstraint, "UNIQUE constraint failed: %s.%s", t.Name, t.Cols[ci].Name)
				}
				continue
			}
		}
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
		if idx := findIndex(names); idx != nil {
			ok, conflict := treeUnique(idx, names)
			if ok {
				if conflict {
					return wrapError(ErrorConstraint, ErrConstraint, "UNIQUE constraint failed: %s(%s)", t.Name, strings.Join(names, ", "))
				}
				continue
			}
		}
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
				key, ok := indexRowKey(idx, row, t.Cols)
				if !ok {
					continue
				}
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
				key, ok := indexRowKey(idx, delta.row, t.Cols)
				if !ok {
					continue
				}
				cache := t.indexCache[idx.Name]
				if cache == nil {
					continue
				}
				cache[key] = append(cache[key], delta.rowID)
			}
		}
	}
}

// buildIndexDeltaOps derives per-index remove/add operations for a commit.
// ok=false means at least one affected index tree root is invalid, so the
// caller must fall back to invalidation or a full rebuild.
func (d *DB) buildIndexDeltaOps(deltas map[string][]rowDelta) (map[string][]indexDeltaOp, bool) {
	ops := make(map[string][]indexDeltaOp)
	for name, ds := range deltas {
		t := d.tables[name]
		if t == nil || len(ds) == 0 {
			continue
		}
		var indexes []*IndexMeta
		for _, idx := range d.indexes {
			if idx.Table == name {
				if !validPageID(idx.RootPage) {
					return nil, false
				}
				indexes = append(indexes, idx)
			}
		}
		if len(indexes) == 0 {
			continue
		}
		t.mu.RLock()
		for _, delta := range ds {
			if delta.op == 'u' || delta.op == 'd' {
				pos := -1
				for i, id := range t.RowIDs {
					if id == delta.rowID {
						pos = i
						break
					}
				}
				if pos < 0 {
					t.mu.RUnlock()
					return nil, false
				}
				oldRow, err := t.rowAt(pos)
				if err != nil {
					t.mu.RUnlock()
					return nil, false
				}
				for _, idx := range indexes {
					key, ok := indexRowKey(idx, oldRow, t.Cols)
					if ok {
						ops[idx.Name] = append(ops[idx.Name], indexDeltaOp{key: key, rowID: delta.rowID, remove: true})
					}
				}
			}
			if delta.op == 'i' || delta.op == 'u' {
				for _, idx := range indexes {
					key, ok := indexRowKey(idx, delta.row, t.Cols)
					if ok {
						ops[idx.Name] = append(ops[idx.Name], indexDeltaOp{key: key, rowID: delta.rowID})
					}
				}
			}
		}
		t.mu.RUnlock()
	}
	return ops, true
}

// applyIndexDeltaOps mutates the existing index trees in place and returns the
// new roots. d.mu is held; the commit's WAL transaction is still open.
func (d *DB) applyIndexDeltaOps() (map[string]uint64, error) {
	roots := make(map[string]uint64, len(d.pendingIndexOps))
	for name, ops := range d.pendingIndexOps {
		idx := d.indexes[name]
		if idx == nil {
			continue
		}
		t := d.tables[idx.Table]
		if t == nil {
			continue
		}
		root := idx.RootPage
		pf := d.pagesOf(t)
		for _, op := range ops {
			var err error
			if op.remove {
				root, err = pf.btreeRemove(root, op.key, []uint64{op.rowID})
			} else {
				root, err = pf.btreePutRaw(root, op.key, []uint64{op.rowID}, false)
			}
			if err != nil {
				return nil, err
			}
		}
		roots[name] = root
	}
	return roots, nil
}

// candidateRowIDSet converts index candidate positions into RowIDs so DML can
// match them against a private snapshot view without assuming identical rows.
func (d *DB) candidateRowIDSet(table string, positions map[int]bool) map[uint64]bool {
	if positions == nil {
		return nil
	}
	d.mu.RLock()
	t := d.tables[table]
	var ids []uint64
	if t != nil {
		ids = append(ids, t.RowIDs...)
	}
	d.mu.RUnlock()
	out := make(map[uint64]bool, len(positions))
	for pos := range positions {
		if pos >= 0 && pos < len(ids) && ids[pos] != 0 {
			out[ids[pos]] = true
		}
	}
	return out
}

// checkInsertUniqueTree validates a batch of INSERT rows against valid unique
// B+ trees, filling candidateSeen for intra-batch duplicates. ok=false means
// at least one constraint group has no usable tree, so the caller must fall
// back to the row-scan/uniqueKeys path.
func (d *DB) checkInsertUniqueTree(table string, rows []Row, cols []Column, groups [][]int, seen []map[string]int) (bool, error) {
	if len(groups) == 0 {
		return true, nil
	}
	d.mu.RLock()
	shared := d.tables[table]
	if shared == nil {
		d.mu.RUnlock()
		return false, nil
	}
	indexes := make([]*IndexMeta, len(groups))
	for gi, group := range groups {
		names := make([]string, len(group))
		for i, ci := range group {
			if ci < 0 || ci >= len(cols) {
				d.mu.RUnlock()
				return false, nil
			}
			names[i] = cols[ci].Name
		}
		var found *IndexMeta
		for _, idx := range d.indexes {
			if idx.Table == table && idx.Unique && sameColumns(idx.columns(), names) && validPageID(idx.RootPage) {
				found = idx
				break
			}
		}
		if found == nil {
			d.mu.RUnlock()
			return false, nil
		}
		indexes[gi] = found
	}
	pf := d.pagesOf(shared)
	for rowNum, row := range rows {
		for gi, group := range groups {
			skip := false
			for _, ci := range group {
				if ci < 0 || ci >= len(row) || row[ci].IsNull() {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
			key, ok := indexRowKey(indexes[gi], row, cols)
			if !ok {
				continue
			}
			if prev, exists := seen[gi][key]; exists {
				d.mu.RUnlock()
				return true, wrapError(ErrorConstraint, ErrConstraint, "UNIQUE constraint failed on rows %d and %d", prev+1, rowNum+1)
			}
			seen[gi][key] = rowNum
			ids, err := pf.btreeLookup(indexes[gi].RootPage, key)
			if err != nil {
				d.mu.RUnlock()
				return false, nil
			}
			if len(ids) > 0 {
				d.mu.RUnlock()
				names := make([]string, len(group))
				for i, ci := range group {
					names[i] = cols[ci].Name
				}
				return true, wrapError(ErrorConstraint, ErrConstraint, "UNIQUE constraint failed: %s(%s)", table, strings.Join(names, ", "))
			}
		}
	}
	d.mu.RUnlock()
	return true, nil
}

// sharedTable returns the committed table for an implicit statement.
func (d *DB) sharedTable(name string) *Table {
	d.mu.RLock()
	t := d.tables[name]
	d.mu.RUnlock()
	return t
}

// uniqueGroupsLocked lists the same uniqueness groups INSERT uses, as column
// index tuples. Callers hold d.mu.
func (d *DB) uniqueGroupsLocked(t *Table) [][]int {
	seen := map[string]bool{}
	var out [][]int
	add := func(g []int) {
		if len(g) == 0 {
			return
		}
		sig := uniqueGroupSignature(g)
		if seen[sig] {
			return
		}
		seen[sig] = true
		out = append(out, g)
	}
	for i, c := range t.Cols {
		if c.PrimaryKey || c.Unique {
			add([]int{i})
		}
	}
	byName := func(names []string) []int {
		g := make([]int, 0, len(names))
		for _, name := range names {
			found := -1
			for j, c := range t.Cols {
				if strings.EqualFold(c.Name, name) {
					found = j
					break
				}
			}
			if found < 0 {
				return nil
			}
			g = append(g, found)
		}
		return g
	}
	if len(t.PrimaryKey) > 1 {
		add(byName(t.PrimaryKey))
	}
	for _, names := range t.UniqueGroups {
		add(byName(names))
	}
	for _, idx := range d.indexes {
		if idx.Table == t.Name && idx.Unique && len(idx.columns()) > 1 {
			add(byName(idx.columns()))
		}
	}
	return out
}

// maintainUniqueKeysLocked updates a built unique-key cache across a commit.
// Callers hold d.mu and t.mu.
func (d *DB) maintainUniqueKeysLocked(t *Table, ds []rowDelta, groups [][]int, before bool, removed map[uint64]int) {
	if t.uniqueKeys == nil || len(groups) == 0 {
		return
	}
	if before {
		for _, delta := range ds {
			if delta.op != 'u' && delta.op != 'd' {
				continue
			}
			pos := -1
			if t.rowPosValid {
				pos = t.rowPos[delta.rowID]
			}
			if pos < 0 {
				for i, id := range t.RowIDs {
					if id == delta.rowID {
						pos = i
						break
					}
				}
			}
			if pos < 0 {
				continue
			}
			removed[delta.rowID] = pos
			row, err := t.rowAt(pos)
			if err != nil {
				continue
			}
			for _, g := range groups {
				key, ok := compositeKey(row, g)
				if !ok {
					continue
				}
				if set := t.uniqueKeys[uniqueGroupSignature(g)]; set != nil {
					delete(set, key)
				}
			}
		}
		return
	}
	for _, delta := range ds {
		if delta.op != 'i' && delta.op != 'u' {
			continue
		}
		for _, g := range groups {
			key, ok := compositeKey(delta.row, g)
			if !ok {
				continue
			}
			sig := uniqueGroupSignature(g)
			set := t.uniqueKeys[sig]
			if set == nil {
				set = make(map[string]struct{})
				t.uniqueKeys[sig] = set
			}
			set[key] = struct{}{}
		}
	}
}
