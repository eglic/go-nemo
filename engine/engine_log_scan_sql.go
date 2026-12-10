// SPDX-License-Identifier: MIT

package engine

func (d *DB) logScanX(s *xlogscan) (ResultSet, error) {
	eng := d.logEngineIfExists()
	if eng == nil {
		return ResultSet{}, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", s.Name)
	}
	cols, ok := eng.Table(s.Name)
	if !ok {
		return ResultSet{}, wrapError(ErrorNotFound, ErrNotFound, "LOG table %q does not exist", s.Name)
	}
	limit := 0
	if s.Limit > 0 {
		limit = s.Limit + s.Offset
	}
	rows, err := eng.Scan(s.Name, s.From, s.To, limit)
	if err != nil {
		return ResultSet{}, err
	}
	if s.Offset > 0 {
		if s.Offset >= len(rows) {
			rows = nil
		} else {
			rows = rows[s.Offset:]
		}
	}
	name := make([]string, 0, len(cols)+2)
	for _, c := range cols {
		name = append(name, c.Name)
	}
	name = append(name, "__seq", "__timestamp")
	rs := ResultSet{Columns: name}
	for _, r := range rows {
		row := append([]Value(nil), r.Vals...)
		row = append(row, IntValue(r.Seq), IntValue(r.Timestamp))
		rs.Rows = append(rs.Rows, row)
	}
	return rs, nil
}
