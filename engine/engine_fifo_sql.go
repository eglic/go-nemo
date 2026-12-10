// SPDX-License-Identifier: MIT

package engine

// SQL bridge for the FIFO engine. FIFO is a separate file and does not join
// NEMO transactions; SELECT is read-only management, FIFO POP is the only
// destructive dequeue path.

import (
	"context"
	"fmt"
	"strings"
)

func fifoAllowedType(t Type) bool {
	switch t {
	case TypeBoolean, TypeSmallInt, TypeInteger, TypeBigInt, TypeReal, TypeDouble,
		TypeNumeric, TypeText, TypeVarChar, TypeChar, TypeBytea,
		TypeDate, TypeTime, TypeTimestamp, TypeTimestampTZ:
		return true
	}
	return false
}

func fifoColumnsFromDDL(cols []Column) ([]fifoColumn, error) {
	out := make([]fifoColumn, 0, len(cols))
	for _, c := range cols {
		if c.PrimaryKey || c.AutoIncrement || c.Unique {
			return nil, fmt.Errorf("FIFO columns do not support key/unique attributes: %s", c.Name)
		}
		if !fifoAllowedType(c.Type) {
			return nil, fmt.Errorf("FIFO column %s has unsupported type %s", c.Name, c.Type)
		}
		out = append(out, fifoColumn{Name: strings.ToLower(c.Name), Type: c.Type, Length: c.Length, Nullable: c.Nullable})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("FIFO table requires at least one column")
	}
	return out, nil
}

func (d *DB) createFIFOSQL(s *xddl) (Result, error) {
	if strings.Contains(s.Name, ".") {
		return Result{}, fmt.Errorf("FIFO tables live in the main schema only")
	}
	f, err := d.FIFOEngine()
	if err != nil {
		return Result{}, err
	}
	cols, err := fifoColumnsFromDDL(s.Columns)
	if err != nil {
		return Result{}, err
	}
	capacity := uint32(s.FIFOCapacity)
	if capacity == 0 {
		capacity = fifoDefaultCapacity
	}
	delay := uint32(fifoDefaultDelay)
	if s.FIFODelaySet {
		delay = uint32(s.FIFODelay)
	}
	if err := f.CreateQueueOptions(s.Name, cols, capacity, delay); err != nil {
		if s.IfNotExists && ErrorKindOf(err) == ErrorAlreadyExists {
			return Result{}, nil
		}
		return Result{}, err
	}
	return Result{}, nil
}

func (d *DB) dropFIFOSQL(s *xddl) (Result, error) {
	f := d.fifoEngineIfExists()
	if f == nil {
		if s.IfExists {
			return Result{}, nil
		}
		return Result{}, wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", s.Name)
	}
	if err := f.DropQueue(s.Name); err != nil {
		if s.IfExists && ErrorKindOf(err) == ErrorNotFound {
			return Result{}, nil
		}
		return Result{}, err
	}
	return Result{}, nil
}

func (d *DB) fifoInsertSQL(f *fifoEngine, q *fifoQueue, s *xinsert, args []any) (Result, error) {
	if len(s.Returning) > 0 {
		return Result{}, wrapError(ErrorInvalid, ErrInvalid, "FIFO INSERT ... RETURNING is not supported yet")
	}
	rows, err := d.valuesForInsert(s, args, nil)
	if err != nil {
		return Result{}, err
	}
	if q.Capacity > 0 && q.Count+uint64(len(rows)) > uint64(q.Capacity) {
		return Result{}, wrapError(ErrorConstraint, ErrConstraint, "FIFO queue %q is full (capacity %d)", q.Name, q.Capacity)
	}
	env := &evalEnv{db: d, args: args}
	colPos := make([]int, len(q.Columns))
	if len(s.Cols) == 0 {
		if len(rows) > 0 && len(rows[0]) != len(q.Columns) {
			return Result{}, wrapError(ErrorConstraint, ErrConstraint, "FIFO queue %q expects %d values, got %d", q.Name, len(q.Columns), len(rows[0]))
		}
		for i := range colPos {
			colPos[i] = i
		}
	} else {
		if len(s.Cols) != len(q.Columns) {
			return Result{}, wrapError(ErrorConstraint, ErrConstraint, "FIFO queue %q expects columns %v", q.Name, fifoColumnNames(q.Columns))
		}
		for i := range colPos {
			colPos[i] = -1
		}
		for i, name := range s.Cols {
			pos := -1
			for j, c := range q.Columns {
				if strings.EqualFold(c.Name, name) {
					pos = j
					break
				}
			}
			if pos < 0 {
				return Result{}, wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q has no column %q", q.Name, name)
			}
			colPos[i] = pos
		}
	}
	for _, exprs := range rows {
		row := make([]Value, len(q.Columns))
		for i := range row {
			row[i] = NullValue()
		}
		for i, e := range exprs {
			v, err := evalX(e, &rowCtx{}, env)
			if err != nil {
				return Result{}, err
			}
			row[colPos[i]] = v
		}
		if _, err := f.Enqueue(q.Name, row); err != nil {
			return Result{}, err
		}
	}
	return Result{RowsAffected: int64(len(rows))}, nil
}

func fifoColumnNames(cols []fifoColumn) []string {
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = c.Name
	}
	return names
}

// fifoVirtualTable materialises queued rows for a read-only SELECT.
func (d *DB) fifoVirtualTable(f *fifoEngine, q *fifoQueue) (*Table, error) {
	rows, err := f.allRows(q.Name)
	if err != nil {
		return nil, err
	}
	cols := make([]Column, 0, len(q.Columns)+1)
	for _, c := range q.Columns {
		cols = append(cols, Column{Name: c.Name, Type: c.Type, Length: c.Length, Nullable: c.Nullable})
	}
	cols = append(cols, Column{Name: "__seq", Type: TypeBigInt, Hidden: true})
	out := make([]Row, 0, len(rows))
	ids := make([]uint64, 0, len(rows))
	flags := make([]uint8, 0, len(rows))
	for _, r := range rows {
		row := append([]Value(nil), r.Vals...)
		row = append(row, IntValue(int64(r.Seq)))
		out = append(out, row)
		ids = append(ids, r.Seq)
		flags = append(flags, flagCommitted)
	}
	return &Table{Name: q.Name, Cols: cols, Rows: out, RowIDs: ids, Flags: flags}, nil
}

func (d *DB) fifoStatementX(ctx context.Context, s *xfifo, args []any) (ResultSet, Result, error) {
	f := d.fifoEngineIfExists()
	if f == nil {
		return ResultSet{}, Result{}, wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", s.Name)
	}
	q, err := f.queue(s.Name)
	if err != nil {
		return ResultSet{}, Result{}, err
	}
	cols := fifoColumnNames(q.Columns)
	switch s.Kind {
	case "POP":
		rows, err := f.Pop(s.Name, s.Limit)
		if err != nil {
			return ResultSet{}, Result{}, err
		}
		rs := ResultSet{Columns: cols}
		for _, row := range rows {
			rs.Rows = append(rs.Rows, Row(append([]Value(nil), row...)))
		}
		return rs, Result{RowsAffected: int64(len(rows))}, nil
	case "PEEK":
		rows, err := f.PeekRows(s.Name, s.Limit)
		if err != nil {
			return ResultSet{}, Result{}, err
		}
		rs := ResultSet{Columns: cols}
		for _, r := range rows {
			rs.Rows = append(rs.Rows, Row(append([]Value(nil), r.Vals...)))
		}
		return rs, Result{}, nil
	case "STAT":
		st, err := f.Stats(s.Name)
		if err != nil {
			return ResultSet{}, Result{}, err
		}
		return ResultSet{
			Columns: []string{"name", "count", "next_seq", "capacity", "delay_seconds", "delayed"},
			Rows: []Row{{
				StringValue(st.Name), IntValue(int64(st.Count)), IntValue(int64(st.NextSeq)),
				IntValue(int64(st.Capacity)), IntValue(int64(st.DelaySeconds)), IntValue(int64(st.Delayed)),
			}},
		}, Result{}, nil
	default:
		return ResultSet{}, Result{}, fmt.Errorf("unsupported FIFO operation %q", s.Kind)
	}
}
