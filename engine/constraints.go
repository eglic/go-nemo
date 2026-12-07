// SPDX-License-Identifier: MIT

package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// columnConstraint is a column-level CHECK or FOREIGN KEY. It lives in a
// sidecar file so the NST1 byte layout stays compatible with the C++ engine;
// the reference implementation simply ignores files it does not know.
type columnConstraint struct {
	Column    string `json:"column"`
	Check     string `json:"check,omitempty"`
	RefTable  string `json:"ref_table,omitempty"`
	RefColumn string `json:"ref_column,omitempty"`

	checkExpr xexpr // runtime only, rebuilt when the sidecar is loaded
}

const constraintsFileName = "constraints.json"

func constraintsPath(dir string) string {
	return filepath.Join(dir, constraintsFileName)
}

func (d *DB) loadConstraints() error {
	b, err := os.ReadFile(constraintsPath(d.dir))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	var stored map[string][]columnConstraint
	if err := json.Unmarshal(b, &stored); err != nil {
		return fmt.Errorf("read %s: %w", constraintsFileName, err)
	}
	d.constraints = make(map[string][]columnConstraint, len(stored))
	for table, list := range stored {
		for _, c := range list {
			if c.Check != "" {
				c.checkExpr, err = parseExprOnly(c.Check)
				if err != nil {
					return fmt.Errorf("constraint %s.%s: %w", table, c.Column, err)
				}
			}
			d.constraints[table] = append(d.constraints[table], c)
		}
	}
	return nil
}

func (d *DB) saveConstraints() error {
	tmp := constraintsPath(d.dir) + ".tmp"
	b, err := json.MarshalIndent(d.constraints, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, constraintsPath(d.dir))
}

// setConstraint replaces any existing CHECK/FK for one column.
func (d *DB) setConstraint(table string, c Column) error {
	if c.Check == "" && c.RefTable == "" {
		return nil
	}
	if d.constraints == nil {
		d.constraints = make(map[string][]columnConstraint)
	}
	cc := columnConstraint{Column: c.Name, Check: c.Check, RefTable: c.RefTable, RefColumn: c.RefColumn}
	if cc.Check != "" {
		expr, err := parseExprOnly(cc.Check)
		if err != nil {
			return fmt.Errorf("constraint %s.%s: %w", table, c.Name, err)
		}
		cc.checkExpr = expr
	}
	out := d.constraints[table][:0]
	for _, old := range d.constraints[table] {
		if old.Column != c.Name {
			out = append(out, old)
		}
	}
	d.constraints[table] = append(out, cc)
	return nil
}

func (d *DB) dropTableConstraints(table string) {
	delete(d.constraints, table)
}

func (d *DB) dropColumnConstraint(table, column string) {
	list := d.constraints[table]
	out := list[:0]
	for _, c := range list {
		if c.Column != column {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		delete(d.constraints, table)
	} else {
		d.constraints[table] = out
	}
}

type preparedConstraints struct {
	db   *DB
	list []columnConstraint
	refs map[string]*Table
}

// prepareConstraints resolves constraint metadata and referenced tables while
// holding only d.mu. Callers must invoke it before taking any table lock so
// the established d.mu -> t.mu lock order is preserved.
func (d *DB) prepareConstraints(table string) (preparedConstraints, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	p := preparedConstraints{
		db:   d,
		list: append([]columnConstraint(nil), d.constraints[table]...),
		refs: make(map[string]*Table),
	}
	for _, c := range p.list {
		if c.RefTable != "" && p.refs[c.RefTable] == nil {
			ref := d.tables[c.RefTable]
			if ref == nil {
				return p, wrapError(ErrorConstraint, ErrConstraint, "FOREIGN KEY constraint failed: %s.%s references missing table %s", table, c.Column, c.RefTable)
			}
			p.refs[c.RefTable] = ref
		}
	}
	return p, nil
}

// validateConstraints applies CHECK and FOREIGN KEY constraints to a complete
// candidate row. NULL values pass both kinds, matching SQL semantics.
func (p preparedConstraints) validate(table string, cols []Column, row Row) error {
	list := p.list
	if len(list) == 0 {
		return nil
	}
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = c.Name
	}
	ctx := &rowCtx{values: row, names: names, scopes: map[string]int{table: 0}}
	for _, c := range list {
		idx := -1
		for i, col := range cols {
			if col.Name == c.Column {
				idx = i
				break
			}
		}
		if idx < 0 || idx >= len(row) || row[idx].IsNull() {
			continue
		}
		if c.checkExpr != nil {
			v, err := evalX(c.checkExpr, ctx, &evalEnv{db: p.db})
			if err != nil {
				return wrapError(ErrorConstraint, ErrConstraint, "CHECK constraint failed: %s.%s: %v", table, c.Column, err)
			}
			if !v.IsNull() && !truthy(v) {
				return wrapError(ErrorConstraint, ErrConstraint, "CHECK constraint failed: %s.%s", table, c.Column)
			}
		}
		if c.RefTable != "" {
			ref := p.refs[c.RefTable]
			if ref == nil {
				return wrapError(ErrorConstraint, ErrConstraint, "FOREIGN KEY constraint failed: %s.%s references missing table %s", table, c.Column, c.RefTable)
			}
			refIdx := -1
			ref.mu.RLock()
			for i, col := range ref.Cols {
				if strings.EqualFold(col.Name, c.RefColumn) {
					refIdx = i
					break
				}
			}
			found := false
			for i := range ref.Rows {
				if !isRowVisible(ref.Flags, i) {
					continue
				}
				r, err := ref.rowAt(i)
				if err != nil || refIdx < 0 || refIdx >= len(r) || !equalValues(r[refIdx], row[idx]) {
					continue
				}
				found = true
				break
			}
			ref.mu.RUnlock()
			if !found {
				return wrapError(ErrorConstraint, ErrConstraint, "FOREIGN KEY constraint failed: %s.%s -> %s.%s", table, c.Column, c.RefTable, c.RefColumn)
			}
		}
	}
	return nil
}
