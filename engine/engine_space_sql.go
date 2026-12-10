// SPDX-License-Identifier: MIT

package engine

import "fmt"

func (d *DB) spaceX(s *xspace) (Result, error) {
	if d.readOnly {
		return Result{}, wrapError(ErrorReadOnly, ErrReadOnly, "SPACE DDL requires a writable database")
	}
	if d.master == nil {
		return Result{}, fmt.Errorf("master catalog is not loaded")
	}
	switch s.Kind {
	case "CREATE":
		return Result{}, d.CreateSpace(s.Engine, s.Name, s.Page)
	case "DROP":
		return Result{}, d.DropSpace(s.Engine, s.Name)
	case "ALTER":
		return Result{}, d.AlterSpacePage(s.Engine, s.Name, s.Page)
	case "FORMAT":
		return Result{}, d.FormatSpace(s.Engine, s.Name, s.As, s.Page)
	}
	return Result{}, fmt.Errorf("unsupported SPACE statement %q", s.Kind)
}
