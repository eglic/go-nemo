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
		if s.IfNotExists {
			if _, exists := d.Spaces().Get(s.Engine, s.Name); exists {
				return Result{}, nil
			}
		}
		if err := d.CreateSpace(s.Engine, s.Name, s.Page, s.Comment); err != nil {
			return Result{}, err
		}
		return Result{}, d.EnsureSpaceFile(s.Engine, s.Name)
	case "DROP":
		if s.Engine == "nemo" {
			d.closeNemoSpaceForDrop(s.Name)
		}
		d.closeSpaceEnginesForDrop(s.Engine, s.Name)
		return Result{}, d.DropSpace(s.Engine, s.Name)
	case "ALTER":
		return Result{}, d.AlterSpacePage(s.Engine, s.Name, s.Page)
	case "FORMAT":
		if s.Engine == "nemo" {
			d.closeNemoSpaceForDrop(s.Name)
		}
		d.closeSpaceEnginesForDrop(s.Engine, s.Name)
		if err := d.FormatSpace(s.Engine, s.Name, s.As, s.Page); err != nil {
			return Result{}, err
		}
		return Result{}, d.EnsureSpaceFile(s.As, s.Name)
	}
	return Result{}, fmt.Errorf("unsupported SPACE statement %q", s.Kind)
}
