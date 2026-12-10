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
	fifoSpaceName := ""
	if s.Space != "" {
		if s.SpaceEngine != "" && s.SpaceEngine != "fifo" {
			return Result{}, fmt.Errorf("CREATE FIFO TABLE ... IN %s SPACE is not valid", strings.ToUpper(s.SpaceEngine))
		}
		fifoSpaceName = s.Space
		if _, ok := d.Spaces().Get("fifo", fifoSpaceName); !ok {
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "space fifo.%s does not exist", fifoSpaceName)
		}
	}
	var f *fifoEngine
	var err error
	if fifoSpaceName != "" {
		sp, _ := d.Spaces().Get("fifo", fifoSpaceName)
		f, err = d.fifoSpaceEngine(masterSpaceFromRef(sp))
	} else {
		f, err = d.FIFOEngine()
	}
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
	lease := uint32(fifoDefaultLease)
	if s.FIFOLease > 0 {
		lease = uint32(s.FIFOLease)
	}
	retry := uint32(fifoDefaultRetry)
	if s.FIFORetrySet {
		retry = uint32(s.FIFORetry)
	}
	mcols := make([]Column, 0, len(cols))
	for _, c := range cols {
		mcols = append(mcols, Column{Name: c.Name, Type: c.Type, Length: c.Length, Nullable: c.Nullable})
	}
	schema, name, space := d.masterTableParts(s.Name, "fifo")
	if fifoSpaceName != "" {
		space = fifoSpaceName
	}
	if _, err := d.RegisterMasterTableState(schema, name, "fifo", space, "", "creating", mcols); err != nil {
		return Result{}, err
	}
	if err := f.CreateQueueFull(s.Name, cols, capacity, delay, lease, retry, s.FIFOFailAction); err != nil {
		if s.IfNotExists && ErrorKindOf(err) == ErrorAlreadyExists {
			_ = d.RemoveMasterTable(schema, name)
			return Result{}, nil
		}
		_ = d.RemoveMasterTable(schema, name)
		return Result{}, err
	}
	return Result{}, d.SetMasterTableState(schema, name, "active")
}

func (d *DB) dropFIFOSQL(s *xddl) (Result, error) {
	f, err := d.fifoEngineForTableIfExists(s.Name)
	if err != nil {
		return Result{}, err
	}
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
	schema, name, _ := d.masterTableParts(s.Name, "fifo")
	_ = d.RemoveMasterTable(schema, name)
	return Result{}, nil
}

func (d *DB) fifoPendingRows(q *fifoQueue, s *xinsert, args []any) ([][]Value, error) {
	rows, err := d.valuesForInsert(s, args, nil)
	if err != nil {
		return nil, err
	}
	if q.Capacity > 0 && q.Count+q.InflightCount+uint64(len(rows)) > uint64(q.Capacity) {
		return nil, wrapError(ErrorConstraint, ErrConstraint, "FIFO queue %q is full (capacity %d)", q.Name, q.Capacity)
	}
	env := &evalEnv{db: d, args: args}
	colPos := make([]int, len(q.Columns))
	if len(s.Cols) == 0 {
		if len(rows) > 0 && len(rows[0]) != len(q.Columns) {
			return nil, wrapError(ErrorConstraint, ErrConstraint, "FIFO queue %q expects %d values, got %d", q.Name, len(q.Columns), len(rows[0]))
		}
		for i := range colPos {
			colPos[i] = i
		}
	} else {
		if len(s.Cols) > len(q.Columns) {
			return nil, wrapError(ErrorConstraint, ErrConstraint, "FIFO queue %q expects columns %v", q.Name, fifoColumnNames(q.Columns))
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
				return nil, wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q has no column %q", q.Name, name)
			}
			colPos[i] = pos
		}
	}
	out := make([][]Value, 0, len(rows))
	for _, exprs := range rows {
		row := make([]Value, len(q.Columns))
		for i := range row {
			row[i] = NullValue()
		}
		for i, e := range exprs {
			v, err := evalX(e, &rowCtx{}, env)
			if err != nil {
				return nil, err
			}
			row[colPos[i]] = v
		}
		out = append(out, row)
	}
	return out, nil
}

func (d *DB) fifoInsertSQL(f *fifoEngine, q *fifoQueue, s *xinsert, args []any) (Result, error) {
	rows, err := d.fifoPendingRows(q, s, args)
	if err != nil {
		return Result{}, err
	}
	for _, row := range rows {
		if _, _, err := f.EnqueueMessage(q.Name, row); err != nil {
			return Result{}, err
		}
	}
	return Result{RowsAffected: int64(len(rows))}, nil
}

// fifoInsertReturning enqueues rows and evaluates RETURNING against the
// generated __msg_id/__seq hidden columns.
func (d *DB) fifoInsertReturning(f *fifoEngine, q *fifoQueue, s *xinsert, args []any) (ResultSet, error) {
	rows, err := d.fifoPendingRows(q, s, args)
	if err != nil {
		return ResultSet{}, err
	}
	cols := make([]Column, 0, len(q.Columns)+2)
	for _, c := range q.Columns {
		cols = append(cols, Column{Name: c.Name, Type: c.Type, Length: c.Length, Nullable: c.Nullable})
	}
	cols = append(cols,
		Column{Name: "__msg_id", Type: TypeBigInt, Hidden: true},
		Column{Name: "__seq", Type: TypeBigInt, Hidden: true},
	)
	table := &Table{Name: q.Name, Cols: cols}
	for _, row := range rows {
		msgID, seq, err := f.EnqueueMessage(q.Name, row)
		if err != nil {
			return ResultSet{}, err
		}
		full := append([]Value(nil), row...)
		full = append(full, IntValue(int64(msgID)), IntValue(int64(seq)))
		table.Rows = append(table.Rows, full)
	}
	projected, names := expandProjection(s.Returning, table.Cols, table.Name)
	rs := ResultSet{Columns: names}
	env := &evalEnv{db: d, args: args}
	for _, row := range table.Rows {
		c := &rowCtx{values: row, names: columnNames(table.Cols), scopes: map[string]int{table.Name: 0}}
		vals, err := evalProjection(projected, c, env)
		if err != nil {
			return ResultSet{}, err
		}
		rs.Rows = append(rs.Rows, vals)
	}
	return rs, nil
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
	cols = append(cols,
		Column{Name: "__msg_id", Type: TypeBigInt, Hidden: true},
		Column{Name: "__retry", Type: TypeInteger, Hidden: true},
		Column{Name: "__seq", Type: TypeBigInt, Hidden: true},
	)
	out := make([]Row, 0, len(rows))
	ids := make([]uint64, 0, len(rows))
	flags := make([]uint8, 0, len(rows))
	for _, r := range rows {
		row := append([]Value(nil), r.Vals...)
		row = append(row, IntValue(int64(r.MsgID)), IntValue(int64(r.Retry)), IntValue(int64(r.Seq)))
		out = append(out, row)
		ids = append(ids, r.Seq)
		flags = append(flags, flagCommitted)
	}
	return &Table{Name: q.Name, Cols: cols, Rows: out, RowIDs: ids, Flags: flags}, nil
}

func (d *DB) fifoStatementX(ctx context.Context, s *xfifo, args []any) (ResultSet, Result, error) {
	f, q, ok, err := d.fifoQueueForRead(s.Name)
	if err != nil {
		return ResultSet{}, Result{}, err
	}
	if f == nil || !ok {
		return ResultSet{}, Result{}, wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", s.Name)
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
	case "CLAIM":
		rows, err := f.Claim(s.Name, s.Limit, s.Timeout)
		if err != nil {
			return ResultSet{}, Result{}, err
		}
		rs := ResultSet{Columns: append(append([]string{}, cols...), "__msg_id", "__claim_token", "__lease_until")}
		for _, r := range rows {
			row := append([]Value(nil), r.Vals...)
			row = append(row, IntValue(int64(r.MsgID)), IntValue(int64(r.Token)), IntValue(r.LeaseUntil))
			rs.Rows = append(rs.Rows, Row(row))
		}
		return rs, Result{RowsAffected: int64(len(rows))}, nil
	case "ACK":
		if err := f.Ack(s.Name, s.MsgID, s.Token); err != nil {
			return ResultSet{}, Result{}, err
		}
		return ResultSet{Columns: []string{"affected"}, Rows: []Row{{IntValue(1)}}}, Result{RowsAffected: 1}, nil
	case "FAIL":
		if err := f.Fail(s.Name, s.MsgID, s.Token, s.Action); err != nil {
			return ResultSet{}, Result{}, err
		}
		return ResultSet{Columns: []string{"affected"}, Rows: []Row{{IntValue(1)}}}, Result{RowsAffected: 1}, nil
	case "FAILED":
		rows, err := f.FailedRows(s.Name, s.Limit)
		if err != nil {
			return ResultSet{}, Result{}, err
		}
		rs := ResultSet{Columns: append(append([]string{}, cols...), "__msg_id", "__retry", "__failed_at")}
		for _, r := range rows {
			row := append([]Value(nil), r.Vals...)
			row = append(row, IntValue(int64(r.MsgID)), IntValue(int64(r.Retry)), IntValue(r.FailedAt))
			rs.Rows = append(rs.Rows, Row(row))
		}
		return rs, Result{}, nil
	case "FAILED_DROP":
		if err := f.DropFailed(s.Name, s.MsgID); err != nil {
			return ResultSet{}, Result{}, err
		}
		return ResultSet{Columns: []string{"affected"}, Rows: []Row{{IntValue(1)}}}, Result{RowsAffected: 1}, nil
	case "RETRY":
		if err := f.RetryFailed(s.Name, s.MsgID); err != nil {
			return ResultSet{}, Result{}, err
		}
		return ResultSet{Columns: []string{"affected"}, Rows: []Row{{IntValue(1)}}}, Result{RowsAffected: 1}, nil
	case "STAT":
		st, err := f.Stats(s.Name)
		if err != nil {
			return ResultSet{}, Result{}, err
		}
		return ResultSet{
			Columns: []string{"name", "count", "next_seq", "capacity", "delay_seconds", "delayed", "inflight", "failed", "lease_seconds", "retry", "fail_action"},
			Rows: []Row{{
				StringValue(st.Name), IntValue(int64(st.Count)), IntValue(int64(st.NextSeq)),
				IntValue(int64(st.Capacity)), IntValue(int64(st.DelaySeconds)), IntValue(int64(st.Delayed)),
				IntValue(int64(st.Inflight)), IntValue(int64(st.Failed)),
				IntValue(int64(st.LeaseSeconds)), IntValue(int64(st.Retry)), StringValue(st.FailAction),
			}},
		}, Result{}, nil
	default:
		return ResultSet{}, Result{}, fmt.Errorf("unsupported FIFO operation %q", s.Kind)
	}
}
