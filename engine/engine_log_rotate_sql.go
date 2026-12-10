// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"time"
)

func (d *DB) rotateX(s *xrotate) (Result, error) {
	eng := d.logEngineIfExists()
	if eng == nil {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", s.Name)
	}
	day, err := time.ParseInLocation("2006-01-02", s.Before, time.Local)
	if err != nil {
		return Result{}, fmt.Errorf("BEFORE expects YYYY-MM-DD: %w", err)
	}
	if s.Space != "" {
		space, ok := d.SchemaDefaultSpace("main", "log")
		if !ok || space != s.Space {
			return Result{}, fmt.Errorf("cross-space LOG rotation is not implemented yet")
		}
	}
	archive, moved, err := eng.Rotate(s.Name, day.UnixNano())
	if err != nil {
		return Result{}, err
	}
	if err := d.RegisterLogArchive(MasterLogArchive{Source: s.Name, Archive: archive, Space: "main", File: "main.lg", Cutoff: day.UnixNano()}); err != nil {
		return Result{}, err
	}
	return Result{RowsAffected: moved}, nil
}
