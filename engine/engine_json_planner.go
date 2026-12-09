// SPDX-License-Identifier: MIT

package engine

// JSON planner hook: a single-table SELECT whose WHERE contains equality
// predicates on indexed paths is restricted to the index candidate ids before
// the virtual table is materialised. Unindexed predicates are still rechecked
// by the normal WHERE pass, so semantics are unchanged.

import "strings"

type jsonEquality struct {
	pathExpr  xexpr
	valueExpr xexpr
}

type jsonComparison struct {
	pathExpr  xexpr
	valueExpr xexpr
	op        string
}

var flipJSONComparison = map[string]string{">": "<", ">=": "<=", "<": ">", "<=": ">="}

func collectJSONComparisons(e xexpr, out *[]jsonComparison) {
	switch x := e.(type) {
	case *binaryExpr:
		if x.Op == "AND" {
			collectJSONComparisons(x.L, out)
			collectJSONComparisons(x.R, out)
			return
		}
		flip, isCmp := flipJSONComparison[x.Op]
		if !isCmp {
			return
		}
		if _, ok := x.L.(*colExpr); ok {
			*out = append(*out, jsonComparison{pathExpr: x.L, valueExpr: x.R, op: x.Op})
			return
		}
		if _, ok := x.R.(*colExpr); ok {
			*out = append(*out, jsonComparison{pathExpr: x.R, valueExpr: x.L, op: flip})
		}
	}
}

func collectJSONEqualities(e xexpr, out *[]jsonEquality) {
	switch x := e.(type) {
	case *binaryExpr:
		if x.Op == "AND" {
			collectJSONEqualities(x.L, out)
			collectJSONEqualities(x.R, out)
			return
		}
		if x.Op != "=" {
			return
		}
		if _, ok := x.L.(*colExpr); ok {
			*out = append(*out, jsonEquality{pathExpr: x.L, valueExpr: x.R})
			return
		}
		if _, ok := x.R.(*colExpr); ok {
			*out = append(*out, jsonEquality{pathExpr: x.R, valueExpr: x.L})
		}
	}
}

// jsonCandidatePath resolves an expression to an indexed JSON path. Plain
// prototype column names map to "$.<column>" when that index exists.
func jsonCandidatePath(c *jsonCollection, e xexpr) (string, bool) {
	col, ok := e.(*colExpr)
	if !ok {
		return "", false
	}
	name := col.Name
	if strings.HasPrefix(name, "$.") {
		for _, idx := range c.Indexes {
			if idx.Path == name {
				return name, true
			}
		}
		return "", false
	}
	path := "$." + strings.ToLower(name)
	for _, idx := range c.Indexes {
		if idx.Path == path {
			return path, true
		}
	}
	return "", false
}

// jsonIndexCandidates returns per-table document id sets for the planner, or
// nil when no indexed equality applies.
func (d *DB) jsonIndexCandidates(s *xselect, args []any) map[string]map[uint64]bool {
	if len(s.From) != 1 || s.From[0].Sub != nil || s.From[0].Join != "" || s.Where == nil {
		return nil
	}
	name := s.From[0].Name
	eng, c, ok := d.jsonCollection(name)
	if !ok || len(c.Indexes) == 0 {
		return nil
	}
	var equalities []jsonEquality
	collectJSONEqualities(s.Where, &equalities)
	var comparisons []jsonComparison
	collectJSONComparisons(s.Where, &comparisons)
	if len(equalities) == 0 && len(comparisons) == 0 {
		return nil
	}
	env := &evalEnv{db: d, args: args}
	var result map[uint64]bool
	matched := false
	intersect := func(ids []uint64) {
		set := make(map[uint64]bool, len(ids))
		for _, id := range ids {
			set[id] = true
		}
		if !matched {
			result = set
			matched = true
			return
		}
		for id := range result {
			if !set[id] {
				delete(result, id)
			}
		}
	}
	for _, eq := range equalities {
		path, ok := jsonCandidatePath(c, eq.pathExpr)
		if !ok {
			continue
		}
		var idx *jsonIndex
		for i := range c.Indexes {
			if c.Indexes[i].Path == path {
				idx = &c.Indexes[i]
				break
			}
		}
		if idx == nil {
			continue
		}
		v, err := evalX(eq.valueExpr, &rowCtx{}, env)
		if err != nil {
			continue
		}
		node, err := valueToJSONNode(v, TypeText)
		if err != nil || node == nil {
			continue
		}
		// 字符串等值不下推：数值列可能按文本比较相等，索引无法低成本穷举。
		if node.tag == jsonTagString {
			continue
		}
		ids, err := eng.LookupIndex(c.Name, idx.Name, node)
		if err != nil {
			continue
		}
		intersect(ids)
	}
	for _, cmp := range comparisons {
		path, ok := jsonCandidatePath(c, cmp.pathExpr)
		if !ok {
			continue
		}
		var idx *jsonIndex
		for i := range c.Indexes {
			if c.Indexes[i].Path == path {
				idx = &c.Indexes[i]
				break
			}
		}
		if idx == nil {
			continue
		}
		v, err := evalX(cmp.valueExpr, &rowCtx{}, env)
		if err != nil {
			continue
		}
		node, err := valueToJSONNode(v, TypeText)
		if err != nil || node == nil || (node.tag != jsonTagInt && node.tag != jsonTagDouble) {
			continue
		}
		ids, err := eng.LookupIndexRange(c.Name, idx.Name, node, cmp.op)
		if err != nil {
			continue
		}
		intersect(ids)
	}
	if !matched {
		return nil
	}
	if d.jsonPlannerHook != nil {
		d.jsonPlannerHook(c.Name, len(result))
	}
	return map[string]map[uint64]bool{c.Name: result}
}

// jsonCASVersion extracts an ANDed "__version = <literal|param>" predicate.
func jsonCASVersion(where xexpr, env *evalEnv) uint64 {
	if where == nil {
		return 0
	}
	var equalities []jsonEquality
	collectJSONEqualities(where, &equalities)
	for _, eq := range equalities {
		col, ok := eq.pathExpr.(*colExpr)
		if !ok || !strings.EqualFold(strings.TrimSpace(col.Name), "__version") {
			continue
		}
		v, err := evalX(eq.valueExpr, &rowCtx{}, env)
		if err != nil {
			return 0
		}
		if n := int64(valueNumber(v)); n > 0 {
			return uint64(n)
		}
	}
	return 0
}
