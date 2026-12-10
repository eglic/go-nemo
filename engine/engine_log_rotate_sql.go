// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"path/filepath"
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
	schema := "main"
	if i := indexByte(s.Name, '.'); i > 0 {
		schema = s.Name[:i]
	}
	space := s.Space
	if space == "" {
		space, _ = d.SchemaDefaultSpace(schema, "log")
	}
	if space == "" {
		return Result{}, fmt.Errorf("no LOG space for schema %s", schema)
	}
	var target MasterSpace
	found := false
	for _, sp := range d.MasterSpaces() {
		if sp.Engine == "log" && sp.Name == space {
			target = sp
			found = true
			break
		}
	}
	if !found {
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "log space %q does not exist", space)
	}
	cutoff := day.UnixNano()
	archive := s.Name + "_" + day.Format("20060102")
	mainFile := logEnginePath(d.dir)
	targetFile := filepath.Join(d.dir, target.File)
	var moved int64
	if targetFile == mainFile {
		_, moved, err = eng.Rotate(s.Name, cutoff)
	} else {
		cols, ok := eng.Table(s.Name)
		if !ok {
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", s.Name)
		}
		rows, _ := eng.Rows(s.Name)
		var oldRows []logRow
		for _, r := range rows {
			if r.Timestamp < cutoff {
				oldRows = append(oldRows, r)
			}
		}
		if len(oldRows) == 0 {
			return Result{}, fmt.Errorf("nothing to rotate before cutoff")
		}
		ae, err := d.logEngineAt(targetFile)
		if err != nil {
			return Result{}, err
		}
		if _, ok := ae.Table(archive); ok {
			return Result{}, fmt.Errorf("LOG archive %q already exists in space %s", archive, space)
		}
		if err := ae.CreateTable(archive, cols, 64*1024); err != nil {
			return Result{}, err
		}
		for _, r := range oldRows {
			if _, _, err := ae.Append(archive, r.Vals); err != nil {
				return Result{}, err
			}
		}
		if moved, err = eng.RemoveBefore(s.Name, cutoff); err != nil {
			return Result{}, err
		}
	}
	if err != nil {
		return Result{}, err
	}
	if err := d.RegisterLogArchive(MasterLogArchive{Source: s.Name, Archive: archive, Space: space, File: target.File, Cutoff: cutoff}); err != nil {
		return Result{}, err
	}
	return Result{RowsAffected: moved}, nil
}

func indexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}
