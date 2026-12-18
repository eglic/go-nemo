// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

type enumTableUse struct {
	t    *Table
	cols []int
}

// enumTableUses lists every NEMO table column that references enumName.
func (d *DB) enumTableUses(enumName string) []enumTableUse {
	d.mu.RLock()
	tables := make([]*Table, 0, len(d.tables))
	for _, t := range d.tables {
		tables = append(tables, t)
	}
	d.mu.RUnlock()
	var out []enumTableUse
	for _, t := range tables {
		t.mu.RLock()
		var cols []int
		for i, c := range t.Cols {
			if c.EnumName != "" && strings.EqualFold(c.EnumName, enumName) &&
				(c.Type == TypeEnum || (c.Type == TypeArray && c.ElemType == TypeEnum)) {
				cols = append(cols, i)
			}
		}
		t.mu.RUnlock()
		if len(cols) > 0 {
			out = append(out, enumTableUse{t: t, cols: cols})
		}
	}
	return out
}

func enumMasterDefinition(def *EnumDef) string {
	return strings.Join(def.Values, ",")
}

func mapEnumCaseValue(v Value, oldID, newID uint32, newLabel string) (Value, bool) {
	if v.IsNull() {
		return v, false
	}
	switch v.Kind {
	case TypeEnum:
		ev, ok := v.Extra.(EnumValue)
		if !ok || ev.ID != oldID {
			return v, false
		}
		ev.ID = newID
		ev.Label = newLabel
		v.Extra = ev
		return v, true
	case TypeArray:
		arr, ok := v.Extra.([]Value)
		if !ok {
			return v, false
		}
		var out []Value
		for i, item := range arr {
			nv, changed := mapEnumCaseValue(item, oldID, newID, newLabel)
			if changed {
				if out == nil {
					out = append([]Value(nil), arr...)
				}
				out[i] = nv
			}
		}
		if out != nil {
			v.Extra = out
			return v, true
		}
		return v, false
	case TypeDict:
		m, ok := v.Extra.(map[string]Value)
		if !ok {
			return v, false
		}
		var out map[string]Value
		for k, item := range m {
			nv, changed := mapEnumCaseValue(item, oldID, newID, newLabel)
			if changed {
				if out == nil {
					out = make(map[string]Value, len(m))
					for key, val := range m {
						out[key] = val
					}
				}
				out[k] = nv
			}
		}
		if out != nil {
			v.Extra = out
			return v, true
		}
		return v, false
	}
	return v, false
}

func containsEnumCaseValue(v Value, id uint32) bool {
	if v.IsNull() {
		return false
	}
	switch v.Kind {
	case TypeEnum:
		ev, _ := v.Extra.(EnumValue)
		return ev.ID == id
	case TypeArray:
		arr, _ := v.Extra.([]Value)
		for _, item := range arr {
			if containsEnumCaseValue(item, id) {
				return true
			}
		}
	case TypeDict:
		m, _ := v.Extra.(map[string]Value)
		for _, item := range m {
			if containsEnumCaseValue(item, id) {
				return true
			}
		}
	}
	return false
}

// refreshEnumCase rewrites materialized rows, version chains, column defaults
// and the row window for one table after an enum case rename/replace/drop.
func (d *DB) refreshEnumCase(use enumTableUse, oldID, newID uint32, oldLabel, newLabel string) {
	t := use.t
	t.mu.Lock()
	for i, row := range t.Rows {
		if row == nil {
			continue
		}
		for _, ci := range use.cols {
			if ci < len(row) {
				if nv, changed := mapEnumCaseValue(row[ci], oldID, newID, newLabel); changed {
					row[ci] = nv
				}
			}
		}
		_ = i
	}
	for _, ci := range use.cols {
		c := &t.Cols[ci]
		if !c.HasDefault || c.Default.IsNull() {
			continue
		}
		if c.Default.Kind == TypeEnum {
			if nv, changed := mapEnumCaseValue(c.Default, oldID, newID, newLabel); changed {
				c.Default = nv
			}
		} else if isTextKind(c.Default.Kind) && strings.EqualFold(c.Default.S, oldLabel) {
			c.Default.S = newLabel
		}
	}
	t.indexCache = nil
	t.mu.Unlock()

	store := t.versionStore()
	store.mu.Lock()
	for _, chain := range store.chains {
		for _, rv := range chain {
			if rv.row == nil {
				continue
			}
			for _, ci := range use.cols {
				if ci < len(rv.row) {
					if nv, changed := mapEnumCaseValue(rv.row[ci], oldID, newID, newLabel); changed {
						rv.row[ci] = nv
					}
				}
			}
		}
	}
	store.mu.Unlock()
	d.rows.dropTable(t.Name)
}

func (d *DB) alterEnumSQL(s *xddl) (Result, error) {
	d.mu.RLock()
	def := d.enums[s.Name]
	d.mu.RUnlock()
	if def == nil {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "type %q does not exist", s.Name)
	}
	switch s.EnumAction {
	case "ADD_CASE":
		d.mu.Lock()
		def = d.enums[s.Name]
		if def == nil {
			d.mu.Unlock()
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "type %q does not exist", s.Name)
		}
		if def.IndexByLabel(s.EnumNewCase) >= 0 {
			d.mu.Unlock()
			return Result{}, fmt.Errorf("duplicate ENUM value %q", s.EnumNewCase)
		}
		comment := ""
		if s.EnumCaseCommentSet {
			comment = s.EnumCaseComment
		}
		def.AddCase(s.EnumNewCase, comment)
		definition := enumMasterDefinition(def)
		d.mu.Unlock()
		if err := d.Flush(); err != nil {
			return Result{}, err
		}
		_, err := d.RegisterMasterType(s.Name, definition)
		return Result{}, err
	case "RENAME_CASE":
		d.mu.Lock()
		def = d.enums[s.Name]
		if def == nil {
			d.mu.Unlock()
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "type %q does not exist", s.Name)
		}
		idx := def.IndexByLabel(s.EnumCase)
		if idx < 0 {
			d.mu.Unlock()
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "case %q does not exist in type %q", s.EnumCase, s.Name)
		}
		if def.IndexByLabel(s.EnumNewCase) >= 0 && !strings.EqualFold(def.Values[idx], s.EnumNewCase) {
			d.mu.Unlock()
			return Result{}, fmt.Errorf("duplicate ENUM value %q", s.EnumNewCase)
		}
		oldLabel := def.Values[idx]
		oldID := def.IDs[idx]
		def.Values[idx] = s.EnumNewCase
		if s.EnumCaseCommentSet {
			def.Comments[idx] = s.EnumCaseComment
		}
		newLabel := def.Values[idx]
		definition := enumMasterDefinition(def)
		d.mu.Unlock()
		if oldLabel != newLabel || s.EnumCaseCommentSet {
			for _, use := range d.enumTableUses(s.Name) {
				d.refreshEnumCase(use, oldID, oldID, oldLabel, newLabel)
			}
		}
		if err := d.Flush(); err != nil {
			return Result{}, err
		}
		_, err := d.RegisterMasterType(s.Name, definition)
		return Result{}, err
	case "DROP_CASE":
		d.mu.RLock()
		def = d.enums[s.Name]
		if def == nil {
			d.mu.RUnlock()
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "type %q does not exist", s.Name)
		}
		idx := def.IndexByLabel(s.EnumCase)
		if idx < 0 {
			d.mu.RUnlock()
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "case %q does not exist in type %q", s.EnumCase, s.Name)
		}
		oldLabel := def.Values[idx]
		oldID := def.IDs[idx]
		newID := uint32(0)
		newLabel := ""
		if s.EnumReplaceWith != "" {
			tidx := def.IndexByLabel(s.EnumReplaceWith)
			if tidx < 0 {
				d.mu.RUnlock()
				return Result{}, wrapError(ErrorNotFound, ErrNotFound, "replace case %q does not exist in type %q", s.EnumReplaceWith, s.Name)
			}
			if tidx == idx {
				d.mu.RUnlock()
				return Result{}, fmt.Errorf("replace target %q must differ from dropped case", s.EnumReplaceWith)
			}
			newID = def.IDs[tidx]
			newLabel = def.Values[tidx]
		}
		d.mu.RUnlock()

		uses := d.enumTableUses(s.Name)
		var affected []*Table
		for _, use := range uses {
			if err := d.materializeAll(use.t); err != nil {
				return Result{}, err
			}
			affected = append(affected, use.t)
			used := false
			use.t.mu.RLock()
			for _, row := range use.t.Rows {
				if row == nil {
					continue
				}
				for _, ci := range use.cols {
					if ci < len(row) && containsEnumCaseValue(row[ci], oldID) {
						used = true
						break
					}
				}
				if used {
					break
				}
			}
			for _, ci := range use.cols {
				c := use.t.Cols[ci]
				if c.HasDefault && !c.Default.IsNull() {
					if c.Default.Kind == TypeEnum && containsEnumCaseValue(c.Default, oldID) {
						used = true
					} else if isTextKind(c.Default.Kind) && strings.EqualFold(c.Default.S, oldLabel) {
						used = true
					}
				}
			}
			use.t.mu.RUnlock()
			if used && newID == 0 {
				for _, t := range affected {
					t.mu.Lock()
					t.Rows = make([]Row, len(t.Flags))
					t.mu.Unlock()
				}
				return Result{}, wrapError(ErrorConstraint, ErrConstraint, "case %q is still used in type %q", s.EnumCase, s.Name)
			}
			if used {
				d.refreshEnumCase(use, oldID, newID, oldLabel, newLabel)
			}
		}
		d.mu.Lock()
		def = d.enums[s.Name]
		if def == nil {
			d.mu.Unlock()
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "type %q does not exist", s.Name)
		}
		idx = def.IndexByLabel(oldLabel)
		if idx < 0 {
			d.mu.Unlock()
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "case %q does not exist in type %q", s.EnumCase, s.Name)
		}
		def.Values = append(def.Values[:idx], def.Values[idx+1:]...)
		def.Comments = append(def.Comments[:idx], def.Comments[idx+1:]...)
		def.IDs = append(def.IDs[:idx], def.IDs[idx+1:]...)
		definition := enumMasterDefinition(def)
		d.mu.Unlock()
		flushErr := d.Flush()
		for _, t := range affected {
			t.mu.Lock()
			t.Rows = make([]Row, len(t.Flags))
			t.mu.Unlock()
			d.rows.dropTable(t.Name)
		}
		if flushErr != nil {
			return Result{}, flushErr
		}
		_, err := d.RegisterMasterType(s.Name, definition)
		return Result{}, err
	}
	return Result{}, fmt.Errorf("unsupported ALTER TYPE action %q", s.EnumAction)
}

func (d *DB) dropTypeSQL(s *xddl) (Result, error) {
	d.mu.RLock()
	def := d.enums[s.Name]
	d.mu.RUnlock()
	if def == nil {
		if s.IfExists {
			return Result{}, nil
		}
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "type %q does not exist", s.Name)
	}
	uses := d.enumTableUses(s.Name)
	if s.EnumReplaceWith == "" {
		if len(uses) > 0 {
			return Result{}, fmt.Errorf("type %q is still used by table %q", s.Name, uses[0].t.Name)
		}
		d.mu.Lock()
		delete(d.enums, s.Name)
		d.mu.Unlock()
		if err := d.Flush(); err != nil {
			return Result{}, err
		}
		return Result{}, d.RemoveMasterType(s.Name)
	}
	if s.EnumReplaceWith != "VARCHAR" {
		return Result{}, fmt.Errorf("unsupported DROP TYPE replacement %q", s.EnumReplaceWith)
	}
	for _, use := range uses {
		use.t.mu.RLock()
		for _, ci := range use.cols {
			c := use.t.Cols[ci]
			if c.Type == TypeArray || (c.ElemType != TypeInvalid && c.ElemType != TypeNull && c.ElemType == TypeEnum) {
				use.t.mu.RUnlock()
				return Result{}, fmt.Errorf("type %q is used by ARRAY column %s.%s; REPLACE WITH VARCHAR is not allowed", s.Name, use.t.Name, c.Name)
			}
		}
		use.t.mu.RUnlock()
	}
	maxLen := 0
	for _, label := range def.Values {
		if n := utf8.RuneCountInString(label); n > maxLen {
			maxLen = n
		}
	}
	var affected []*Table
	for _, use := range uses {
		if err := d.materializeAll(use.t); err != nil {
			return Result{}, err
		}
		affected = append(affected, use.t)
		use.t.mu.RLock()
		for _, row := range use.t.Rows {
			if row == nil {
				continue
			}
			for _, ci := range use.cols {
				if ci >= len(row) || row[ci].IsNull() {
					continue
				}
				if n := utf8.RuneCountInString(row[ci].String()); n > maxLen {
					maxLen = n
				}
			}
		}
		use.t.mu.RUnlock()
	}
	if maxLen > maxVarCharLength {
		return Result{}, fmt.Errorf("automatic VARCHAR length %d exceeds maximum %d", maxLen, maxVarCharLength)
	}
	if maxLen < 1 {
		maxLen = 1
	}
	for _, use := range uses {
		t := use.t
		t.mu.Lock()
		for _, ci := range use.cols {
			c := &t.Cols[ci]
			for _, row := range t.Rows {
				if row == nil || ci >= len(row) || row[ci].IsNull() {
					continue
				}
				row[ci] = StringOf(TypeVarChar, row[ci].String())
			}
			if c.HasDefault && !c.Default.IsNull() && c.Default.Kind == TypeEnum {
				c.Default = StringOf(TypeVarChar, c.Default.String())
			}
			c.Type = TypeVarChar
			c.Length = maxLen
			c.EnumName = ""
			c.ElemType = TypeInvalid
		}
		t.indexCache = nil
		t.mu.Unlock()

		store := t.versionStore()
		store.mu.Lock()
		for _, chain := range store.chains {
			for _, rv := range chain {
				if rv.row == nil {
					continue
				}
				for _, ci := range use.cols {
					if ci < len(rv.row) && !rv.row[ci].IsNull() {
						rv.row[ci] = StringOf(TypeVarChar, rv.row[ci].String())
					}
				}
			}
		}
		store.mu.Unlock()
	}
	d.mu.Lock()
	delete(d.enums, s.Name)
	d.mu.Unlock()
	flushErr := d.Flush()
	for _, t := range affected {
		t.mu.Lock()
		t.Rows = make([]Row, len(t.Flags))
		t.mu.Unlock()
		d.rows.dropTable(t.Name)
	}
	if flushErr != nil {
		return Result{}, flushErr
	}
	return Result{}, d.RemoveMasterType(s.Name)
}

func (d *DB) resolveEnumRowLabels(t *Table, row Row) error {
	for i, col := range t.Cols {
		if i >= len(row) || row[i].IsNull() {
			continue
		}
		if col.Type != TypeEnum && !(col.Type == TypeArray && col.ElemType == TypeEnum) {
			continue
		}
		def := d.enums[col.EnumName]
		if def == nil {
			return fmt.Errorf("unknown enum type %q", col.EnumName)
		}
		if err := resolveEnumValueLabels(&row[i], def); err != nil {
			return err
		}
	}
	return nil
}

func resolveEnumValueLabels(v *Value, def *EnumDef) error {
	if v.IsNull() {
		return nil
	}
	switch v.Kind {
	case TypeEnum:
		ev, _ := v.Extra.(EnumValue)
		label, ok := def.LabelByID(ev.ID)
		if !ok {
			return fmt.Errorf("invalid %s case id %d", def.Name, ev.ID)
		}
		ev.Label = label
		v.Extra = ev
	case TypeArray:
		arr, _ := v.Extra.([]Value)
		for i := range arr {
			if err := resolveEnumValueLabels(&arr[i], def); err != nil {
				return err
			}
		}
		v.Extra = arr
	case TypeDict:
		m, _ := v.Extra.(map[string]Value)
		for k := range m {
			item := m[k]
			if err := resolveEnumValueLabels(&item, def); err != nil {
				return err
			}
			m[k] = item
		}
		v.Extra = m
	}
	return nil
}
