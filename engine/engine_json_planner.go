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
	if len(equalities) == 0 {
		return nil
	}
	env := &evalEnv{db: d, args: args}
	var result map[uint64]bool
	matched := false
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
		ids, err := eng.LookupIndex(c.Name, idx.Name, node)
		if err != nil {
			continue
		}
		set := make(map[uint64]bool, len(ids))
		for _, id := range ids {
			set[id] = true
		}
		if !matched {
			result = set
			matched = true
			continue
		}
		for id := range result {
			if !set[id] {
				delete(result, id)
			}
		}
	}
	if !matched {
		return nil
	}
	if d.jsonPlannerHook != nil {
		d.jsonPlannerHook(c.Name, len(result))
	}
	return map[string]map[uint64]bool{c.Name: result}
}
