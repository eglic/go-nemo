// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"path/filepath"
	"time"
)

func (d *DB) findLogArchive(source, archive string) (MasterLogArchive, bool) {
	for _, a := range d.LogArchives(source) {
		if a.Archive == archive {
			return a, true
		}
	}
	return MasterLogArchive{}, false
}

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
	existing, hasExisting := d.findLogArchive(s.Name, archive)
	if hasExisting {
		if existing.Space != space || existing.File != target.File {
			return Result{}, fmt.Errorf("archive %q is already registered in another space", archive)
		}
	}
	var moved int64
	if targetFile == mainFile {
		if hasExisting {
			moved, err = eng.RemoveBefore(s.Name, cutoff)
			return Result{RowsAffected: moved}, err
		}
		// Rotate resumes a partially copied archive (crash before master
		// registration) and prunes the source in its final chunk.
		if _, moved, err = eng.Rotate(s.Name, cutoff); err != nil {
			return Result{}, err
		}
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
		ae, err := d.logEngineAt(targetFile)
		if err != nil {
			return Result{}, err
		}
		archiveRows, archiveExists := ae.Rows(archive)
		if hasExisting {
			// A previous attempt registered the archive. Finish the source prune.
			moved, err = eng.RemoveBefore(s.Name, cutoff)
			return Result{RowsAffected: moved}, err
		}
		if !archiveExists {
			if len(oldRows) == 0 {
				return Result{}, fmt.Errorf("nothing to rotate before cutoff")
			}
			if err := ae.CreateTable(archive, cols, 64*1024); err != nil {
				return Result{}, err
			}
		}
		// Copy only rows the archive does not hold yet, preserving original
		// seq/timestamp; a crash mid-copy resumes here.
		have := make(map[int64]struct{}, len(archiveRows))
		for _, r := range archiveRows {
			have[r.Seq] = struct{}{}
		}
		var remaining []logRow
		for _, r := range oldRows {
			if _, ok := have[r.Seq]; !ok {
				remaining = append(remaining, r)
			}
		}
		if len(remaining) > 0 {
			if err := ae.AppendRows(archive, remaining); err != nil {
				return Result{}, err
			}
		}
		if err := d.RegisterLogArchive(MasterLogArchive{Source: s.Name, Archive: archive, Space: space, File: target.File, Cutoff: cutoff}); err != nil {
			return Result{}, err
		}
		moved, err = eng.RemoveBefore(s.Name, cutoff)
		if err != nil {
			return Result{}, err
		}
		return Result{RowsAffected: moved}, nil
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
