// SPDX-License-Identifier: MIT

package engine

// SQL bridge for LOG tables. First version materialises rows for SELECT; the
// segment engine will replace that with streaming scans.

import (
	"fmt"
	"path/filepath"
	"sort"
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
	if a, ok := d.logArchiveByName(name); ok {
		path := filepath.Join(d.dir, a.File)
		ae, err := d.logEngineAt(path)
		if err == nil {
			if cols, ok := ae.Table(a.Archive); ok {
				return ae, &logTable{Name: a.Archive, Columns: cols}, true
			}
		}
	}
	return nil, nil, false
}

func (d *DB) logVirtualTable(eng *logEngine, name string, cols []Column) (*Table, error) {
	rows, ok, err := d.logRowsForTable(eng, name)
	if err != nil {
		return nil, err
	}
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
		if c.Type == TypeEnum || (c.Type == TypeArray && c.ElemType == TypeEnum) {
			return Result{}, fmt.Errorf("LOG tables do not support ENUM")
		}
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
	schema, name, space := d.masterTableParts(s.Name, "log")
	if _, err := d.RegisterMasterTable(schema, name, "log", space, "", cols); err != nil {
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
	if err := d.dropMasterArchives(s.Name); err != nil {
		return Result{}, err
	}
	ok, err := eng.DropTableChain(s.Name)
	if err != nil {
		return Result{}, err
	}
	schema, name, _ := d.masterTableParts(s.Name, "log")
	_ = d.RemoveMasterTable(schema, name)
	if !ok && !s.IfExists {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", s.Name)
	}
	_ = d.RemoveLogArchives(s.Name)
	return Result{}, nil
}

func (d *DB) truncateLogTableSQL(s *xddl) (Result, error) {
	eng := d.logEngineIfExists()
	if eng == nil {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", s.Name)
	}
	if err := d.dropMasterArchives(s.Name); err != nil {
		return Result{}, err
	}
	n, err := eng.TruncateChain(s.Name)
	if err != nil {
		return Result{}, err
	}
	if err := d.RemoveLogArchives(s.Name); err != nil {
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
					cv, err := d.castValueInLocation(v, cols[i].Type)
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

// logRowsForTable returns a source table's archive chain (old -> new) or one
// archive table's own rows.
func (d *DB) logRowsForTable(eng *logEngine, name string) ([]logRow, bool, error) {
	archives := d.LogArchives(name)
	if len(archives) == 0 {
		rows, ok := eng.Rows(name)
		return rows, ok, nil
	}
	sort.Slice(archives, func(i, j int) bool {
		if archives[i].Cutoff != archives[j].Cutoff {
			return archives[i].Cutoff < archives[j].Cutoff
		}
		return archives[i].Archive < archives[j].Archive
	})
	var out []logRow
	for _, a := range archives {
		ae, err := d.logEngineAt(filepath.Join(d.dir, a.File))
		if err != nil {
			return nil, false, err
		}
		rows, ok := ae.Rows(a.Archive)
		if !ok {
			return nil, false, wrapError(ErrorNotFound, ErrNotFound, "LOG archive %q is missing", a.Archive)
		}
		out = append(out, rows...)
	}
	rows, ok := eng.Rows(name)
	if !ok {
		return nil, false, nil
	}
	out = append(out, rows...)
	return out, true, nil
}

func (d *DB) dropMasterArchives(source string) error {
	for _, a := range d.LogArchives(source) {
		ae, err := d.logEngineAt(filepath.Join(d.dir, a.File))
		if err != nil {
			return err
		}
		if _, err := ae.DropTable(a.Archive); err != nil {
			return err
		}
	}
	return nil
}
