// SPDX-License-Identifier: MIT

package engine

import (
	"path/filepath"
	"sort"
)

func (d *DB) logScanTable(plan *logSelectPlan) (*Table, error) {
	eng, lt, ok := d.logTableForRead(plan.Table)
	if !ok {
		return nil, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", plan.Table)
	}
	rows, err := d.scanLogRows(eng, lt.Name, plan.From, plan.To, plan.Limit)
	if err != nil {
		return nil, err
	}
	cols := append([]Column(nil), lt.Columns...)
	cols = append(cols,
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
	return &Table{Name: plan.Table, Cols: cols, Rows: out, RowIDs: ids, Flags: flags}, nil
}

func (d *DB) scanLogRows(eng *logEngine, name string, from, to int64, limit int) ([]logRow, error) {
	archives := d.LogArchives(name)
	if len(archives) == 0 {
		return eng.Scan(name, from, to, limit)
	}
	sort.Slice(archives, func(i, j int) bool {
		if archives[i].Cutoff != archives[j].Cutoff {
			return archives[i].Cutoff < archives[j].Cutoff
		}
		return archives[i].Archive < archives[j].Archive
	})
	var out []logRow
	remaining := limit
	for _, a := range archives {
		ae, err := d.logEngineAt(filepath.Join(d.dir, a.File))
		if err != nil {
			return nil, err
		}
		rows, err := ae.Scan(a.Archive, from, to, remaining)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		if remaining > 0 {
			remaining -= len(rows)
			if remaining <= 0 {
				return out, nil
			}
		}
	}
	rows, err := eng.Scan(name, from, to, remaining)
	if err != nil {
		return nil, err
	}
	out = append(out, rows...)
	return out, nil
}
