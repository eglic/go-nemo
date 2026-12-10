// SPDX-License-Identifier: MIT

package engine

// A small SELECT pushdown for LOG tables: timestamp bounds + LIMIT can be
// satisfied by segment scans. Any other predicate/order falls back to the
// existing materialised virtual-table path.

import (
	"fmt"
	"strings"
	"time"
)

type logSelectPlan struct {
	Table string
	From  int64
	To    int64
	Limit int
}

func (d *DB) buildLogSelectPlan(s *xselect, args []any) *logSelectPlan {
	if len(s.From) != 1 || s.From[0].Join != "" || s.From[0].Sub != nil || s.From[0].JSON != nil {
		return nil
	}
	if len(s.CTEs) > 0 || s.GroupBy != nil || s.Having != nil || s.Distinct || s.SetOp != "" {
		return nil
	}
	if _, _, ok := d.logTableForRead(s.From[0].Name); !ok {
		return nil
	}
	for _, o := range s.OrderBy {
		c, ok := o.E.(*colExpr)
		if !ok || o.Desc {
			return nil
		}
		n := strings.ToLower(c.Name)
		if n != "__seq" && n != "__timestamp" {
			return nil
		}
	}
	from, to := int64(0), int64(0)
	if s.Where != nil {
		normalizeLogTimeExpr(s.Where, args)
		var ok bool
		from, to, ok = logTimeBounds(s.Where, args)
		if !ok {
			return nil
		}
	}
	limit := 0
	if s.Limit != nil {
		n, ok := intExprValue(s.Limit, args)
		if !ok || n <= 0 {
			return nil
		}
		limit = n
		if s.Offset != nil {
			off, ok := intExprValue(s.Offset, args)
			if !ok || off < 0 {
				return nil
			}
			limit += off
		}
	}
	return &logSelectPlan{Table: s.From[0].Name, From: from, To: to, Limit: limit}
}

func intExprValue(e xexpr, args []any) (int, bool) {
	switch x := e.(type) {
	case *litExpr:
		return int(valueNumber(x.V)), true
	case *paramExpr:
		if x.I >= 0 && x.I < len(args) {
			return int(valueNumber(importValue(args[x.I]))), true
		}
	}
	return 0, false
}

func logTimeBounds(e xexpr, args []any) (int64, int64, bool) {
	switch x := e.(type) {
	case *binaryExpr:
		op := strings.ToUpper(x.Op)
		if op == "AND" {
			l1, h1, ok1 := logTimeBounds(x.L, args)
			l2, h2, ok2 := logTimeBounds(x.R, args)
			if !ok1 || !ok2 {
				return 0, 0, false
			}
			lo, hi := l1, h1
			if l2 > lo {
				lo = l2
			}
			if h2 != 0 && (hi == 0 || h2 < hi) {
				hi = h2
			}
			return lo, hi, true
		}
		col, lit, flip, ok := logCompareParts(x)
		if !ok {
			return 0, 0, false
		}
		_ = col
		v, ok := logTimeLiteral(lit, args)
		if !ok {
			return 0, 0, false
		}
		switch op {
		case "=", "==":
			return v, v, true
		case ">", ">=":
			if flip {
				return 0, v, true
			}
			return v, 0, true
		case "<", "<=":
			if flip {
				return v, 0, true
			}
			return 0, v, true
		}
	case *betweenExpr:
		col, ok := x.E.(*colExpr)
		if !ok || !strings.EqualFold(col.Name, "__timestamp") || x.Not {
			return 0, 0, false
		}
		lo, ok1 := logTimeLiteral(x.Lo, args)
		hi, ok2 := logTimeLiteral(x.Hi, args)
		return lo, hi, ok1 && ok2
	}
	return 0, 0, false
}

func logCompareParts(e *binaryExpr) (col *colExpr, lit xexpr, flip bool, ok bool) {
	if c, isCol := e.L.(*colExpr); isCol && strings.EqualFold(c.Name, "__timestamp") {
		return c, e.R, false, true
	}
	if c, isCol := e.R.(*colExpr); isCol && strings.EqualFold(c.Name, "__timestamp") {
		return c, e.L, true, true
	}
	return nil, nil, false, false
}

func logTimeLiteral(e xexpr, args []any) (int64, bool) {
	switch x := e.(type) {
	case *litExpr:
		if x.V.Kind == TypeText || x.V.Kind == TypeVarChar || x.V.Kind == TypeChar {
			t, err := parseLogDate(x.V.S)
			if err != nil {
				return 0, false
			}
			return t, true
		}
		return int64(valueNumber(x.V)), true
	case *paramExpr:
		if x.I >= 0 && x.I < len(args) {
			v := importValue(args[x.I])
			if v.Kind == TypeText || v.Kind == TypeVarChar || v.Kind == TypeChar {
				t, err := parseLogDate(v.S)
				if err == nil {
					return t, true
				}
				return 0, false
			}
			return int64(valueNumber(v)), true
		}
	}
	return 0, false
}

func parseLogDate(s string) (int64, error) {
	t, err := timeParseDate(s)
	if err != nil {
		return 0, fmt.Errorf("invalid LOG date %q", s)
	}
	return t, nil
}

// importValue adapts a database/sql argument to Value.
func importValue(v any) Value {
	switch x := v.(type) {
	case int64:
		return IntValue(x)
	case int:
		return IntValue(int64(x))
	case int32:
		return IntValue(int64(x))
	case string:
		return StringValue(x)
	case []byte:
		return BytesValue(x)
	case nil:
		return NullValue()
	}
	return IntValue(0)
}

func timeParseDate(s string) (int64, error) {
	t, err := time.ParseInLocation("2006-01-02", s, time.Local)
	if err != nil {
		return 0, err
	}
	return t.UnixNano(), nil
}

// normalizeLogTimeExpr rewrites date strings compared with __timestamp into
// integer nanoseconds so the normal evaluator sees the same value as Scan.
func normalizeLogTimeExpr(e xexpr, args []any) {
	switch x := e.(type) {
	case *binaryExpr:
		if strings.EqualFold(x.Op, "AND") || strings.EqualFold(x.Op, "OR") {
			normalizeLogTimeExpr(x.L, args)
			normalizeLogTimeExpr(x.R, args)
			return
		}
		if _, _, _, ok := logCompareParts(x); !ok {
			return
		}
		normalizeLogTimeOperand(x.L, args)
		normalizeLogTimeOperand(x.R, args)
	case *betweenExpr:
		if c, ok := x.E.(*colExpr); ok && strings.EqualFold(c.Name, "__timestamp") {
			normalizeLogTimeOperand(x.Lo, args)
			normalizeLogTimeOperand(x.Hi, args)
		}
	}
}

func normalizeLogTimeOperand(e xexpr, args []any) {
	switch x := e.(type) {
	case *litExpr:
		if x.V.Kind == TypeText || x.V.Kind == TypeVarChar || x.V.Kind == TypeChar {
			if t, err := parseLogDate(x.V.S); err == nil {
				x.V = IntValue(t)
			}
		}
	case *paramExpr:
		if x.I >= 0 && x.I < len(args) {
			v := importValue(args[x.I])
			if v.Kind == TypeText || v.Kind == TypeVarChar || v.Kind == TypeChar {
				if t, err := parseLogDate(v.S); err == nil {
					args[x.I] = t
				}
			}
		}
	}
}
