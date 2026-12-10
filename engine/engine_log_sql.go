// SPDX-License-Identifier: MIT

package engine

// SQL bridge for LOG tables. First version materialises rows for SELECT; the
// segment engine will replace that with streaming scans.

import (
	"fmt"
	"strings"
)

func (d *DB) logTableForRead(name string) (*logEngine, *logTable, bool) {
	eng := d.logEngineIfExists()
	if eng == nil {
		return nil, nil, false
	}
	if cols, ok := eng.Table(name); ok {
		return eng, &logTable{Name: name, Columns: cols}, true
	}
	if !strings.Contains(name, ".") {
		full := "main." + name
		if cols, ok := eng.Table(full); ok {
			return eng, &logTable{Name: full, Columns: cols}, true
		}
	}
	return nil, nil, false
}

func (d *DB) logVirtualTable(eng *logEngine, name string, cols []Column) (*Table, error) {
	rows, ok := eng.ChainRows(name)
	if !ok {
		return nil, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", name)
	}
	colsOut := append([]Column(nil), cols...)
	colsOut = append(colsOut,
		Column{Name: "__seq", Type: TypeBigInt, Hidden: true},
		Column{Name: "__timestamp", Type: TypeTimestamp, Hidden: true},
	)
	out := make([]Row, 0, len(rows))
	ids := make([]uint64, 0, len(rows))
	flags := make([]uint8, 0, len(rows))
	for _, r := range rows {
		row := append([]Value(nil), r.Vals...)
		row = append(row, IntValue(r.Seq), IntValue(r.Timestamp))
		out = append(out, row)
		ids = append(ids, uint64(r.Seq))
		flags = append(flags, flagCommitted)
	}
	return &Table{Name: name, Cols: colsOut, Rows: out, RowIDs: ids, Flags: flags}, nil
}

func (d *DB) createLogTableSQL(s *xddl) (Result, error) {
	if _, err := d.requireSchemaDefault(s.Name, "log"); err != nil {
		return Result{}, err
	}
	eng, err := d.LogEngine()
	if err != nil {
		return Result{}, err
	}
	cols := make([]Column, 0, len(s.Columns))
	for _, c := range s.Columns {
		c.Table = s.Name
		if err := tableColumnError(c); err != nil {
			return Result{}, err
		}
		cols = append(cols, c)
	}
	if err := eng.CreateTable(s.Name, cols, s.LogSegment); err != nil {
		if s.IfNotExists && strings.Contains(err.Error(), "already exists") {
			return Result{}, nil
		}
		return Result{}, err
	}
	return Result{}, nil
}

func (d *DB) dropLogTableSQL(s *xddl) (Result, error) {
	eng := d.logEngineIfExists()
	if eng == nil {
		if s.IfExists {
			return Result{}, nil
		}
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", s.Name)
	}
	ok, err := eng.DropTableChain(s.Name)
	if err != nil {
		return Result{}, err
	}
	if !ok && !s.IfExists {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", s.Name)
	}
	return Result{}, nil
}

func (d *DB) truncateLogTableSQL(s *xddl) (Result, error) {
	eng := d.logEngineIfExists()
	if eng == nil {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", s.Name)
	}
	n, err := eng.TruncateChain(s.Name)
	if err != nil {
		return Result{}, err
	}
	return Result{RowsAffected: n}, nil
}

func (d *DB) logInsertSQL(eng *logEngine, table string, s *xinsert, args []any) (Result, error) {
	cols, ok := eng.Table(table)
	if !ok {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", table)
	}
	idx := make([]int, len(cols))
	for i := range idx {
		idx[i] = -1
	}
	if len(s.Cols) == 0 {
		if len(cols) != len(s.Values[0]) {
			return Result{}, fmt.Errorf("LOG table %q expects %d values", table, len(cols))
		}
		for i := range idx {
			idx[i] = i
		}
	} else {
		if len(s.Cols) != len(s.Values[0]) {
			return Result{}, fmt.Errorf("INSERT column/value count mismatch")
		}
		for j, name := range s.Cols {
			found := false
			for i, c := range cols {
				if strings.EqualFold(c.Name, name) {
					idx[i] = j
					found = true
					break
				}
			}
			if !found {
				return Result{}, fmt.Errorf("LOG table %q has no column %q", table, name)
			}
		}
	}
	var affected int64
	for _, exprs := range s.Values {
		row := make([]Value, len(cols))
		for i := range row {
			row[i] = zeroForType(cols[i].Type)
		}
		for j, e := range exprs {
			v, err := evalX(e, nil, &evalEnv{db: d, args: args})
			if err != nil {
				return Result{}, err
			}
			for i := range cols {
				if idx[i] == j {
					cv, err := v.CastTo(cols[i].Type)
					if err != nil {
						return Result{}, err
					}
					row[i] = cv
					break
				}
			}
		}
		if _, _, err := eng.Append(table, row); err != nil {
			return Result{}, err
		}
		affected++
	}
	return Result{RowsAffected: affected}, nil
}
