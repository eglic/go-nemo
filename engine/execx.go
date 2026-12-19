// SPDX-License-Identifier: MIT

package engine

// Extended execution layer. It evaluates the AST produced by sqlx.go against
// the paged tables and mirrors the legacy engine's read-committed semantics.

import (
	"context"
	"fmt"
	"git.ziima.cn/eglic/nss-nemo/engine/vacuum"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
)

type rowCtx struct {
	values   []Value
	names    []string
	scopes   map[string]int // table alias -> starting index
	winRow   int            // original row index used by window evaluation
	rowIndex int            // source table row position used by index scans
}

func (c *rowCtx) get(table, name string) (Value, bool) {
	if table != "" {
		if start, ok := c.scopes[table]; ok {
			for i := start; i < len(c.names) && i < start+1000; i++ {
				if strings.EqualFold(c.names[i], name) {
					return c.values[i], true
				}
			}
		}
	}
	for i, n := range c.names {
		if strings.EqualFold(n, name) {
			return c.values[i], true
		}
	}
	return NullValue(), false
}

type evalEnv struct {
	db         *DB
	args       []any
	tx         *Tx
	agg        *aggState
	window     *windowCtx
	rowIdx     int
	ctx        context.Context
	constCache map[*funcExpr]Value
}

type windowCtx struct {
	values map[*funcExpr][]Value
}

type aggState struct {
	visible bool
	rows    []*rowCtx
	e       xexpr
	empty   bool // synthetic group for an empty input with no GROUP BY
}

// explainStatement reports the operators the executor will actually run for
// a parsed statement. It is deliberately a structural walk, not a cost model.
func explainStatement(st xstmt) ResultSet {
	rows := []Row{}
	add := func(format string, args ...any) {
		rows = append(rows, Row{StringValue(fmt.Sprintf(format, args...))})
	}
	switch s := st.(type) {
	case *xselect:
		for i, t := range s.From {
			if t.Sub != nil {
				add("%d: SUBQUERY SCAN", i+1)
			} else if t.Alias != "" {
				add("%d: SCAN %s AS %s", i+1, t.Name, t.Alias)
			} else {
				add("%d: SCAN %s", i+1, t.Name)
			}
			if t.Join != "" {
				add("%d: %s JOIN", i+1, t.Join)
			}
		}
		if s.Where != nil {
			add("FILTER")
		}
		if len(s.GroupBy) > 0 || s.Having != nil || containsAggProj(s.Proj) {
			add("AGGREGATE")
		}
		if s.Distinct {
			add("DEDUPLICATE")
		}
		if len(s.OrderBy) > 0 {
			add("SORT")
		}
		if s.SetOp != "" {
			add("SET %s", s.SetOp)
		}
		if s.Offset != nil {
			add("OFFSET")
		}
		if s.Limit != nil {
			add("LIMIT")
		}
	case *xinsert:
		add("INSERT INTO %s", s.Table)
	case *xupdate:
		add("UPDATE %s", s.Table)
	case *xdelete:
		add("DELETE FROM %s", s.Table)
	case *xddl:
		add("%s %s", s.Kind, s.Name)
	default:
		add("CONSTANT")
	}
	if len(rows) == 0 {
		add("RESULT")
	}
	return ResultSet{Columns: []string{"QUERY PLAN"}, Rows: rows}
}

func (d *DB) execX(ctx context.Context, st xstmt, args []any, tx *Tx) (Result, error) {
	switch s := st.(type) {
	case *xselect:
		return Result{}, fmt.Errorf("statement is not executable")
	case *xexplain:
		return Result{}, fmt.Errorf("statement is not executable")
	case *xinsert:
		return d.insertX(s, args, tx)
	case *xupdate:
		return d.updateX(s, args, tx)
	case *xdelete:
		return d.deleteX(s, args, tx)
	case *xddl:
		return d.ddlX(s, args)
	case *xspace:
		return d.spaceX(s)
	case *xrotate:
		return d.rotateX(s)
	case *xlogscan:
		_, err := d.logScanX(s)
		return Result{}, err
	case *xfifo:
		if tx != nil && !tx.implicit {
			return Result{}, wrapError(ErrorInvalid, ErrInvalid, "FIFO tables do not support explicit transactions")
		}
		_, res, err := d.fifoStatementX(ctx, s, args)
		return res, err
	case *xcontrol:
		return d.controlX(s, args, tx)
	default:
		return Result{}, fmt.Errorf("unsupported statement")
	}
}

func (d *DB) queryX(ctx context.Context, st xstmt, args []any, tx *Tx) (ResultSet, error) {
	switch s := st.(type) {
	case *xselect:
		// An autocommit SELECT gets one statement-scoped snapshot. Without it
		// readTable would re-read commitTS for every relation in the statement,
		// so a concurrent commit between FROM and an index probe (or between
		// JOIN inputs) could mix two snapshots and misalign row indices.
		if tx == nil {
			stmt := d.statementTx()
			defer stmt.release()
			tx = stmt
		}
		return d.selectX(ctx, s, args, tx)
	case *xexplain:
		return explainStatement(s.Stmt), nil
	case *xshow:
		return d.showX(ctx, s)
	case *xlogscan:
		if tx != nil && !tx.implicit {
			return ResultSet{}, wrapError(ErrorInvalid, ErrInvalid, "LOG tables do not support explicit transactions")
		}
		return d.logScanX(s)
	case *xfifo:
		if tx != nil && !tx.implicit {
			return ResultSet{}, wrapError(ErrorInvalid, ErrInvalid, "FIFO tables do not support explicit transactions")
		}
		rs, _, err := d.fifoStatementX(ctx, s, args)
		return rs, err
	case *xcontrol:
		return ResultSet{}, fmt.Errorf("statement is not a SELECT")
	case *xinsert:
		if len(s.Returning) > 0 {
			if f, q, ok, err := d.fifoQueueForRead(s.Table); err != nil {
				return ResultSet{}, err
			} else if ok {
				if tx != nil && !tx.implicit {
					return ResultSet{}, wrapError(ErrorInvalid, ErrInvalid, "FIFO tables do not support explicit transactions")
				}
				return d.fifoInsertReturning(f, q, s, args)
			}
			return d.insertReturning(s, args, tx)
		}
		return ResultSet{}, nil
	case *xupdate:
		if len(s.Returning) > 0 {
			return d.updateReturning(s, args, tx)
		}
		return ResultSet{}, nil
	case *xdelete:
		if len(s.Returning) > 0 {
			return d.deleteReturning(s, args, tx)
		}
		return ResultSet{}, nil
	default:
		return ResultSet{}, fmt.Errorf("statement is not a SELECT")
	}
}

func (d *DB) showX(ctx context.Context, s *xshow) (ResultSet, error) {
	switch s.Kind {
	case "TABLES":
		schema := s.Schema
		if schema == "" {
			schema = "main"
		}
		if schema == "metadata" {
			out := virtualTableNames()
			rs := ResultSet{Columns: []string{"Tables_in_metadata"}, ColumnTypes: []Type{TypeText}}
			for _, name := range out {
				rs.Rows = append(rs.Rows, Row{StringValue(name)})
			}
			return rs, nil
		}
		d.mu.RLock()
		names := make([]string, 0, len(d.tables))
		for name := range d.tables {
			if schema == "main" {
				if strings.Contains(name, ".") && !strings.HasPrefix(name, "main.") {
					continue
				}
			} else if !strings.HasPrefix(name, schema+".") {
				continue
			}
			names = append(names, name)
		}
		d.mu.RUnlock()
		sortStrings(names)
		rs := ResultSet{Columns: []string{"Tables_in_" + schema}, ColumnTypes: []Type{TypeText}}
		for _, name := range names {
			base := name
			if i := strings.IndexByte(base, '.'); i >= 0 {
				base = base[i+1:]
			}
			rs.Rows = append(rs.Rows, Row{StringOf(TypeText, base)})
		}
		return rs, nil
	case "DESCRIBE":
		name := s.Name
		d.mu.RLock()
		t := d.tables[name]
		if t == nil && !strings.Contains(name, ".") {
			t = d.tables["main."+name]
		}
		if t == nil {
			d.mu.RUnlock()
			return ResultSet{}, wrapError(ErrorNotFound, ErrNotFound, "table %q does not exist", name)
		}
		type colInfo struct {
			name, typ, null, key, def, extra string
		}
		cols := make([]colInfo, 0, len(t.Cols))
		for _, c := range t.Cols {
			if c.Name == "$" {
				continue
			}
			key := ""
			if c.PrimaryKey {
				key = "PRI"
			} else if c.Unique {
				key = "UNI"
			}
			def := ""
			if c.HasDefault {
				def = c.Default.String()
			}
			extra := ""
			if c.AutoIncrement {
				extra = "auto_increment"
			}
			typ := strings.ToUpper(c.Type.Name())
			if c.Length > 0 {
				typ += fmt.Sprintf("(%d)", c.Length)
			}
			if c.CaseMode != "" {
				extra = strings.TrimSpace(strings.ToUpper(c.CaseMode) + " " + extra)
			}
			cols = append(cols, colInfo{c.Name, typ, boolStr(c.Nullable), key, def, extra})
		}
		d.mu.RUnlock()
		rs := ResultSet{Columns: []string{"Field", "Type", "Null", "Key", "Default", "Extra"},
			ColumnTypes: []Type{TypeText, TypeText, TypeText, TypeText, TypeText, TypeText}}
		for _, c := range cols {
			rs.Rows = append(rs.Rows, Row{StringOf(TypeText, c.name), StringOf(TypeText, c.typ), StringOf(TypeText, c.null), StringOf(TypeText, c.key), StringOf(TypeText, c.def), StringOf(TypeText, c.extra)})
		}
		return rs, nil
	}
	return ResultSet{}, fmt.Errorf("unsupported SHOW")
}

func boolStr(v bool) string {
	if v {
		return "YES"
	}
	return "NO"
}

func (d *DB) controlX(s *xcontrol, args []any, tx *Tx) (Result, error) {
	switch s.Kind {
	case "BEGIN", "COMMIT", "ROLLBACK":
		// Transaction boundaries are managed by the CLI and database/sql.
		return Result{}, nil
	case "SAVEPOINT":
		if tx != nil {
			return Result{}, tx.Savepoint(s.Name)
		}
		return Result{}, nil
	case "ROLLBACK_TO":
		if tx != nil {
			return Result{}, tx.RollbackTo(s.Name)
		}
		return Result{}, nil
	case "RELEASE":
		if tx != nil {
			return Result{}, tx.Release(s.Name)
		}
		return Result{}, nil
	case "ANALYZE":
		return Result{}, d.Flush()
	case "COMMENT":
		return Result{}, d.setComment(s.Name, s.Value)
	case "REMOUNT_EXTERNAL":
		if s.Name == "" {
			for _, err := range d.RemountAllExternal() {
				return Result{}, err
			}
			return Result{}, nil
		}
		return Result{}, d.RemountExternal(s.Name)
	case "SET_VAR":
		switch s.Name {
		case "error_log":
			on, err := parseSwitch(s.Value)
			if err != nil {
				return Result{}, err
			}
			return Result{}, d.setErrorLog(on)
		case "point_precision":
			n, err := parsePrecision(s.Value, 15)
			if err != nil {
				return Result{}, err
			}
			d.pointPrecision.Store(int32(n))
			return Result{}, nil
		case "decimal_precision":
			n, err := parsePrecision(s.Value, 18)
			if err != nil {
				return Result{}, err
			}
			d.decimalPrecision.Store(int32(n))
			return Result{}, nil
		case "length_strict":
			strict, err := parseLengthStrict(s.Value)
			if err != nil {
				return Result{}, err
			}
			d.lengthStrict.Store(strict)
			return Result{}, nil
		case "engine_idle_time":
			n, err := strconv.Atoi(strings.TrimSpace(s.Value))
			if err != nil {
				return Result{}, fmt.Errorf("@@engine_idle_time expects an integer number of seconds, got %q", s.Value)
			}
			if n < 0 || int64(n) > MaxEngineIdleTime {
				return Result{}, fmt.Errorf("@@engine_idle_time must be between 0 and %d seconds", MaxEngineIdleTime)
			}
			d.engineIdleTime.Store(int64(n))
			return Result{}, nil
		case "kv_fsync_gate":
			n, err := strconv.Atoi(strings.TrimSpace(s.Value))
			if err != nil {
				return Result{}, fmt.Errorf("@@kv_fsync_gate expects an integer, got %q", s.Value)
			}
			if err := d.SetKVFsyncGate(n); err != nil {
				return Result{}, err
			}
			return Result{}, nil
		case "kv_garbage_percent":
			return Result{}, fmt.Errorf("@@kv_garbage_percent is read-only; set kv_garbage_percent in nemo.cnf")
		default:
			return Result{}, fmt.Errorf("system variable @@%s is not writable", s.Name)
		}
	case "CHECKPOINT":
		return Result{}, d.Checkpoint()
	case "VACUUM":
		if tx != nil && !tx.implicit {
			return Result{}, wrapError(ErrorInvalid, ErrInvalid, "VACUUM is not allowed inside an explicit transaction")
		}
		opts := vacuum.Options{Online: true, Full: s.Value == "full"}
		if s.Name != "" {
			eng, err := vacuum.ParseEngine(s.Name)
			if err != nil {
				return Result{}, err
			}
			opts.Engines = []vacuum.Engine{eng}
		}
		_, err := d.Vacuum(context.Background(), opts)
		return Result{}, err
	default:
		return Result{}, nil
	}
}

// ---- DDL --------------------------------------------------------------------

// ensureSchemaForTableLocked rejects tables in unknown schemas. d.mu must be held.
func ensureSchemaForTableLocked(d *DB, name string) error {
	i := strings.IndexByte(name, '.')
	if i < 0 {
		return nil
	}
	schema := name[:i]
	if _, ok := d.schemas[schema]; !ok {
		return wrapError(ErrorNotFound, ErrNotFound, "schema %q does not exist", schema)
	}
	return nil
}

// ensureTableBareNameLocked rejects duplicate bare table names across schemas.
// The legacy SQL state format indexes tables by bare name, so two schemas cannot
// both contain "t" without breaking binary compatibility. d.mu must be held.
func ensureTableBareNameLocked(d *DB, name, except string) error {
	bare := bareTableName(name)
	for existing := range d.tables {
		if existing == except {
			continue
		}
		if bareTableName(existing) == bare {
			return fmt.Errorf("table %q conflicts with %q: duplicate bare table name is not compatible with the legacy file format", name, existing)
		}
	}
	return nil
}

func (d *DB) setComment(target, value string) error {
	kind, name, ok := strings.Cut(target, ":")
	if !ok {
		return wrapError(ErrorInvalid, ErrInvalid, "invalid COMMENT target")
	}
	d.mu.Lock()
	var t *Table
	if kind == "TABLE" {
		t = d.tables[name]
	} else {
		i := strings.LastIndexByte(name, '.')
		if i <= 0 {
			return wrapError(ErrorInvalid, ErrInvalid, "COMMENT ON COLUMN expects table.column")
		}
		tableName := name[:i]
		t = d.tables[tableName]
		if t == nil && strings.HasPrefix(tableName, "main.") {
			t = d.tables[strings.TrimPrefix(tableName, "main.")]
		}
		name = name[i+1:]
	}
	if t == nil {
		d.mu.Unlock()
		return wrapError(ErrorNotFound, ErrNotFound, "table %q does not exist", name)
	}
	if t.External {
		d.mu.Unlock()
		return wrapError(ErrorReadOnly, ErrReadOnly, "external SQLite table %q is read-only", t.Name)
	}
	t.mu.Lock()
	if kind == "TABLE" {
		t.Comment = value
	} else {
		found := false
		for i := range t.Cols {
			if strings.EqualFold(t.Cols[i].Name, name) {
				t.Cols[i].Comment = value
				found = true
				break
			}
		}
		if !found {
			t.mu.Unlock()
			d.mu.Unlock()
			return wrapError(ErrorNotFound, ErrNotFound, "column %q does not exist", name)
		}
	}
	tName := t.Name
	t.mu.Unlock()
	d.mu.Unlock()
	if err := d.Flush(); err != nil {
		return err
	}
	schema, name, _ := d.masterTableParts(tName, "nemo")
	return d.BumpMasterTableVersion(schema, name)
}

func (d *DB) normalizeEnums(cols []Column, row Row) error {
	for i, c := range cols {
		if c.Type != TypeEnum || i >= len(row) || row[i].IsNull() {
			continue
		}
		def := d.enums[c.EnumName]
		if def == nil {
			return fmt.Errorf("unknown enum type %q", c.EnumName)
		}
		label := row[i].String()
		id, canonical, ok := def.Lookup(label)
		if !ok {
			return wrapError(ErrorConstraint, ErrConstraint, "invalid %s value %q", c.EnumName, label)
		}
		row[i] = Value{Kind: TypeEnum, Extra: EnumValue{ID: id, Label: canonical}}
	}
	return nil
}

// nemoColumnTypeError 是 NEMO 表引擎对"长内容类型"的统一拒绝文案：
// 这些类型属于专用引擎，不能出现在 NEMO 表的列定义里。
func nemoColumnTypeError(name string) error {
	switch strings.ToUpper(name) {
	case "TEXT":
		return fmt.Errorf("NEMO 引擎不支持列类型 TEXT：长文本请改用 FT 表")
	case "BLOB":
		return fmt.Errorf("NEMO 引擎不支持列类型 BLOB：长字节请改用 LFS 引擎")
	case "JSON", "JSONB":
		return fmt.Errorf("NEMO 引擎不支持列类型 %s：JSON 文档请改用 JSON 表", strings.ToUpper(name))
	}
	return nil
}

const (
	maxCharLength    = 512
	maxVarCharLength = 1024
	maxByteaLength   = 512
)

// tableColumnError validates one declared column: the NEMO type policy plus the
// declared length limits. Omitted lengths are allowed; the row-size limit still
// bounds the stored value.
func tableColumnError(c Column) error {
	if err := tableColumnTypeError(c.Type); err != nil {
		return err
	}
	if c.Type == TypeArray {
		if c.ElemType == TypeInvalid || c.ElemType == TypeNull {
			return fmt.Errorf("ARRAY requires ARRAY(SUBTYPE, LEN)")
		}
		if !arraySubtypeAllowed(c.ElemType) {
			return fmt.Errorf("ARRAY does not support subtype %s", c.ElemType.Name())
		}
		if c.ElemType == TypeEnum && c.EnumName == "" {
			return fmt.Errorf("ARRAY(ENUM, LEN) needs an enum type name")
		}
		if c.Length < 1 || c.Length > maxArrayElements {
			return fmt.Errorf("ARRAY length must be 1..%d, got %d", maxArrayElements, c.Length)
		}
		return nil
	}
	if c.Length <= 0 {
		return nil
	}
	switch c.Type {
	case TypeChar:
		if c.Length > maxCharLength {
			return fmt.Errorf("NEMO 引擎限制 CHAR 声明长度 ≤ %d，收到 CHAR(%d)", maxCharLength, c.Length)
		}
	case TypeVarChar:
		if c.Length > maxVarCharLength {
			return fmt.Errorf("NEMO 引擎限制 VARCHAR 声明长度 ≤ %d（UTF-8 码点），收到 VARCHAR(%d)", maxVarCharLength, c.Length)
		}
	case TypeBytea:
		if c.Length > maxByteaLength {
			return fmt.Errorf("NEMO 引擎限制 BYTEA 声明长度 ≤ %d 字节，收到 BYTEA(%d)", maxByteaLength, c.Length)
		}
	}
	return nil
}

// parseLengthStrict parses @@length_strict: on (raise) or off (truncate).
func parseLengthStrict(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "on", "true", "1", "yes":
		return true, nil
	case "off", "false", "0", "no":
		return false, nil
	}
	return false, fmt.Errorf("@@length_strict expects on|off, got %q", v)
}

func tableColumnTypeError(t Type) error {
	switch t {
	case TypeText:
		return nemoColumnTypeError(t.Name())
	case TypeJSONB:
		return nemoColumnTypeError(t.Name())
	case TypeInterval:
		return fmt.Errorf("INTERVAL is expression-only and cannot be a table column")
	}
	return nil
}

func (d *DB) ddlX(s *xddl, args []any) (Result, error) {
	res, err := d.ddlXInner(s, args)
	if err != nil {
		return res, err
	}
	if err := d.bumpDDLVersion(s); err != nil {
		return res, err
	}
	return res, nil
}

func (d *DB) bumpDDLVersion(s *xddl) error {
	switch s.Kind {
	case "ALTER_TABLE", "TRUNCATE_TABLE", "ALTER_JSON_TABLE", "TRUNCATE_LOG_TABLE":
		return d.bumpTableVersion(s.Name)
	case "CREATE_INDEX":
		return d.bumpTableVersion(s.Extra)
	}
	return nil
}

func (d *DB) ddlXInner(s *xddl, args []any) (Result, error) {
	switch s.Kind {
	case "CREATE_SCHEMA", "DROP_SCHEMA":
		if d.externalSchema(s.Name) {
			return Result{}, wrapError(ErrorReadOnly, ErrReadOnly, "external SQLite schema %q is read-only", s.Name)
		}
	case "CREATE_TABLE", "DROP_TABLE", "TRUNCATE_TABLE", "ALTER_TABLE", "CREATE_VIEW", "DROP_VIEW":
		if err := d.rejectExternalDDL(s.Name); err != nil {
			return Result{}, err
		}
	}
	switch s.Kind {
	case "CREATE_KV_TABLE":
		return d.createKVTableSQL(s)
	case "DROP_KV_TABLE":
		return d.dropKVTableSQL(s)
	case "CREATE_FUNCTION":
		_, err := d.RegisterMasterFunction(s.Name, s.FunctionSig, s.FunctionBody)
		return Result{}, err
	case "DROP_FUNCTION":
		if err := d.RemoveMasterFunction(s.Name); err != nil && !s.IfExists {
			return Result{}, err
		}
		return Result{}, nil
	case "CREATE_LOG_TABLE":
		return d.createLogTableSQL(s)
	case "DROP_LOG_TABLE":
		return d.dropLogTableSQL(s)
	case "TRUNCATE_LOG_TABLE":
		return d.truncateLogTableSQL(s)
	case "CREATE_FIFO_TABLE":
		return d.createFIFOSQL(s)
	case "DROP_FIFO_TABLE":
		return d.dropFIFOSQL(s)
	case "ALTER_JSON_TABLE":
		eng, c, ok := d.jsonCollection(s.Name)
		if !ok {
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "JSON table %q does not exist", s.Name)
		}
		def, err := parseJSONPrototype(c.Prototype)
		if err != nil {
			return Result{}, err
		}
		op := s.JSONFieldOp
		if op == "" {
			op = "ADD"
		}
		dropField := ""
		switch op {
		case "ADD":
			f := s.JSONAddField
			if f == nil {
				return Result{}, fmt.Errorf("missing prototype field")
			}
			for _, old := range def.Fields {
				if old.Name == f.Name {
					return Result{}, wrapError(ErrorAlreadyExists, ErrAlreadyExists, "prototype field %q already exists", f.Name)
				}
			}
			def.Fields = append(def.Fields, *f)
		case "MODIFY":
			f := s.JSONAddField
			if f == nil {
				return Result{}, fmt.Errorf("missing prototype field")
			}
			idx := -1
			for i := range def.Fields {
				if def.Fields[i].Name == f.Name {
					idx = i
					break
				}
			}
			if idx < 0 {
				return Result{}, wrapError(ErrorNotFound, ErrNotFound, "prototype field %q does not exist", f.Name)
			}
			if len(def.Fields[idx].Children) > 0 || def.Fields[idx].ObjectArray {
				return Result{}, fmt.Errorf("nested prototype field %q must be dropped and re-added", f.Name)
			}
			def.Fields[idx] = *f
		case "DROP":
			dropField = s.JSONDropField
			idx := -1
			for i := range def.Fields {
				if def.Fields[i].Name == dropField {
					idx = i
					break
				}
			}
			if idx < 0 {
				return Result{}, wrapError(ErrorNotFound, ErrNotFound, "prototype field %q does not exist", dropField)
			}
			def.Fields = append(def.Fields[:idx], def.Fields[idx+1:]...)
		default:
			return Result{}, fmt.Errorf("unsupported ALTER JSON TABLE operation %q", op)
		}
		data, err := marshalJSONPrototype(def)
		if err != nil {
			return Result{}, err
		}
		return Result{}, eng.AlterPrototype(c.Name, string(data), dropField)
	case "CREATE_JSON_TABLE":
		if _, err := d.requireSchemaDefault(s.Name, "json"); err != nil {
			return Result{}, err
		}
		d.mu.RLock()
		_, nemoExists := d.tables[s.Name]
		d.mu.RUnlock()
		if nemoExists {
			return Result{}, wrapError(ErrorAlreadyExists, ErrAlreadyExists, "table %q already exists", s.Name)
		}
		jsonSpace := ""
		if s.Space != "" {
			if s.SpaceEngine != "" && s.SpaceEngine != "json" {
				return Result{}, fmt.Errorf("CREATE JSON TABLE ... IN %s SPACE is not valid", strings.ToUpper(s.SpaceEngine))
			}
			jsonSpace = s.Space
			if _, ok := d.Spaces().Get("json", jsonSpace); !ok {
				return Result{}, wrapError(ErrorNotFound, ErrNotFound, "space json.%s does not exist", jsonSpace)
			}
		}
		var eng *jsonEngine
		var err error
		if jsonSpace != "" {
			sp, _ := d.Spaces().Get("json", jsonSpace)
			eng, err = d.jsonSpaceEngine(masterSpaceFromRef(sp))
		} else {
			eng, err = d.JSONEngine()
		}
		if err != nil {
			return Result{}, err
		}
		if _, exists := eng.collections[s.Name]; exists {
			if s.IfNotExists {
				return Result{}, nil
			}
			return Result{}, wrapError(ErrorAlreadyExists, ErrAlreadyExists, "JSON table %q already exists", s.Name)
		}
		def := JSONTableDef{Key: s.JSONKey, AllowExtra: s.AllowExtra, Fields: s.JSONFields}
		if s.HasTableComment {
			def.Comment = s.TableComment
		}
		data, err := marshalJSONPrototype(&def)
		if err != nil {
			return Result{}, err
		}
		cols := make([]Column, 0, len(s.JSONFields))
		for _, f := range s.JSONFields {
			cols = append(cols, Column{Name: f.Name, Type: f.Type, Nullable: !f.Required})
		}
		schema, name, space := d.masterTableParts(s.Name, "json")
		if jsonSpace != "" {
			space = jsonSpace
		}
		if _, err := d.RegisterMasterTableState(schema, name, "json", space, string(data), "creating", cols); err != nil {
			return Result{}, err
		}
		if err := eng.CreateCollection(s.Name, data); err != nil {
			_ = d.RemoveMasterTable(schema, name)
			return Result{}, err
		}
		// The prototype PRIMARY KEY field gets a unique path index so lookups use
		// the B+ tree and duplicate keys are rejected.
		if s.JSONKey != "" {
			idxName := hiddenJSONKeyIndexName(s.Name, s.JSONKey)
			if err := eng.CreateIndex(s.Name, idxName, "$."+s.JSONKey, true); err != nil {
				_ = eng.DropCollection(s.Name)
				_ = d.RemoveMasterTable(schema, name)
				return Result{}, err
			}
		}
		return Result{}, d.SetMasterTableState(schema, name, "active")
	case "CREATE_ENUM":
		if len(s.EnumValues) == 0 {
			return Result{}, fmt.Errorf("ENUM %q must have at least one value", s.Name)
		}
		seen := map[string]bool{}
		keys := map[string]bool{}
		for _, v := range s.EnumValues {
			if seen[v] {
				return Result{}, fmt.Errorf("duplicate ENUM value %q", v)
			}
			key := strings.ToLower(v)
			if keys[key] {
				return Result{}, fmt.Errorf("duplicate ENUM value %q", v)
			}
			seen[v] = true
			keys[key] = true
		}
		d.mu.Lock()
		if _, exists := d.enums[s.Name]; exists {
			d.mu.Unlock()
			if s.IfNotExists {
				return Result{}, nil
			}
			return Result{}, wrapError(ErrorAlreadyExists, ErrAlreadyExists, "type %q already exists", s.Name)
		}
		comments := append([]string(nil), s.EnumComments...)
		for len(comments) < len(s.EnumValues) {
			comments = append(comments, "")
		}
		def := &EnumDef{
			Name:     s.Name,
			Values:   append([]string(nil), s.EnumValues...),
			Comments: comments,
			CaseMode: s.EnumCaseMode,
			Comment:  s.EnumComment,
		}
		def.NextCaseID = 1
		for i := 0; i < len(s.EnumValues); i++ {
			def.IDs = append(def.IDs, def.NextCaseID)
			def.NextCaseID++
		}
		d.enums[s.Name] = def
		d.mu.Unlock()
		if err := d.Flush(); err != nil {
			return Result{}, err
		}
		_, err := d.RegisterMasterType(s.Name, strings.Join(s.EnumValues, ","))
		return Result{}, err
	case "CREATE_SCHEMA":
		d.mu.Lock()
		_, exists := d.schemas[s.Name]
		d.mu.Unlock()
		if exists {
			if s.IfNotExists {
				return Result{}, nil
			}
			return Result{}, wrapError(ErrorAlreadyExists, ErrAlreadyExists, "schema %q already exists", s.Name)
		}
		if err := d.CreateSchema(s.Name, s.SchemaEngine, s.SchemaSpace); err != nil {
			return Result{}, err
		}
		d.mu.Lock()
		next := uint32(1)
		for _, id := range d.schemas {
			if id >= next {
				next = id + 1
			}
		}
		d.schemas[s.Name] = next
		d.mu.Unlock()
		return Result{}, nil
	case "ALTER_SCHEMA_ATTACH":
		if s.SchemaSpace == "" {
			return Result{}, fmt.Errorf("ALTER SCHEMA ATTACH requires a space")
		}
		return Result{}, d.AttachSchemaSpace(s.Name, s.SchemaEngine, s.SchemaSpace)
	case "ALTER_SCHEMA_DETACH":
		return Result{}, d.DetachSchemaSpace(s.Name, s.SchemaEngine)
	case "DROP_SCHEMA":
		d.mu.Lock()
		if _, exists := d.schemas[s.Name]; !exists {
			d.mu.Unlock()
			if s.IfExists {
				return Result{}, nil
			}
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "schema %q does not exist", s.Name)
		}
		if s.Name == "main" {
			d.mu.Unlock()
			return Result{}, fmt.Errorf("cannot drop schema %q", s.Name)
		}
		prefix := s.Name + "."
		for name := range d.tables {
			if strings.HasPrefix(name, prefix) {
				d.mu.Unlock()
				return Result{}, fmt.Errorf("schema %q is not empty", s.Name)
			}
		}
		delete(d.schemas, s.Name)
		d.mu.Unlock()
		return Result{}, d.DropSchema(s.Name)
	case "CREATE_TABLE":
		d.mu.Lock()
		ns := d.nemo
		spaceName := ""
		if s.Space != "" {
			if s.SpaceEngine != "" && s.SpaceEngine != "nemo" {
				d.mu.Unlock()
				return Result{}, fmt.Errorf("CREATE %s TABLE ... IN SPACE is not implemented", strings.ToUpper(s.SpaceEngine))
			}
			sp, ok := d.Spaces().Get("nemo", s.Space)
			if !ok {
				d.mu.Unlock()
				return Result{}, wrapError(ErrorNotFound, ErrNotFound, "space nemo.%s does not exist", s.Space)
			}
			if sp.State != "active" && sp.State != "empty" {
				d.mu.Unlock()
				return Result{}, fmt.Errorf("space nemo.%s is not active", s.Space)
			}
			opened, err := d.Spaces().OpenNemoSpace(s.Space)
			if err != nil {
				d.mu.Unlock()
				return Result{}, err
			}
			ns = opened
			spaceName = s.Space
		}
		if _, ok := d.tables[s.Name]; ok {
			d.mu.Unlock()
			if s.IfNotExists {
				return Result{}, nil
			}
			return Result{}, wrapError(ErrorAlreadyExists, ErrAlreadyExists, "table %q already exists", s.Name)
		}
		if err := ensureSchemaForTableLocked(d, s.Name); err != nil {
			d.mu.Unlock()
			return Result{}, err
		}
		if err := ensureTableBareNameLocked(d, s.Name, ""); err != nil {
			d.mu.Unlock()
			return Result{}, err
		}
		t := &Table{Name: s.Name, Comment: s.TableComment, UniqueGroups: s.TableUniques, PrimaryKey: s.TablePrimaryKey, pf: ns.pf, SpaceID: ns.id}
		for i, c := range s.Columns {
			if err := tableColumnError(c); err != nil {
				d.mu.Unlock()
				return Result{}, err
			}
			if c.Type == TypeEnum {
				if c.EnumName == "" {
					d.mu.Unlock()
					return Result{}, fmt.Errorf("ENUM columns require a named enum type")
				}
				if d.enums[c.EnumName] == nil {
					d.mu.Unlock()
					return Result{}, fmt.Errorf("unknown enum type %q", c.EnumName)
				}
			}
			if c.Type == TypeArray && c.ElemType == TypeEnum && d.enums[c.EnumName] == nil {
				d.mu.Unlock()
				return Result{}, fmt.Errorf("unknown enum type %q", c.EnumName)
			}
			if c.CaseMode != "" && c.Type != TypeChar && c.Type != TypeVarChar && c.Type != TypeText {
				d.mu.Unlock()
				return Result{}, fmt.Errorf("%s requires CHAR, VARCHAR or TEXT", strings.ToUpper(c.CaseMode))
			}
			c.Table = s.Name
			if c.AutoIncrement || c.PrimaryKey {
				c.PrimaryKey = true
				c.Nullable = false
			}
			if c.AutoIncrement {
				t.AutoColIdx = uint64(i)
				if c.SequenceName == "" {
					c.SequenceName = s.Name + "_" + c.Name + "_seq"
				} else {
					c.SequenceName = strings.TrimPrefix(strings.ToLower(c.SequenceName), "main.")
				}
				t.AutoSeqName = c.SequenceName
				if _, ok := d.sequences[c.SequenceName]; !ok {
					d.sequences[c.SequenceName] = &Sequence{Name: c.SequenceName,
						StartWith: 1, CurrentVal: 1, IncrementBy: 1,
						MinVal: 1, MaxVal: math.MaxInt64}
				}
			}
			t.Cols = append(t.Cols, c)
			if err := d.setConstraint(s.Name, c); err != nil {
				d.mu.Unlock()
				return Result{}, err
			}
		}
		for _, name := range append(append([]string(nil), t.PrimaryKey...), flattenGroups(t.UniqueGroups)...) {
			found := false
			for _, c := range t.Cols {
				if strings.EqualFold(c.Name, name) {
					found = true
					break
				}
			}
			if !found {
				d.mu.Unlock()
				return Result{}, fmt.Errorf("constraint references unknown column %q", name)
			}
		}
		for _, name := range t.PrimaryKey {
			for i := range t.Cols {
				if strings.EqualFold(t.Cols[i].Name, name) {
					t.Cols[i].Nullable = false
				}
			}
		}
		schema, name, space := d.masterTableParts(s.Name, "nemo")
		if spaceName != "" {
			space = spaceName
		}
		if _, ok := d.Spaces().Get("nemo", space); !ok {
			d.mu.Unlock()
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "schema default space nemo.%s does not exist", space)
		}
		// The schema default may point at a custom space; bind the table to that
		// space's file before the first persist, not just when IN SPACE is used.
		target, err := d.Spaces().OpenNemoSpace(space)
		if err != nil {
			d.mu.Unlock()
			return Result{}, err
		}
		t.pf = target.pf
		t.SpaceID = target.id
		objectID, err := d.RegisterMasterTableState(schema, name, "nemo", space, s.TableComment, "creating", s.Columns)
		if err != nil {
			d.mu.Unlock()
			return Result{}, err
		}
		t.ObjectID = objectID
		d.tables[s.Name] = t
		d.bindTableLoader(t)
		for _, c := range t.Cols {
			if c.Unique && !c.PrimaryKey {
				name := hiddenUniqueIndexName(s.Name, c.Name)
				d.indexes[name] = &IndexMeta{Name: name, Table: s.Name, Column: c.Name, Unique: true}
			}
		}
		// Every PRIMARY KEY (single or composite) gets a hidden B+ tree so
		// equality lookups use the index instead of scanning the table.
		if pkCols := primaryKeyColumns(t); len(pkCols) > 0 {
			name := hiddenUniqueIndexName(s.Name, strings.Join(pkCols, "_"))
			if d.indexes[name] == nil {
				idx := &IndexMeta{Name: name, Table: s.Name, Unique: true, Columns: pkCols}
				if len(pkCols) == 1 {
					idx.Column = pkCols[0]
				}
				d.indexes[name] = idx
			}
		}
		d.mu.Unlock()
		if err := d.Flush(); err != nil {
			return Result{}, err
		}
		if err := d.SetMasterTableState(schema, name, "active"); err != nil {
			return Result{}, err
		}
		return Result{}, d.setSpaceStateByTables("nemo", space)
	case "DROP_TABLE":
		if _, ok := d.kvDefByName(s.Name); ok {
			return d.dropKVTableSQL(s)
		}
		if !d.hasNemoTable(s.Name) {
			if eng, c, ok := d.jsonCollection(s.Name); ok {
				if err := eng.DropCollection(c.Name); err != nil {
					return Result{}, err
				}
				schema, name, _ := d.masterTableParts(s.Name, "json")
				_ = d.RemoveMasterTable(schema, name)
				return Result{}, nil
			}
		}
		d.mu.Lock()
		old, ok := d.tables[s.Name]
		if ok {
			d.pagesOf(old).releaseTableChain(old.RootPage)
			delete(d.tables, s.Name)
			d.dropTableConstraints(s.Name)
			for name, idx := range d.indexes {
				if idx.Table == s.Name {
					delete(d.indexes, name)
				}
			}
		}
		d.mu.Unlock()
		if !ok && !s.IfExists {
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "table %q does not exist", s.Name)
		}
		if ok {
			schema, name, space := d.masterTableParts(s.Name, "nemo")
			_ = d.RemoveMasterTable(schema, name)
			_ = d.setSpaceStateByTables("nemo", space)
		}
		return Result{}, d.Flush()
	case "TRUNCATE_TABLE":
		if _, ok := d.kvDefByName(s.Name); ok {
			return d.truncateKVTableSQL(s)
		}
		d.mu.Lock()
		if n := d.active.count(); n > 0 {
			d.mu.Unlock()
			return Result{}, fmt.Errorf("TRUNCATE blocked by %d active transaction(s)", n)
		}
		t := d.tables[s.Name]
		if t == nil {
			d.mu.Unlock()
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "table %q does not exist", s.Name)
		}
		if t.External {
			d.mu.Unlock()
			return Result{}, wrapError(ErrorReadOnly, ErrReadOnly, "external SQLite table %q is written outside the engine", s.Name)
		}
		t.mu.Lock()
		n := len(t.Rows)
		// The old page chain is about to be replaced; return it to the free
		// set so TRUNCATE does not leak pages on every invocation.
		d.pagesOf(t).releaseTableChain(t.RootPage)
		t.Rows = nil
		t.Flags = nil
		t.RowIDs = nil
		t.RecordIDs = nil
		t.dirty = nil
		t.indexCache = nil
		t.rowPos = nil
		t.rowPosValid = false
		t.RootPage = 0
		t.versionStore().reset()
		t.mu.Unlock()
		d.mu.Unlock()
		return Result{RowsAffected: int64(n)}, d.Flush()
	case "ALTER_TABLE":
		t, err := d.table(s.Name)
		if err != nil {
			return Result{}, err
		}
		if s.HasTableComment {
			d.mu.Lock()
			if t.External {
				d.mu.Unlock()
				return Result{}, wrapError(ErrorReadOnly, ErrReadOnly, "external SQLite table %q is read-only", s.Name)
			}
			t.mu.Lock()
			t.Comment = s.TableComment
			t.mu.Unlock()
			d.mu.Unlock()
			return Result{}, d.Flush()
		}
		for _, a := range s.Actions {
			if a.Op == "ADD" || a.Op == "ALTER_COL" {
				if err := tableColumnError(a.Column); err != nil {
					return Result{}, err
				}
				if a.Column.Type == TypeEnum {
					if a.Column.EnumName == "" || d.enums[a.Column.EnumName] == nil {
						return Result{}, fmt.Errorf("unknown enum type %q", a.Column.EnumName)
					}
				}
				if a.Column.Type == TypeArray && a.Column.ElemType == TypeEnum && d.enums[a.Column.EnumName] == nil {
					return Result{}, fmt.Errorf("unknown enum type %q", a.Column.EnumName)
				}
			}
		}
		// Constraint metadata lives on DB, so update it before taking t.mu
		// (the established lock order is d.mu -> t.mu).
		for _, a := range s.Actions {
			switch a.Op {
			case "ADD":
				d.mu.Lock()
				err := d.setConstraint(s.Name, a.Column)
				d.mu.Unlock()
				if err != nil {
					return Result{}, err
				}
			case "DROP":
				d.mu.Lock()
				d.dropColumnConstraint(s.Name, a.Col)
				d.mu.Unlock()
			}
		}
		// ALTER rewrites every row's shape. Load the sparse shared table into
		// its Rows slice first, then re-sparsify after the DDL flush.
		if err := d.materializeAll(t); err != nil {
			return Result{}, err
		}
		t.mu.Lock()
		var renameErr error
		for _, a := range s.Actions {
			switch a.Op {
			case "ADD":
				found := false
				for _, c := range t.Cols {
					if c.Name == a.Column.Name {
						found = true
					}
				}
				if !found {
					a.Column.Table = s.Name
					t.Cols = append(t.Cols, a.Column)
					for i := range t.Rows {
						v := NullValue()
						if a.Column.HasDefault {
							v = a.Column.Default
						} else if !a.Column.Nullable {
							v = zeroForType(a.Column.Type)
						}
						t.Rows[i] = append(t.Rows[i], v)
					}
				}
			case "DROP":
				idx := -1
				for i, c := range t.Cols {
					if c.Name == a.Col {
						idx = i
					}
				}
				if idx >= 0 {
					t.Cols = append(t.Cols[:idx], t.Cols[idx+1:]...)
					for i, row := range t.Rows {
						t.Rows[i] = append(row[:idx], row[idx+1:]...)
					}
				}
			case "RENAME_COL":
				for i := range t.Cols {
					if t.Cols[i].Name == a.Col {
						t.Cols[i].Name = a.NewName
					}
				}
			case "ALTER_COL":
				idx := -1
				for i, c := range t.Cols {
					if c.Name == a.Col {
						idx = i
						break
					}
				}
				if idx < 0 {
					renameErr = fmt.Errorf("column %q does not exist in table %q", a.Col, s.Name)
					continue
				}
				oldType := t.Cols[idx].Type
				t.Cols[idx].Type = a.Column.Type
				t.Cols[idx].Length = a.Column.Length
				t.Cols[idx].ElemType = a.Column.ElemType
				if a.Column.EnumName != "" {
					t.Cols[idx].EnumName = a.Column.EnumName
				}
				if a.SetNullable {
					t.Cols[idx].Nullable = a.Column.Nullable
				}
				for i := range t.Rows {
					if idx >= len(t.Rows[i]) {
						continue
					}
					converted, err := d.castValueInLocation(t.Rows[i][idx], a.Column.Type)
					if err != nil && !t.Rows[i][idx].IsNull() {
						renameErr = fmt.Errorf("ALTER COLUMN %s: cannot convert row %d: %w", a.Col, i+1, err)
						continue
					}
					t.Rows[i][idx] = converted
				}
				if renameErr == nil && oldType != a.Column.Type {
					// t.mu is already held; invalidateIndexCache would relock it.
					t.indexCache = nil
				}
			case "RENAME_TABLE":
				d.mu.Lock()
				if err := ensureSchemaForTableLocked(d, a.NewName); err != nil {
					d.mu.Unlock()
					renameErr = err
					continue
				}
				if err := ensureTableBareNameLocked(d, a.NewName, s.Name); err != nil {
					d.mu.Unlock()
					renameErr = err
					continue
				}
				t.Name = a.NewName
				delete(d.tables, s.Name)
				d.tables[a.NewName] = t
				d.mu.Unlock()
			}
		}
		t.mu.Unlock()
		if renameErr != nil {
			return Result{}, renameErr
		}
		flushErr := d.Flush()
		// Return the table to handle-only residency after the DDL rewrite.
		t.mu.Lock()
		t.Rows = make([]Row, len(t.Flags))
		t.mu.Unlock()
		return Result{}, flushErr
	case "CREATE_SEQUENCE":
		d.mu.Lock()
		_, exists := d.sequences[s.Seq.Name]
		if !exists || !s.IfNotExists {
			d.sequences[s.Seq.Name] = s.Seq
		}
		d.mu.Unlock()
		if err := d.Flush(); err != nil {
			return Result{}, err
		}
		_, err := d.RegisterMasterSequence(s.Seq)
		return Result{}, err
	case "DROP_SEQUENCE":
		d.mu.Lock()
		_, ok := d.sequences[s.Name]
		delete(d.sequences, s.Name)
		d.mu.Unlock()
		if !ok && !s.IfExists {
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "sequence %q does not exist", s.Name)
		}
		if ok {
			_ = d.RemoveMasterSequence(s.Name)
		}
		return Result{}, d.Flush()
	case "CREATE_INDEX":
		if eng, c, ok := d.jsonCollection(s.Extra); ok {
			if len(s.IndexCols) > 1 {
				return Result{}, fmt.Errorf("JSON path indexes are single-column")
			}
			return Result{}, eng.CreateIndex(c.Name, s.Name, s.NewName, s.Unique)
		}
		d.mu.Lock()
		_, exists := d.indexes[s.Name]
		if exists {
			d.mu.Unlock()
			if s.IfNotExists {
				return Result{}, nil
			}
			return Result{}, wrapError(ErrorAlreadyExists, ErrAlreadyExists, "index %q already exists", s.Name)
		}
		t, ok := d.tables[s.Extra]
		if !ok {
			d.mu.Unlock()
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "table %q does not exist", s.Extra)
		}
		if t.External {
			d.mu.Unlock()
			return Result{}, wrapError(ErrorReadOnly, ErrReadOnly, "external SQLite table %q is read-only", s.Extra)
		}
		cols := s.IndexCols
		if len(cols) == 0 {
			cols = []string{s.NewName}
		}
		for _, col := range cols {
			if err := validateIndexColumn(t, col, false); err != nil {
				d.mu.Unlock()
				return Result{}, err
			}
		}
		if s.Unique {
			if len(cols) == 1 {
				if err := validateIndexColumn(t, cols[0], true); err != nil {
					d.mu.Unlock()
					return Result{}, err
				}
			} else if err := validateCompositeUnique(t, cols); err != nil {
				d.mu.Unlock()
				return Result{}, err
			}
		}
		meta := &IndexMeta{Name: s.Name, Table: s.Extra, Unique: s.Unique}
		if len(cols) == 1 {
			meta.Column = cols[0]
		} else {
			meta.Columns = append([]string(nil), cols...)
		}
		d.indexes[s.Name] = meta
		invalidateIndexCache(t)
		d.mu.Unlock()
		return Result{}, d.Flush()
	case "DROP_INDEX":
		if _, ok := d.indexes[s.Name]; !ok {
			if eng := d.jsonEngineIfExists(); eng != nil {
				if err := eng.DropIndexByName(s.Name); err == nil {
					return Result{}, nil
				}
			}
		}
		d.mu.Lock()
		idx := d.indexes[s.Name]
		_, ok := d.indexes[s.Name]
		delete(d.indexes, s.Name)
		d.mu.Unlock()
		if !ok && !s.IfExists {
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "index %q does not exist", s.Name)
		}
		if ok && idx != nil && idx.Table != "" {
			schema, name, _ := d.masterTableParts(idx.Table, "nemo")
			_ = d.BumpMasterTableVersion(schema, name)
		}
		return Result{}, d.Flush()
	case "DROP_TYPE":
		return d.dropTypeSQL(s)
	case "ALTER_ENUM":
		return d.alterEnumSQL(s)
	case "CREATE_VIEW":
		d.mu.Lock()
		d.views[strings.ToLower(s.Name)] = s.ViewSQL
		d.mu.Unlock()
		return Result{}, d.Flush()
	case "DROP_VIEW":
		d.mu.Lock()
		_, ok := d.views[s.Name]
		delete(d.views, s.Name)
		d.mu.Unlock()
		if !ok && !s.IfExists {
			return Result{}, wrapError(ErrorNotFound, ErrNotFound, "view %q does not exist", s.Name)
		}
		return Result{}, d.Flush()
	default:
		return Result{}, fmt.Errorf("unsupported DDL %q", s.Kind)
	}
}

func zeroForType(t Type) Value {
	if t.IsVariableLength() {
		return StringOf(t, "")
	}
	v, _ := TypedNull(t).CastTo(t)
	return v
}

// ---- INSERT / UPDATE / DELETE ----------------------------------------------

func (d *DB) insertX(s *xinsert, args []any, tx *Tx) (Result, error) {
	if _, ok := d.kvDefByName(s.Table); ok {
		return d.kvInsertX(s, args, tx)
	}
	if err := d.rejectExternalDML(s.Table); err != nil {
		return Result{}, err
	}
	if le, lt, ok := d.logTableForRead(s.Table); ok {
		if tx != nil && !tx.implicit {
			return Result{}, wrapError(ErrorInvalid, ErrInvalid, "LOG tables do not support explicit transactions")
		}
		if s.Select != nil {
			return Result{}, wrapError(ErrorInvalid, ErrInvalid, "INSERT INTO LOG cannot read from another table/engine")
		}
		return d.logInsertSQL(le, lt.Name, s, args)
	}
	if f, q, ok, err := d.fifoQueueForRead(s.Table); err != nil {
		return Result{}, err
	} else if ok {
		if tx != nil && !tx.implicit {
			return Result{}, wrapError(ErrorInvalid, ErrInvalid, "FIFO tables do not support explicit transactions")
		}
		if s.Select != nil {
			return Result{}, wrapError(ErrorInvalid, ErrInvalid, "INSERT INTO FIFO cannot read from another table/engine")
		}
		return d.fifoInsertSQL(f, q, s, args)
	}
	if s.Select != nil {
		if fifo, _ := d.fifoRelationCounts(s.Select); fifo > 0 {
			return Result{}, wrapError(ErrorInvalid, ErrInvalid, "cannot INSERT from FIFO into another engine")
		}
	}
	if eng, c, ok := d.jsonCollection(s.Table); ok {
		if tx != nil {
			return Result{}, wrapError(ErrorInvalid, ErrInvalid, "JSON collections do not support explicit transactions")
		}
		return d.jsonInsertSQL(eng, c, s, args)
	}
	var t *Table
	var err error
	if tx == nil && d.canSparseInsert(s) {
		shared, terr := d.table(s.Table)
		if terr != nil {
			return Result{}, terr
		}
		id := d.allocTxID()
		ts := loadCommitTS(d)
		d.active.add(id, ts)
		tx = newTx(d, id, true, ts)
		t = d.sparseInsertView(tx, shared)
	} else {
		t, err = d.writableTable(s.Table, &tx)
		if err != nil {
			return Result{}, err
		}
	}
	rows, err := d.valuesForInsert(s, args, tx)
	if err != nil {
		return Result{}, err
	}
	env := &evalEnv{db: d, args: args, tx: tx}

	// Phase 1: build every candidate row and resolve sequences before taking
	// any table lock. This avoids the t.mu -> d.mu inversion in AUTOINCREMENT
	// inserts and guarantees no sequence ids are consumed on later validation
	// failures more than the autocommit contract requires.
	candidates := make([]Row, 0, len(rows))
	t.mu.RLock()
	cols := append([]Column(nil), t.Cols...)
	autoColIdx := t.AutoColIdx
	autoSeqName := t.AutoSeqName
	t.mu.RUnlock()
	d.mu.RLock()
	uniqueCols := map[int]bool{}
	for _, idx := range d.indexes {
		if idx.Table == s.Table && idx.Unique {
			for j, c := range cols {
				if strings.EqualFold(c.Name, idx.Column) {
					uniqueCols[j] = true
				}
			}
		}
	}
	d.mu.RUnlock()
	prepared, err := d.prepareConstraints(s.Table)
	if err != nil {
		return d.insertAbort(tx, err)
	}

	for _, values := range rows {
		row := make(Row, len(cols))
		for i := range row {
			row[i] = TypedNull(cols[i].Type)
		}
		for i, col := range s.Cols {
			idx := -1
			for j, c := range cols {
				if c.Name == col {
					idx = j
				}
			}
			if idx < 0 {
				return d.insertAbort(tx, fmt.Errorf("unknown column %q", col))
			}
			if i >= len(values) {
				return d.insertAbort(tx, fmt.Errorf("missing value for column %q", col))
			}
			v, err := evalX(values[i], &rowCtx{}, env)
			if err != nil {
				return d.insertAbort(tx, err)
			}
			row[idx], err = d.castValueInLocation(v, cols[idx].Type)
			if err != nil {
				return d.insertAbort(tx, err)
			}
		}
		if len(s.Cols) == 0 {
			for i := range values {
				v, err := evalX(values[i], &rowCtx{}, env)
				if err != nil {
					return d.insertAbort(tx, err)
				}
				if i >= len(row) {
					return d.insertAbort(tx, fmt.Errorf("too many values"))
				}
				row[i], err = d.castValueInLocation(v, cols[i].Type)
				if err != nil {
					return d.insertAbort(tx, err)
				}
			}
		}
		for i, c := range cols {
			if !row[i].IsNull() {
				continue
			}
			if c.AutoIncrement {
				v, err := d.nextVal(c.SequenceName)
				if err != nil {
					return d.insertAbort(tx, err)
				}
				row[i], _ = d.castValueInLocation(v, c.Type)
			} else if c.HasDefault {
				row[i], _ = d.castValueInLocation(c.Default, c.Type)
			} else if c.PrimaryKey {
				row[i], _ = zeroForType(c.Type).CastTo(c.Type)
			}
		}
		if autoSeqName != "" {
			for i, c := range cols {
				if c.AutoIncrement && i < len(row) && !row[i].IsNull() {
					d.advanceSeqAtLeast(autoSeqName, row[i].I)
				}
			}
		}
		if err := d.normalizeEnums(cols, row); err != nil {
			return d.insertAbort(tx, err)
		}
		if err := d.normalizeArrayColumns(s.Table, cols, row); err != nil {
			return d.insertAbort(tx, err)
		}
		normalizeCases(cols, row)
		if err := checkNotNull(s.Table, cols, row); err != nil {
			return d.insertAbort(tx, err)
		}
		if err := d.checkLengths(s.Table, cols, row); err != nil {
			return d.insertAbort(tx, err)
		}
		if err := checkRowContainers(s.Table, cols, row); err != nil {
			return d.insertAbort(tx, err)
		}
		if err := prepared.validate(s.Table, cols, row); err != nil {
			return d.insertAbort(tx, err)
		}
		candidates = append(candidates, row)
	}

	// Phase 2: validate all rows against a single view of the table, then
	// append them together. A conflict in row N can no longer leave row 1..N-1
	// behind.
	// Each unique constraint is a separate group. Combining PRIMARY KEY and
	// UNIQUE columns into one composite key would miss conflicts where only
	// one of them matches.
	constraintGroups := [][]int{}
	if len(s.ConflictCols) > 0 {
		group := make([]int, 0, len(s.ConflictCols))
		for _, name := range s.ConflictCols {
			for j, c := range cols {
				if strings.EqualFold(c.Name, name) {
					group = append(group, j)
					break
				}
			}
		}
		if len(group) == len(s.ConflictCols) {
			constraintGroups = append(constraintGroups, group)
		}
	}
	if len(constraintGroups) == 0 {
		for i, c := range cols {
			if c.PrimaryKey {
				constraintGroups = append(constraintGroups, []int{i})
			}
		}
		for i := range uniqueCols {
			constraintGroups = append(constraintGroups, []int{i})
		}
		for _, names := range d.compositeUniqueGroups(s.Table) {
			group := make([]int, 0, len(names))
			for _, name := range names {
				for j, c := range cols {
					if strings.EqualFold(c.Name, name) {
						group = append(group, j)
						break
					}
				}
			}
			if len(group) == len(names) {
				constraintGroups = append(constraintGroups, group)
			}
		}
	}
	candidateSeen := make([]map[string]int, len(constraintGroups))
	for i := range candidateSeen {
		candidateSeen[i] = map[string]int{}
	}
	treeChecked := false
	sharedChecked := false
	// Only implicit transactions may trust the shared caches: an explicit
	// transaction's earlier uncommitted rows are not in them yet.
	if s.Conflict == "" && len(constraintGroups) > 0 && tx != nil && tx.implicit {
		var treeErr error
		if treeChecked, treeErr = d.checkInsertUniqueTree(s.Table, candidates, cols, constraintGroups, candidateSeen); treeErr != nil {
			return d.insertAbort(tx, treeErr)
		}
		if !treeChecked {
			if shared := d.sharedTable(s.Table); shared != nil {
				shared.mu.Lock()
				sharedKeys := d.ensureUniqueKeys(shared, constraintGroups)
				shared.mu.Unlock()
				shared.mu.RLock()
				var conflictErr error
				for rowNum, row := range candidates {
					for gi, group := range constraintGroups {
						key, ok := compositeKey(row, group)
						if !ok {
							continue
						}
						if prev, exists := candidateSeen[gi][key]; exists {
							conflictErr = wrapError(ErrorConstraint, ErrConstraint, "UNIQUE constraint failed on rows %d and %d", prev+1, rowNum+1)
							break
						}
						candidateSeen[gi][key] = rowNum
						if _, hit := sharedKeys[uniqueGroupSignature(group)][key]; hit {
							names := make([]string, len(group))
							for i, ci := range group {
								names[i] = cols[ci].Name
							}
							conflictErr = wrapError(ErrorConstraint, ErrConstraint, "UNIQUE constraint failed: %s(%s)", s.Table, strings.Join(names, ", "))
							break
						}
					}
					if conflictErr != nil {
						break
					}
				}
				shared.mu.RUnlock()
				if conflictErr != nil {
					return d.insertAbort(tx, conflictErr)
				}
				sharedChecked = true
			}
		}
	}
	t.mu.Lock()
	var uniqueKeys map[string]map[string]struct{}
	if !treeChecked && !sharedChecked {
		uniqueKeys = d.ensureUniqueKeys(t, constraintGroups)
	}
	updates := make(map[int]Row)
	indices := make([]int, 0, len(candidates))
	skipped := make(map[int]bool)
	if !treeChecked && !sharedChecked {
		for rowNum, row := range candidates {
			if len(constraintGroups) > 0 {
				found := -1
				conflictCol := 0
				for _, group := range constraintGroups {
					set := uniqueKeys[uniqueGroupSignature(group)]
					if set == nil {
						continue
					}
					key, ok := compositeKey(row, group)
					if !ok {
						continue
					}
					if _, hit := set[key]; !hit {
						continue
					}
					// 只有命中才回扫定位既有行：冲突是少数路径，O(N) 只在冲突时付。
					for k := range t.Flags {
						if !isRowVisible(t.Flags, k) {
							continue
						}
						existing, err := t.rowAt(k)
						if err != nil {
							t.mu.Unlock()
							return d.insertAbort(tx, err)
						}
						match := true
						for _, ci := range group {
							if ci >= len(existing) || existing[ci].IsNull() || row[ci].IsNull() || !equalValues(existing[ci], row[ci]) {
								match = false
								break
							}
						}
						if match {
							found = k
							conflictCol = group[0]
							break
						}
					}
					if found >= 0 {
						break
					}
				}
				if found >= 0 {
					if s.Conflict == "NOTHING" {
						skipped[rowNum] = true
						continue
					}
					if s.Conflict == "UPDATE" {
						skipped[rowNum] = true
						foundRow, err := t.rowAt(found)
						if err != nil {
							t.mu.Unlock()
							return d.insertAbort(tx, err)
						}
						values := append(append([]Value(nil), foundRow...), row...)
						names := append(append([]string(nil), columnNames(cols)...), columnNames(cols)...)
						c := &rowCtx{
							values: values,
							names:  names,
							scopes: map[string]int{s.Table: 0, "excluded": len(cols)},
						}
						merged := cloneRow(foundRow)
						for _, set := range s.ConflictSets {
							idx := -1
							for j, col := range cols {
								if strings.EqualFold(col.Name, set.Col) {
									idx = j
									break
								}
							}
							if idx < 0 {
								t.mu.Unlock()
								return d.insertAbort(tx, fmt.Errorf("unknown column %q", set.Col))
							}
							v, err := evalX(set.E, c, env)
							if err != nil {
								t.mu.Unlock()
								return d.insertAbort(tx, err)
							}
							merged[idx], _ = d.castValueInLocation(v, cols[idx].Type)
						}
						if err := checkNotNull(s.Table, cols, merged); err != nil {
							t.mu.Unlock()
							return d.insertAbort(tx, err)
						}
						if err := prepared.validate(s.Table, cols, merged); err != nil {
							t.mu.Unlock()
							return d.insertAbort(tx, err)
						}
						updates[found] = merged
						t.markDirty(t.RowIDs[found])
						indices = append(indices, found)
						continue
					}
					t.mu.Unlock()
					return d.insertAbort(tx, wrapError(ErrorConstraint, ErrConstraint, "UNIQUE constraint failed: %s.%s", s.Table, cols[conflictCol].Name))
				}
			}
			for gi, group := range constraintGroups {
				key, ok := compositeKey(row, group)
				if !ok {
					continue
				}
				if prev, exists := candidateSeen[gi][key]; exists {
					t.mu.Unlock()
					return d.insertAbort(tx, wrapError(ErrorConstraint, ErrConstraint, "UNIQUE constraint failed on rows %d and %d", prev+1, rowNum+1))
				}
				candidateSeen[gi][key] = rowNum
			}
		}
	}

	// Commit phase: nothing above can fail, so all rows land atomically.
	var lastID int64
	if int(autoColIdx) < len(cols) {
		for _, row := range candidates {
			if int(autoColIdx) < len(row) && !row[autoColIdx].IsNull() {
				lastID = row[autoColIdx].I
			}
		}
	}
	for idx, row := range updates {
		t.Rows[idx] = row
	}
	for rowNum, row := range candidates {
		if skipped[rowNum] {
			continue
		}
		t.Rows = append(t.Rows, cloneRow(row))
		t.Flags = append(t.Flags, flagCommitted)
		// The view's mvcc pointer is the shared per-table allocator; row ids
		// stay unique even when several transactions insert concurrently.
		id := t.versionStore().allocID()
		t.RowIDs = append(t.RowIDs, id)
		t.markDirty(id)
		pos := len(t.Rows) - 1
		indices = append(indices, pos)
		// ON CONFLICT DO UPDATE 改写了既有行，缓存只能整表失效；
		// 纯插入走增量扩展，批量导入因此保持 O(N)。
		if len(updates) == 0 {
			d.addInsertedCaches(t, pos, row, constraintGroups, uniqueKeys)
		}
	}
	t.mu.Unlock()
	if len(updates) > 0 {
		invalidateIndexCache(t)
	}

	if tx.implicit {
		if err := tx.commitImplicit(); err != nil {
			return Result{}, err
		}
	}
	return Result{RowsAffected: int64(len(indices)), LastInsertID: lastID, RowIndices: indices}, nil
}

// checkNotNull enforces column-level NOT NULL on a complete candidate row.
// PRIMARY KEY and AUTOINCREMENT columns carry Nullable=false as well.
func normalizeCases(cols []Column, row Row) {
	for i, c := range cols {
		if i >= len(row) || row[i].IsNull() {
			continue
		}
		switch c.CaseMode {
		case "upper":
			row[i] = StringOf(c.Type, strings.ToUpper(row[i].S))
		case "lower":
			row[i] = StringOf(c.Type, strings.ToLower(row[i].S))
		}
	}
}

func isNumericArrayKind(t Type) bool {
	switch t {
	case TypeSmallInt, TypeInteger, TypeBigInt, TypeReal, TypeDouble, TypeNumeric:
		return true
	}
	return false
}

// inferArrayValue builds an ARRAY value from literal/expression elements,
// promoting integer kinds to BIGINT and mixed numeric kinds to DOUBLE. Types
// that cannot be unified are rejected instead of silently becoming strings.
func inferArrayValue(items []Value) (Value, error) {
	if len(items) == 0 {
		return Value{Kind: TypeArray, Extra: []Value{}}, nil
	}
	kind := TypeInvalid
	for i, v := range items {
		if v.IsNull() {
			continue
		}
		if v.Kind == TypeArray {
			return NullValue(), fmt.Errorf("ARRAY element %d: nested ARRAY is not supported", i+1)
		}
		k := v.Kind
		if k == TypeSmallInt || k == TypeInteger || k == TypeBigInt {
			k = TypeBigInt
		}
		if kind == TypeInvalid {
			kind = k
			continue
		}
		if kind == k {
			continue
		}
		if isNumericArrayKind(kind) && isNumericArrayKind(k) {
			kind = TypeDouble
			continue
		}
		return NullValue(), fmt.Errorf("cannot infer ARRAY element type: %s vs %s", kind, k)
	}
	if kind == TypeInvalid {
		kind = TypeText
	}
	out := make([]Value, len(items))
	for i, v := range items {
		if v.IsNull() {
			out[i] = TypedNull(kind)
			continue
		}
		cv, err := v.CastTo(kind)
		if err != nil {
			return NullValue(), fmt.Errorf("ARRAY element %d: %v", i+1, err)
		}
		out[i] = cv
	}
	return Value{Kind: TypeArray, Extra: out}, nil
}

// enumElementValue resolves one enum label to a TypeEnum value.
func (d *DB) enumElementValue(enumName, label string) (Value, error) {
	def := d.enums[enumName]
	if def == nil {
		return NullValue(), fmt.Errorf("unknown enum type %q", enumName)
	}
	if id, canonical, ok := def.Lookup(label); ok {
		return Value{Kind: TypeEnum, Extra: EnumValue{ID: id, Label: canonical}}, nil
	}
	return NullValue(), wrapError(ErrorConstraint, ErrConstraint, "invalid %s value %q", enumName, label)
}

// normalizeArrayColumns casts every ARRAY element to the declared subtype and
// enforces the declared per-column length (capped by maxArrayElements).
func (d *DB) normalizeArrayColumns(table string, cols []Column, row Row) error {
	for i, c := range cols {
		if c.Type != TypeArray || i >= len(row) || row[i].IsNull() {
			continue
		}
		if row[i].Kind != TypeArray {
			return wrapError(ErrorConstraint, ErrConstraint, "%s.%s expects an ARRAY value", table, c.Name)
		}
		arr := arrayValues(row[i])
		limit := c.Length
		if limit < 1 || limit > maxArrayElements {
			limit = maxArrayElements
		}
		if len(arr) > limit {
			return wrapError(ErrorConstraint, ErrConstraint, "ARRAY length %d exceeds maximum %d for %s.%s", len(arr), limit, table, c.Name)
		}
		if c.ElemType == TypeInvalid || c.ElemType == TypeNull {
			continue
		}
		out := make([]Value, len(arr))
		for j, e := range arr {
			if e.IsNull() {
				out[j] = TypedNull(c.ElemType)
				continue
			}
			if e.Kind == TypeArray {
				return wrapError(ErrorConstraint, ErrConstraint, "ARRAY element %d: nested ARRAY is not supported", j+1)
			}
			if c.ElemType == TypeEnum {
				v, err := d.enumElementValue(c.EnumName, e.String())
				if err != nil {
					return wrapError(ErrorConstraint, ErrConstraint, "ARRAY element %d: %v", j+1, err)
				}
				out[j] = v
				continue
			}
			cv, err := d.castValueInLocation(e, c.ElemType)
			if err != nil {
				return wrapError(ErrorConstraint, ErrConstraint, "ARRAY element %d: %v", j+1, err)
			}
			out[j] = cv
		}
		row[i] = Value{Kind: TypeArray, Extra: out}
	}
	return nil
}

// checkRowContainers enforces container limits (currently ARRAY ≤
// maxArrayElements) on a candidate row. Values enter rows from parameters and
// function results, so this runtime check is the storage-side authority.
func checkRowContainers(table string, cols []Column, row Row) error {
	for i := range row {
		if i >= len(cols) || row[i].IsNull() {
			continue
		}
		if err := checkArrayLimit(row[i], 0); err != nil {
			return wrapError(ErrorConstraint, ErrConstraint, "%s.%s: %v", table, cols[i].Name, err)
		}
	}
	return nil
}

// checkLengths enforces declared CHAR/VARCHAR (UTF-8 codepoint) and BYTEA
// (byte) lengths. @@length_strict=on (default) raises value-too-long;
// @@length_strict=off silently truncates to the declared length.
func (d *DB) checkLengths(table string, cols []Column, row Row) error {
	truncate := !d.lengthStrict.Load()
	for i, c := range cols {
		if c.Length <= 0 || i >= len(row) || row[i].IsNull() {
			continue
		}
		switch c.Type {
		case TypeChar, TypeVarChar:
			runes := []rune(row[i].S)
			if len(runes) <= c.Length {
				continue
			}
			if truncate {
				row[i] = StringOf(c.Type, string(runes[:c.Length]))
				continue
			}
			return wrapError(ErrorConstraint, ErrConstraint, "value too long for %s.%s(%d)", table, c.Name, c.Length)
		case TypeBytea:
			if len(row[i].B) <= c.Length {
				continue
			}
			if truncate {
				row[i] = BytesValue(row[i].B[:c.Length])
				continue
			}
			return wrapError(ErrorConstraint, ErrConstraint, "value too long for %s.%s(%d bytes)", table, c.Name, c.Length)
		}
	}
	return nil
}

func checkNotNull(table string, cols []Column, row Row) error {
	for i, c := range cols {
		if c.Nullable || i >= len(row) || !row[i].IsNull() {
			continue
		}
		return wrapError(ErrorConstraint, ErrConstraint, "NOT NULL constraint failed: %s.%s", table, c.Name)
	}
	return nil
}

func (d *DB) insertAbort(tx *Tx, err error) (Result, error) {
	if tx != nil && tx.implicit {
		_ = tx.Rollback()
	}
	return Result{}, err
}

func (d *DB) valuesForInsert(s *xinsert, args []any, tx *Tx) ([][]xexpr, error) {
	if s.Select == nil {
		return s.Values, nil
	}
	rs, err := d.selectX(context.Background(), s.Select, args, tx)
	if err != nil {
		return nil, err
	}
	out := make([][]xexpr, 0, len(rs.Rows))
	for _, row := range rs.Rows {
		vals := make([]xexpr, len(row))
		for i, v := range row {
			vals[i] = &litExpr{V: v}
		}
		out = append(out, vals)
	}
	return out, nil
}

func (d *DB) insertReturning(s *xinsert, args []any, tx *Tx) (ResultSet, error) {
	res, err := d.insertX(s, args, tx)
	if err != nil {
		return ResultSet{}, err
	}
	t, err := d.readTable(s.Table, tx)
	if err != nil {
		return ResultSet{}, err
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	cols, names := expandProjection(s.Returning, t.Cols, t.Name)
	rs := ResultSet{Columns: names}
	for _, i := range res.RowIndices {
		if i < 0 || i >= len(t.Rows) {
			continue
		}
		row, err := t.rowAt(i)
		if err != nil {
			return ResultSet{}, err
		}
		c := &rowCtx{values: row, names: columnNames(t.Cols), scopes: map[string]int{t.Name: 0}}
		vals, err := evalProjection(cols, c, &evalEnv{db: d, args: args, tx: tx})
		if err != nil {
			return ResultSet{}, err
		}
		rs.Rows = append(rs.Rows, vals)
	}
	return rs, nil
}

func (d *DB) updateX(s *xupdate, args []any, tx *Tx) (Result, error) {
	if _, ok := d.kvDefByName(s.Table); ok {
		return d.kvUpdateX(s, args, tx)
	}
	if err := d.rejectExternalDML(s.Table); err != nil {
		return Result{}, err
	}
	if _, _, ok := d.logTableForRead(s.Table); ok {
		return Result{}, wrapError(ErrorInvalid, ErrInvalid, "LOG tables are append-only; UPDATE is not allowed")
	}
	if _, _, ok, err := d.fifoQueueForRead(s.Table); err != nil {
		return Result{}, err
	} else if ok {
		return Result{}, wrapError(ErrorInvalid, ErrInvalid, "FIFO tables are append-only; use FIFO POP to dequeue")
	}
	if eng, c, ok := d.jsonCollection(s.Table); ok {
		if tx != nil {
			return Result{}, wrapError(ErrorInvalid, ErrInvalid, "JSON collections do not support explicit transactions")
		}
		return d.jsonUpdateSQL(eng, c, s, args)
	}
	var t *Table
	var err error
	if tx == nil && d.canSparseMutate(s.Table) {
		t, err = d.sparseMutationViewFor(s.Table, &tx)
		if err != nil {
			return Result{}, err
		}
	} else {
		t, err = d.writableTable(s.Table, &tx)
		if err != nil {
			return Result{}, err
		}
	}
	env := &evalEnv{db: d, args: args, tx: tx}
	prepared, err := d.prepareConstraints(s.Table)
	if err != nil {
		return d.dmlAbort(tx, err)
	}
	updated := 0
	changed := map[int]bool{}
	var candidates map[uint64]bool
	if s.Where != nil {
		// Probe the shared table: committed rows come from the tree, while
		// rows changed by this transaction are always re-evaluated.
		sel := &xselect{From: []xtable{{Name: s.Table}}, Where: s.Where}
		positions, _ := d.indexCandidates(sel, args, nil, env)
		candidates = d.candidateRowIDSet(s.Table, positions)
	}
	t.mu.Lock()
	for i := range t.Rows {
		if candidates != nil && !candidates[t.RowIDs[i]] && !t.dirty[t.RowIDs[i]] {
			continue
		}
		if !isRowVisible(t.Flags, i) {
			continue
		}
		row, err := t.rowAt(i)
		if err != nil {
			t.mu.Unlock()
			return d.dmlAbort(tx, err)
		}
		next := cloneRow(row)
		c := &rowCtx{values: next, names: columnNames(t.Cols), scopes: map[string]int{s.Table: 0}}
		if s.Where != nil {
			v, err := evalX(s.Where, c, env)
			if err != nil {
				t.mu.Unlock()
				return d.dmlAbort(tx, err)
			}
			if !truthy(v) {
				continue
			}
		}
		for _, set := range s.Sets {
			idx := -1
			for j, col := range t.Cols {
				if col.Name == set.Col {
					idx = j
				}
			}
			if idx < 0 {
				t.mu.Unlock()
				return d.dmlAbort(tx, fmt.Errorf("unknown column %q", set.Col))
			}
			v, err := evalX(set.E, c, env)
			if err != nil {
				t.mu.Unlock()
				return d.dmlAbort(tx, err)
			}
			next[idx], _ = d.castValueInLocation(v, t.Cols[idx].Type)
			c.values = next
		}
		if err := d.normalizeArrayColumns(s.Table, t.Cols, next); err != nil {
			t.mu.Unlock()
			return d.dmlAbort(tx, err)
		}
		if err := d.normalizeEnums(t.Cols, next); err != nil {
			t.mu.Unlock()
			return d.dmlAbort(tx, err)
		}
		normalizeCases(t.Cols, next)
		if err := d.checkLengths(s.Table, t.Cols, next); err != nil {
			t.mu.Unlock()
			return d.dmlAbort(tx, err)
		}
		if err := checkRowContainers(s.Table, t.Cols, next); err != nil {
			t.mu.Unlock()
			return d.dmlAbort(tx, err)
		}
		if err := checkNotNull(s.Table, t.Cols, next); err != nil {
			t.mu.Unlock()
			return d.dmlAbort(tx, err)
		}
		if err := prepared.validate(s.Table, t.Cols, next); err != nil {
			t.mu.Unlock()
			return d.dmlAbort(tx, err)
		}
		t.Rows[i] = next
		t.markDirty(t.RowIDs[i])
		changed[i] = true
		updated++
	}
	t.mu.Unlock()
	invalidateIndexCache(t)
	if err := d.validateUnique(t, changed); err != nil {
		return d.dmlAbort(tx, err)
	}
	if tx.implicit {
		if err := tx.commitImplicit(); err != nil {
			return Result{}, err
		}
	}
	return Result{RowsAffected: int64(updated)}, nil
}

func (d *DB) updateReturning(s *xupdate, args []any, tx *Tx) (ResultSet, error) {
	var t *Table
	var err error
	if tx == nil && d.canSparseMutate(s.Table) {
		t, err = d.sparseMutationViewFor(s.Table, &tx)
		if err != nil {
			return ResultSet{}, err
		}
	} else {
		t, err = d.writableTable(s.Table, &tx)
		if err != nil {
			return ResultSet{}, err
		}
	}
	env := &evalEnv{db: d, args: args, tx: tx}
	matched := []int{}
	t.mu.RLock()
	for i := range t.Flags {
		if !isRowVisible(t.Flags, i) {
			continue
		}
		row, err := t.rowAt(i)
		if err != nil {
			t.mu.RUnlock()
			return ResultSet{}, err
		}
		c := &rowCtx{values: row, names: columnNames(t.Cols), scopes: map[string]int{s.Table: 0}}
		if s.Where != nil {
			v, err := evalX(s.Where, c, env)
			if err != nil {
				t.mu.RUnlock()
				return ResultSet{}, err
			}
			if truthy(v) {
				matched = append(matched, i)
			}
		} else {
			matched = append(matched, i)
		}
	}
	t.mu.RUnlock()
	if _, err := d.updateX(s, args, tx); err != nil {
		return ResultSet{}, err
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	cols, names := expandProjection(s.Returning, t.Cols, t.Name)
	rs := ResultSet{Columns: names}
	for _, i := range matched {
		row, err := t.rowAt(i)
		if err != nil {
			return ResultSet{}, err
		}
		c := &rowCtx{values: row, names: columnNames(t.Cols), scopes: map[string]int{s.Table: 0}}
		vals, err := evalProjection(cols, c, &evalEnv{db: d, args: args, tx: tx})
		if err != nil {
			return ResultSet{}, err
		}
		rs.Rows = append(rs.Rows, vals)
	}
	return rs, nil
}

func (d *DB) deleteX(s *xdelete, args []any, tx *Tx) (Result, error) {
	if _, ok := d.kvDefByName(s.Table); ok {
		return d.kvDeleteX(s, args, tx)
	}
	if err := d.rejectExternalDML(s.Table); err != nil {
		return Result{}, err
	}
	if _, _, ok := d.logTableForRead(s.Table); ok {
		return Result{}, wrapError(ErrorInvalid, ErrInvalid, "LOG tables are append-only; DELETE is not allowed")
	}
	if _, _, ok, err := d.fifoQueueForRead(s.Table); err != nil {
		return Result{}, err
	} else if ok {
		return Result{}, wrapError(ErrorInvalid, ErrInvalid, "FIFO tables are append-only; use FIFO POP to dequeue")
	}
	if eng, c, ok := d.jsonCollection(s.Table); ok {
		if tx != nil {
			return Result{}, wrapError(ErrorInvalid, ErrInvalid, "JSON collections do not support explicit transactions")
		}
		return d.jsonDeleteSQL(eng, c, s, args)
	}
	var t *Table
	var err error
	if tx == nil && d.canSparseMutate(s.Table) {
		t, err = d.sparseMutationViewFor(s.Table, &tx)
		if err != nil {
			return Result{}, err
		}
	} else {
		t, err = d.writableTable(s.Table, &tx)
		if err != nil {
			return Result{}, err
		}
	}
	env := &evalEnv{db: d, args: args, tx: tx}
	deleted := 0
	var candidates map[uint64]bool
	if s.Where != nil {
		sel := &xselect{From: []xtable{{Name: s.Table}}, Where: s.Where}
		positions, _ := d.indexCandidates(sel, args, nil, env)
		candidates = d.candidateRowIDSet(s.Table, positions)
	}
	t.mu.Lock()
	for i := range t.Flags {
		if candidates != nil && !candidates[t.RowIDs[i]] && !t.dirty[t.RowIDs[i]] {
			continue
		}
		if !isRowVisible(t.Flags, i) {
			continue
		}
		row, err := t.rowAt(i)
		if err != nil {
			t.mu.Unlock()
			return d.dmlAbort(tx, err)
		}
		c := &rowCtx{values: row, names: columnNames(t.Cols), scopes: map[string]int{s.Table: 0}}
		if s.Where != nil {
			v, err := evalX(s.Where, c, env)
			if err != nil {
				t.mu.Unlock()
				return d.dmlAbort(tx, err)
			}
			if !truthy(v) {
				continue
			}
		}
		t.Flags[i] |= flagDeleted
		t.markDirty(t.RowIDs[i])
		deleted++
	}
	t.mu.Unlock()
	invalidateIndexCache(t)
	if tx.implicit {
		if err := tx.commitImplicit(); err != nil {
			return Result{}, err
		}
	}
	return Result{RowsAffected: int64(deleted)}, nil
}

func (d *DB) dmlAbort(tx *Tx, err error) (Result, error) {
	if tx != nil && tx.implicit {
		_ = tx.Rollback()
	}
	return Result{}, err
}

func (d *DB) deleteReturning(s *xdelete, args []any, tx *Tx) (ResultSet, error) {
	var t *Table
	var err error
	if tx == nil && d.canSparseMutate(s.Table) {
		t, err = d.sparseMutationViewFor(s.Table, &tx)
		if err != nil {
			return ResultSet{}, err
		}
	} else {
		t, err = d.writableTable(s.Table, &tx)
		if err != nil {
			return ResultSet{}, err
		}
	}
	env := &evalEnv{db: d, args: args, tx: tx}
	matched := []int{}
	returnRows := []Row{}
	t.mu.RLock()
	for i := range t.Flags {
		if !isRowVisible(t.Flags, i) {
			continue
		}
		row, err := t.rowAt(i)
		if err != nil {
			t.mu.RUnlock()
			return ResultSet{}, err
		}
		c := &rowCtx{values: row, names: columnNames(t.Cols), scopes: map[string]int{s.Table: 0}}
		if s.Where != nil {
			v, err := evalX(s.Where, c, env)
			if err != nil {
				t.mu.RUnlock()
				return ResultSet{}, err
			}
			if !truthy(v) {
				continue
			}
		}
		matched = append(matched, i)
		returnRows = append(returnRows, cloneRow(row))
	}
	t.mu.RUnlock()
	if _, err := d.deleteX(s, args, tx); err != nil {
		return ResultSet{}, err
	}
	cols, names := expandProjection(s.Returning, t.Cols, t.Name)
	rs := ResultSet{Columns: names}
	for _, row := range returnRows {
		c := &rowCtx{values: row, names: columnNames(t.Cols), scopes: map[string]int{t.Name: 0}}
		vals, err := evalProjection(cols, c, &evalEnv{db: d, args: args, tx: tx})
		if err != nil {
			return ResultSet{}, err
		}
		rs.Rows = append(rs.Rows, vals)
	}
	return rs, nil
}

// rowVisibleForTx reports visibility inside a table view. Transaction-private
// views already reflect the transaction's own writes via Flags, so only the
// committed flag matters here.
func rowVisibleForTx(table string, flags []uint8, i int, tx *Tx) bool {
	return isRowVisible(flags, i)
}

// ---- SELECT -----------------------------------------------------------------

// materializeCTEs evaluates WITH relations into statement-scoped tables. They
// are attached to the transaction rather than the catalog, so they never get
// persisted and cannot collide with concurrent statements.
func (d *DB) materializeCTEs(ctx context.Context, ctes []xcte, args []any, tx *Tx) error {
	if len(ctes) == 0 {
		return nil
	}
	if tx == nil {
		return fmt.Errorf("CTE requires a transaction context")
	}
	for _, c := range ctes {
		rs, err := d.selectX(ctx, c.Query, args, tx)
		if err != nil {
			return fmt.Errorf("CTE %s: %w", c.Name, err)
		}
		t := &Table{Name: c.Name}
		for i, name := range rs.Columns {
			typ := TypeText
			for _, row := range rs.Rows {
				if i < len(row) && !row[i].IsNull() {
					typ = row[i].Kind
					break
				}
			}
			if i < len(c.Cols) {
				name = c.Cols[i]
			}
			t.Cols = append(t.Cols, Column{Name: name, Table: c.Name, Type: typ, Nullable: true})
		}
		for _, row := range rs.Rows {
			t.Rows = append(t.Rows, cloneRow(row))
			t.Flags = append(t.Flags, flagCommitted)
			t.RowIDs = append(t.RowIDs, t.versionStore().allocID())
			t.RecordIDs = append(t.RecordIDs, RecordID{})
		}
		tx.mu.Lock()
		tx.ctes[c.Name] = t
		tx.mu.Unlock()
	}
	return nil
}

func (d *DB) selectX(ctx context.Context, s *xselect, args []any, tx *Tx) (ResultSet, error) {
	if rs, err, handled := d.selectKVX(ctx, s, args, tx); handled {
		return rs, err
	}
	if err := d.checkFIFOMixing(s); err != nil {
		return ResultSet{}, err
	}
	if tx != nil && !tx.implicit {
		if fifo, _ := d.fifoRelationCounts(s); fifo > 0 {
			return ResultSet{}, wrapError(ErrorInvalid, ErrInvalid, "FIFO tables do not support explicit transactions")
		}
	}
	if err := d.materializeCTEs(ctx, s.CTEs, args, tx); err != nil {
		return ResultSet{}, err
	}
	if s.SetOp != "" {
		leftSel := *s
		leftSel.SetOp = ""
		leftSel.SetRight = nil
		left, err := d.selectX(ctx, &leftSel, args, tx)
		if err != nil {
			return ResultSet{}, err
		}
		right, err := d.selectX(ctx, s.SetRight, args, tx)
		if err != nil {
			return ResultSet{}, err
		}
		return combineSet(left, right, s.SetOp, s.SetAll), nil
	}
	if rs, handled, err := d.tryExternalSelect(ctx, s, args, tx); handled {
		return rs, err
	}
	env := &evalEnv{db: d, args: args, tx: tx, ctx: ctx}
	jsonIDs := d.jsonIndexCandidates(s, args)
	logPlan := d.buildLogSelectPlan(s, args)
	// Push index candidates into materialization so a point lookup decodes only
	// the matching row instead of scanning the whole table and filtering after.
	candidates, candTable := d.indexCandidates(s, args, tx, env)
	if candidates != nil && !(len(s.From) == 1 && s.From[0].Name == candTable && s.From[0].Sub == nil && s.From[0].JSON == nil) {
		candidates = nil
	}
	rows, projectionCols, err := d.fromRows(s.From, args, tx, jsonIDs, logPlan, candidates)
	if err != nil {
		return ResultSet{}, err
	}
	if s.Where != nil {
		filtered := rows[:0]
		for _, r := range rows {
			v, err := evalX(s.Where, r, env)
			if err != nil {
				return ResultSet{}, err
			}
			if truthy(v) {
				filtered = append(filtered, r)
			}
		}
		rows = filtered
	}
	// Keep the source row context aligned with projected rows so ORDER BY can
	// evaluate expressions that are not present in the projection list.
	src := make([]*rowCtx, 0, len(rows))
	hasAgg := len(s.GroupBy) > 0 || s.Having != nil || containsAggProj(s.Proj)
	rs := ResultSet{}
	if hasAgg {
		groups := groupRows(rows, s.GroupBy, env)
		for _, g := range groups {
			env.agg = &aggState{visible: true, rows: g.rows, empty: g.empty}
			if s.Having != nil {
				v, err := evalX(s.Having, g.rows[0], env)
				if err != nil {
					return ResultSet{}, err
				}
				if !truthy(v) {
					continue
				}
			}
			cols, names := expandProjection(s.Proj, nil, "")
			if len(rs.Columns) == 0 {
				rs.Columns = names
			}
			vals, err := evalProjection(cols, g.rows[0], env)
			if err != nil {
				return ResultSet{}, err
			}
			rs.Rows = append(rs.Rows, vals)
			src = append(src, g.rows[0])
			env.agg = nil
		}
	} else {
		cols, names := expandProjection(s.Proj, projectionCols, "")
		rs.Columns = names
		src = append(src, rows...)
		d.applyWindows(s, &rs, src, env)
		for _, r := range src {
			vals, err := evalProjection(cols, r, env)
			if err != nil {
				return ResultSet{}, err
			}
			rs.Rows = append(rs.Rows, vals)
		}
	}
	if s.Distinct {
		rs.Rows, src = distinctRowsWithCtx(rs.Rows, src)
	}
	if len(s.OrderBy) > 0 {
		sortResultSet(&rs, s.OrderBy, src, env)
	}
	if s.Offset != nil {
		v, err := evalX(s.Offset, &rowCtx{}, env)
		if err != nil {
			return ResultSet{}, err
		}
		n := int(valueNumber(v))
		if n < 0 {
			n = 0
		}
		if n >= len(rs.Rows) {
			rs.Rows = nil
		} else {
			rs.Rows = rs.Rows[n:]
		}
	}
	limit := -1
	if s.Limit != nil {
		v, err := evalX(s.Limit, &rowCtx{}, env)
		if err != nil {
			return ResultSet{}, err
		}
		limit = int(valueNumber(v))
	} else if s.Fetch != nil {
		v, err := evalX(s.Fetch, &rowCtx{}, env)
		if err != nil {
			return ResultSet{}, err
		}
		limit = int(valueNumber(v))
	}
	if limit >= 0 && limit < len(rs.Rows) {
		rs.Rows = rs.Rows[:limit]
	}
	return rs, nil
}

// readTable returns the transaction-private view when one exists. Otherwise
// it returns either the shared table (when all installed versions are visible
// to the snapshot) or a materialized snapshot built from the version chains.
// The latter closes the gap between in-memory publication and the WAL commit
// record that advances the visibility watermark.
func (d *DB) readTable(name string, tx *Tx) (*Table, error) {
	if !strings.Contains(name, ".") {
		if schema := d.currentSchemaName(); schema != "" && schema != "main" {
			if t, err := d.readTable(schema+"."+name, tx); err == nil {
				return t, nil
			}
		}
	}
	if strings.HasPrefix(name, "metadata.") {
		return d.virtualTable(name)
	}
	if tx != nil && !tx.implicit {
		if _, _, ok, err := d.fifoQueueForRead(name); err != nil {
			return nil, err
		} else if ok {
			return nil, wrapError(ErrorInvalid, ErrInvalid, "FIFO tables do not support explicit transactions")
		}
	}
	if le, lt, ok := d.logTableForRead(name); ok {
		return d.logVirtualTable(le, lt.Name, lt.Columns)
	}
	if f, q, ok, err := d.fifoQueueForRead(name); err != nil {
		return nil, err
	} else if ok {
		return d.fifoVirtualTable(f, q)
	}
	if eng, c, ok, err := d.jsonCollectionForRead(name); err != nil {
		return nil, err
	} else if ok {
		return d.jsonVirtualTable(eng, c)
	}
	if d.readHook != nil {
		d.readHook(name)
	}
	if tx != nil {
		tx.mu.Lock()
		cte := tx.ctes[name]
		v := tx.views[name]
		tx.mu.Unlock()
		if cte != nil {
			return cte, nil
		}
		if v != nil {
			return v, nil
		}
	}
	shared, err := d.table(name)
	if err != nil {
		return nil, err
	}
	if shared.External {
		return shared, nil
	}
	ts := loadCommitTS(d)
	if tx != nil {
		ts = tx.snapshotTS
	}
	if ts >= atomic.LoadUint64(&d.publishTS) {
		return shared, nil
	}
	return lazySnapshotView(shared, ts), nil
}

// fromRows materializes the FROM clause once and returns, alongside the row
// contexts, the columns produced by each relation. Callers use those columns
// to expand SELECT * without re-executing a derived table or view (which would
// double-invoke side-effecting functions such as nextval()).
func (d *DB) fromRows(refs []xtable, args []any, tx *Tx, jsonIDs map[string]map[uint64]bool, logPlan *logSelectPlan, keep map[int]bool) ([]*rowCtx, []Column, error) {
	if len(refs) == 0 {
		return []*rowCtx{{}}, nil, nil
	}
	rows := []*rowCtx{}
	var cols []Column
	first := refs[0]
	if first.Sub != nil {
		rs, err := d.selectX(context.Background(), first.Sub, args, tx)
		if err != nil {
			return nil, nil, err
		}
		names := rs.Columns
		scopes := map[string]int{}
		for _, r := range rs.Rows {
			rows = append(rows, &rowCtx{values: r, names: names, scopes: scopes})
		}
		for _, n := range names {
			cols = append(cols, Column{Name: n, Table: first.Name})
		}
	} else if first.JSON != nil {
		jt, err := d.jsonTableRows(first.JSON, args, first.Alias, nil)
		if err != nil {
			return nil, nil, err
		}
		rows = jt.rows
		cols = jt.cols
	} else {
		var t *Table
		var err error
		if logPlan != nil && logPlan.Table == first.Name {
			t, err = d.logScanTable(logPlan)
		} else if ids, ok := jsonIDs[first.Name]; ok {
			if eng, c, ok2 := d.jsonCollection(first.Name); ok2 {
				t, err = d.jsonVirtualTableIDs(eng, c, ids)
			} else {
				t, err = d.readTable(first.Name, tx)
			}
		} else {
			t, err = d.readTable(first.Name, tx)
		}
		if err != nil {
			// 非"表不存在"的错误（例如只读模式下 JSON WAL 需要恢复）原样上报。
			if ErrorKindOf(err) != ErrorNotFound {
				return nil, nil, err
			}
			d.mu.RLock()
			view, ok := d.views[first.Name]
			d.mu.RUnlock()
			if ok {
				if st, err := parseX(view); err == nil {
					if sel, ok := st.(*xselect); ok {
						refs[0].Sub = sel
						return d.fromRows(refs, args, tx, jsonIDs, nil, nil)
					}
				}
			}
			return nil, nil, wrapError(ErrorNotFound, ErrNotFound, "table %q does not exist", first.Name)
		}
		alias := first.Alias
		if alias == "" {
			alias = first.Name
		}
		names := columnNames(t.Cols)
		scopes := map[string]int{alias: 0, first.Name: 0}
		t.mu.RLock()
		for _, c := range t.Cols {
			cc := c
			cc.Table = alias
			cols = append(cols, cc)
		}
		if keep == nil {
			for i := range t.Rows {
				if !rowVisibleForTx(first.Name, t.Flags, i, tx) {
					continue
				}
				// Resolve through rowAt: private views and materialized rows return
				// directly, shared tables load from the bounded row window. The
				// execution layer treats row values as read-only, so sharing the
				// stored slice avoids a deep clone per scanned row.
				row, err := t.rowAt(i)
				if err != nil {
					t.mu.RUnlock()
					return nil, nil, err
				}
				rows = append(rows, &rowCtx{values: row, names: names, scopes: scopes, rowIndex: i})
			}
		} else {
			// Index candidates are positions; materialize only the hits in table
			// order instead of scanning every row.
			positions := make([]int, 0, len(keep))
			for pos := range keep {
				positions = append(positions, pos)
			}
			sort.Ints(positions)
			for _, i := range positions {
				if i < 0 || i >= len(t.Rows) || !rowVisibleForTx(first.Name, t.Flags, i, tx) {
					continue
				}
				row, err := t.rowAt(i)
				if err != nil {
					t.mu.RUnlock()
					return nil, nil, err
				}
				rows = append(rows, &rowCtx{values: row, names: names, scopes: scopes, rowIndex: i})
			}
		}
		t.mu.RUnlock()
	}
	for _, ref := range refs[1:] {
		if ref.JSON != nil {
			cols = append(cols, jsonTableCols(ref.JSON, ref.Alias)...)
			lateralRows, err := d.combineLateralJSON(rows, ref, args, tx)
			if err != nil {
				return nil, nil, err
			}
			rows = lateralRows
			continue
		}
		right, err := d.tableRowsForJoin(ref, args, tx)
		if err != nil {
			return nil, nil, err
		}
		cols = append(cols, right.cols...)
		rows = combineJoin(rows, right.rows, ref, &evalEnv{db: d, args: args, tx: tx})
	}
	return rows, cols, nil
}

type joinedRows struct {
	rows []*rowCtx
	cols []Column
}

func (d *DB) tableRowsForJoin(ref xtable, args []any, tx *Tx) (joinedRows, error) {
	if ref.JSON != nil {
		return d.jsonTableRows(ref.JSON, args, ref.Alias, nil)
	}
	if ref.Sub != nil {
		rs, err := d.selectX(context.Background(), ref.Sub, args, tx)
		if err != nil {
			return joinedRows{}, err
		}
		out := []*rowCtx{}
		names := rs.Columns
		scopes := map[string]int{}
		for _, r := range rs.Rows {
			out = append(out, &rowCtx{values: r, names: names, scopes: scopes})
		}
		var cols []Column
		for _, n := range names {
			cols = append(cols, Column{Name: n, Table: ref.Alias})
		}
		return joinedRows{rows: out, cols: cols}, nil
	}
	t, err := d.readTable(ref.Name, tx)
	if err != nil {
		return joinedRows{}, fmt.Errorf("table %q does not exist", ref.Name)
	}
	out := []*rowCtx{}
	alias := ref.Alias
	if alias == "" {
		alias = ref.Name
	}
	names := columnNames(t.Cols)
	scopes := map[string]int{alias: 0, ref.Name: 0}
	var cols []Column
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, c := range t.Cols {
		cc := c
		cc.Table = alias
		cols = append(cols, cc)
	}
	for i := range t.Rows {
		if !rowVisibleForTx(ref.Name, t.Flags, i, tx) {
			continue
		}
		row, err := t.rowAt(i)
		if err != nil {
			return joinedRows{}, err
		}
		out = append(out, &rowCtx{values: row, names: names, scopes: scopes})
	}
	return joinedRows{rows: out, cols: cols}, nil
}

func combineJoin(left, right []*rowCtx, ref xtable, env *evalEnv) []*rowCtx {
	out := []*rowCtx{}
	for _, l := range left {
		matched := false
		for _, r := range right {
			c := mergeRows(l, r)
			ok := true
			if ref.On != nil {
				v, err := evalX(ref.On, c, env)
				ok = err == nil && truthy(v)
			} else if len(ref.Using) > 0 {
				for _, col := range ref.Using {
					lv, lok := l.get("", col)
					rv, rok := r.get("", col)
					if !lok || !rok || !equalValues(lv, rv) {
						ok = false
						break
					}
				}
			}
			if !ok {
				continue
			}
			matched = true
			out = append(out, c)
		}
		if !matched && (ref.Join == "LEFT" || ref.Join == "FULL") {
			out = append(out, mergeRows(l, nullRowCtx(right)))
		}
	}
	if ref.Join == "RIGHT" || ref.Join == "FULL" {
		for _, r := range right {
			matched := false
			for _, l := range left {
				c := mergeRows(l, r)
				ok := true
				if ref.On != nil {
					v, err := evalX(ref.On, c, env)
					ok = err == nil && truthy(v)
				}
				if ok {
					matched = true
				}
			}
			if !matched {
				empty := &rowCtx{values: make([]Value, len(leftNames(left))), names: leftNames(left), scopes: map[string]int{}}
				out = append(out, mergeRows(empty, r))
			}
		}
	}
	return out
}

func nullRowCtx(rows []*rowCtx) *rowCtx {
	if len(rows) == 0 {
		return &rowCtx{}
	}
	nulls := make([]Value, len(rows[0].values))
	scopes := map[string]int{}
	for k, v := range rows[0].scopes {
		scopes[k] = v
	}
	return &rowCtx{values: nulls, names: append([]string(nil), rows[0].names...), scopes: scopes}
}

func combineSet(left, right ResultSet, op string, all bool) ResultSet {
	out := ResultSet{Columns: left.Columns}
	seen := map[string]bool{}
	key := func(r Row) string {
		parts := make([]string, len(r))
		for i, v := range r {
			parts[i] = v.String()
		}
		return strings.Join(parts, "\x00")
	}
	switch op {
	case "UNION":
		for _, r := range left.Rows {
			k := key(r)
			if all || !seen[k] {
				seen[k] = true
				out.Rows = append(out.Rows, r)
			}
		}
		for _, r := range right.Rows {
			k := key(r)
			if all || !seen[k] {
				seen[k] = true
				out.Rows = append(out.Rows, r)
			}
		}
	case "INTERSECT":
		for _, r := range right.Rows {
			seen[key(r)] = true
		}
		for _, r := range left.Rows {
			if seen[key(r)] {
				out.Rows = append(out.Rows, r)
			}
		}
	case "EXCEPT":
		for _, r := range right.Rows {
			seen[key(r)] = true
		}
		for _, r := range left.Rows {
			if !seen[key(r)] {
				out.Rows = append(out.Rows, r)
			}
		}
	}
	return out
}

func leftNames(rows []*rowCtx) []string {
	if len(rows) == 0 {
		return nil
	}
	return rows[0].names
}

func mergeRows(l, r *rowCtx) *rowCtx {
	c := &rowCtx{}
	c.values = append(append([]Value(nil), l.values...), r.values...)
	c.names = append(append([]string(nil), l.names...), r.names...)
	c.scopes = map[string]int{}
	for k, v := range l.scopes {
		c.scopes[k] = v
	}
	for k, v := range r.scopes {
		c.scopes[k] = len(l.values) + v
	}
	return c
}

func columnNames(cols []Column) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = c.Name
	}
	return out
}

func expandProjection(proj []xproj, cols []Column, table string) ([]xproj, []string) {
	out := make([]xproj, 0, len(proj))
	names := make([]string, 0, len(proj))
	for _, p := range proj {
		if p.Star {
			for _, c := range cols {
				if c.Hidden {
					continue
				}
				out = append(out, xproj{E: &colExpr{Table: c.Table, Name: c.Name}, Alias: c.Name})
				names = append(names, c.Name)
			}
			continue
		}
		name := p.Alias
		if name == "" {
			name = expressionName(p.E)
		}
		out = append(out, p)
		names = append(names, name)
	}
	return out, names
}

func expressionName(e xexpr) string {
	switch x := e.(type) {
	case *colExpr:
		return x.Name
	case *funcExpr:
		return strings.ToUpper(x.Name)
	case *litExpr:
		return x.V.String()
	case *binaryExpr:
		return expressionName(x.L)
	default:
		return "?column?"
	}
}

func evalProjection(proj []xproj, c *rowCtx, env *evalEnv) (Row, error) {
	row := make(Row, 0, len(proj))
	for _, p := range proj {
		v, err := evalX(p.E, c, env)
		if err != nil {
			return nil, err
		}
		row = append(row, v)
	}
	return row, nil
}

type group struct {
	key   string
	rows  []*rowCtx
	empty bool
}

func groupRows(rows []*rowCtx, keys []xexpr, env *evalEnv) []group {
	if len(keys) == 0 {
		if len(rows) == 0 {
			// SQL still emits one row for the whole-table aggregate, but the
			// synthetic row must not make COUNT(*) report one input row.
			return []group{{key: "", rows: []*rowCtx{{}}, empty: true}}
		}
		return []group{{key: "", rows: rows}}
	}
	order := []string{}
	m := map[string]*group{}
	for _, r := range rows {
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			v, err := evalX(k, r, env)
			if err != nil {
				parts = append(parts, "?")
			} else {
				parts = append(parts, v.String())
			}
		}
		key := strings.Join(parts, "\x00")
		g, ok := m[key]
		if !ok {
			g = &group{key: key}
			m[key] = g
			order = append(order, key)
		}
		g.rows = append(g.rows, r)
	}
	out := make([]group, 0, len(order))
	for _, k := range order {
		out = append(out, *m[k])
	}
	return out
}

func containsAggProj(proj []xproj) bool {
	for _, p := range proj {
		if containsAgg(p.E) {
			return true
		}
	}
	return false
}

func containsAgg(e xexpr) bool {
	switch x := e.(type) {
	case *funcExpr:
		if x.Over == nil && isAggregate(x.Name) {
			return true
		}
		for _, a := range x.Args {
			if containsAgg(a) {
				return true
			}
		}
	case *binaryExpr:
		return containsAgg(x.L) || containsAgg(x.R)
	case *unaryExpr:
		return containsAgg(x.E)
	case *castExpr:
		return containsAgg(x.E)
	case *arrayExpr:
		for _, it := range x.Items {
			if containsAgg(it) {
				return true
			}
		}
	case *caseExpr:
		for _, w := range x.Whens {
			if containsAgg(w[0]) || containsAgg(w[1]) {
				return true
			}
		}
	}
	return false
}

func isAggregate(name string) bool {
	switch strings.ToLower(name) {
	case "count", "sum", "avg", "min", "max", "total":
		return true
	}
	return false
}

func distinctRowsWithCtx(rows []Row, src []*rowCtx) ([]Row, []*rowCtx) {
	seen := map[string]bool{}
	out := make([]Row, 0, len(rows))
	outSrc := make([]*rowCtx, 0, len(rows))
	for i, r := range rows {
		parts := make([]string, len(r))
		for j, v := range r {
			parts[j] = v.String()
		}
		key := strings.Join(parts, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r)
		var ctx *rowCtx
		if i < len(src) {
			ctx = src[i]
		}
		outSrc = append(outSrc, ctx)
	}
	return out, outSrc
}

func sortResultSet(rs *ResultSet, order []xorder, src []*rowCtx, env *evalEnv) {
	type sortRow struct {
		row Row
		key []Value
	}
	items := make([]sortRow, len(rs.Rows))
	for i, row := range rs.Rows {
		item := sortRow{row: row, key: make([]Value, 0, len(order))}
		var ctx *rowCtx
		if i < len(src) {
			ctx = src[i]
		}
		if ctx == nil {
			ctx = &rowCtx{}
		}
		for _, o := range order {
			if lit, ok := o.E.(*litExpr); ok {
				if n, err := strconv.Atoi(lit.V.String()); err == nil && n >= 1 && n <= len(row) {
					item.key = append(item.key, row[n-1])
					continue
				}
			}
			v, err := evalX(o.E, ctx, env)
			if err != nil {
				// ORDER BY may reference a projection alias instead of a
				// source column. Fall back to the projected result column.
				if col, ok := o.E.(*colExpr); ok {
					for j, name := range rs.Columns {
						if strings.EqualFold(name, col.Name) && j < len(row) {
							v, err = row[j], nil
							break
						}
					}
				}
			}
			if err != nil {
				v = NullValue()
			}
			item.key = append(item.key, v)
		}
		items[i] = item
	}
	sort.SliceStable(items, func(i, j int) bool {
		for k := range order {
			cmp := compareValues(items[i].key[k], items[j].key[k])
			if cmp == 0 {
				continue
			}
			if order[k].Desc {
				return cmp > 0
			}
			return cmp < 0
		}
		return false
	})
	for i := range items {
		rs.Rows[i] = items[i].row
	}
}

func collectWindowFuncs(e xexpr, out *[]*funcExpr) {
	switch x := e.(type) {
	case *funcExpr:
		if x.Over != nil {
			*out = append(*out, x)
		}
		for _, a := range x.Args {
			collectWindowFuncs(a, out)
		}
	case *binaryExpr:
		collectWindowFuncs(x.L, out)
		collectWindowFuncs(x.R, out)
	case *unaryExpr:
		collectWindowFuncs(x.E, out)
	case *castExpr:
		collectWindowFuncs(x.E, out)
	case *arrayExpr:
		for _, it := range x.Items {
			collectWindowFuncs(it, out)
		}
	case *caseExpr:
		for _, w := range x.Whens {
			collectWindowFuncs(w[0], out)
			collectWindowFuncs(w[1], out)
		}
		if x.Else != nil {
			collectWindowFuncs(x.Else, out)
		}
	case *inExpr:
		collectWindowFuncs(x.E, out)
		for _, a := range x.List {
			collectWindowFuncs(a, out)
		}
	case *betweenExpr:
		collectWindowFuncs(x.E, out)
		collectWindowFuncs(x.Lo, out)
		collectWindowFuncs(x.Hi, out)
	case *isNullExpr:
		collectWindowFuncs(x.E, out)
	case *isBoolExpr:
		collectWindowFuncs(x.E, out)
	case *likeExpr:
		collectWindowFuncs(x.E, out)
		collectWindowFuncs(x.Pattern, out)
	case *matchExpr:
		collectWindowFuncs(x.E, out)
	case *prefixExpr:
		collectWindowFuncs(x.E, out)
		collectWindowFuncs(x.Pattern, out)
	}
}

func (d *DB) applyWindows(s *xselect, rs *ResultSet, src []*rowCtx, env *evalEnv) {
	funcs := []*funcExpr{}
	for _, p := range s.Proj {
		collectWindowFuncs(p.E, &funcs)
	}
	if len(funcs) == 0 {
		return
	}
	wc := &windowCtx{values: make(map[*funcExpr][]Value, len(funcs))}
	env.window = wc
	for i, r := range src {
		r.winRow = i
	}
	for _, f := range funcs {
		wc.values[f] = d.evalWindowColumn(f, src, env)
	}
}

type windowPart struct {
	order []int
	keys  [][]Value
}

func (d *DB) evalWindowColumn(f *funcExpr, src []*rowCtx, env *evalEnv) []Value {
	out := make([]Value, len(src))
	if len(src) == 0 {
		return out
	}
	over := f.Over
	parts := map[string][]int{}
	order := []string{}
	for i, r := range src {
		key := ""
		for _, pe := range over.Partition {
			v, err := evalX(pe, r, env)
			if err != nil {
				v = NullValue()
			}
			key += v.String() + "\x00"
		}
		if _, ok := parts[key]; !ok {
			order = append(order, key)
		}
		parts[key] = append(parts[key], i)
	}
	name := strings.ToLower(f.Name)
	for _, key := range order {
		part := d.windowPartition(parts[key], src, over.OrderBy, env)
		positions := make(map[int]int, len(part.order))
		for i, idx := range part.order {
			positions[idx] = i
		}
		for _, original := range parts[key] {
			p := positions[original]
			v, err := d.evalWindowAt(f, name, src, part, p, env)
			if err != nil {
				v = NullValue()
			}
			out[original] = v
		}
	}
	return out
}

func (d *DB) windowPartition(idx []int, src []*rowCtx, keys []xorder, env *evalEnv) *windowPart {
	part := &windowPart{order: append([]int(nil), idx...)}
	type sortItem struct {
		row  int
		keys []Value
	}
	items := make([]sortItem, len(part.order))
	for i, row := range part.order {
		items[i].row = row
		for _, k := range keys {
			v, err := evalX(k.E, src[row], env)
			if err != nil {
				v = NullValue()
			}
			items[i].keys = append(items[i].keys, v)
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		for k, key := range keys {
			a, b := items[i].keys[k], items[j].keys[k]
			if a.IsNull() || b.IsNull() {
				if a.IsNull() && b.IsNull() {
					continue
				}
				first := key.Desc
				if key.NullsFirst != nil {
					first = *key.NullsFirst
				}
				if a.IsNull() {
					return first
				}
				return !first
			}
			cmp := compareValues(a, b)
			if cmp == 0 {
				continue
			}
			if key.Desc {
				return cmp > 0
			}
			return cmp < 0
		}
		return false
	})
	for i, item := range items {
		part.order[i] = item.row
		part.keys = append(part.keys, item.keys)
	}
	return part
}

func (d *DB) evalWindowAt(f *funcExpr, name string, src []*rowCtx, part *windowPart, p int, env *evalEnv) (Value, error) {
	n := len(part.order)
	current := src[part.order[p]]
	switch name {
	case "row_number":
		return IntValue(int64(p + 1)), nil
	case "rank", "dense_rank", "percent_rank", "cume_dist", "ntile":
		peers := 1
		for i := p - 1; i >= 0; i-- {
			if !windowKeysEqual(part.keys[i], part.keys[p]) {
				break
			}
			peers++
		}
		rank := p - peers + 2
		switch name {
		case "rank":
			return IntValue(int64(rank)), nil
		case "dense_rank":
			dense := 1
			for i := p - 1; i >= 0; i-- {
				if !windowKeysEqual(part.keys[i], part.keys[i+1]) {
					dense++
				}
			}
			return IntValue(int64(dense)), nil
		case "percent_rank":
			if n <= 1 {
				return FloatValue(0), nil
			}
			return FloatValue(float64(rank-1) / float64(n-1)), nil
		case "cume_dist":
			last := p
			for last+1 < n && windowKeysEqual(part.keys[last+1], part.keys[p]) {
				last++
			}
			return FloatValue(float64(last+1) / float64(n)), nil
		case "ntile":
			buckets := 1
			if len(f.Args) > 0 {
				v, err := evalX(f.Args[0], current, env)
				if err != nil {
					return NullValue(), err
				}
				buckets = int(valueNumber(v))
			}
			if buckets < 1 {
				return NullValue(), fmt.Errorf("NTILE requires a positive bucket count")
			}
			return IntValue(int64((p*buckets)/n + 1)), nil
		}
	}
	start, end, err := d.windowFrameBounds(f.Over, src, part, p, env)
	if err != nil {
		return NullValue(), err
	}
	if isAggregate(name) {
		frameRows := []*rowCtx{}
		for i := start; i <= end && i < n; i++ {
			if i >= 0 {
				frameRows = append(frameRows, src[part.order[i]])
			}
		}
		sub := &evalEnv{db: d, args: env.args, tx: env.tx, agg: &aggState{visible: true, rows: frameRows}, window: env.window}
		return d.evalAggregate(name, f, current, sub)
	}
	switch name {
	case "lag", "lead":
		offset := 1
		if len(f.Args) > 1 {
			v, err := evalX(f.Args[1], current, env)
			if err != nil {
				return NullValue(), err
			}
			offset = int(valueNumber(v))
		}
		target := p - offset
		if name == "lead" {
			target = p + offset
		}
		if target < 0 || target >= n {
			if len(f.Args) > 2 {
				return evalX(f.Args[2], current, env)
			}
			return NullValue(), nil
		}
		return evalX(f.Args[0], src[part.order[target]], env)
	case "first_value", "last_value", "nth_value":
		target := start
		if name == "last_value" {
			target = end
		}
		if name == "nth_value" {
			pos := 1
			if len(f.Args) > 1 {
				v, err := evalX(f.Args[1], current, env)
				if err != nil {
					return NullValue(), err
				}
				pos = int(valueNumber(v))
			}
			target = start + pos - 1
		}
		if target < 0 || target >= n || (name == "nth_value" && (target < start || target > end)) {
			return NullValue(), nil
		}
		return evalX(f.Args[0], src[part.order[target]], env)
	}
	return NullValue(), fmt.Errorf("unsupported window function %q", name)
}

func windowKeysEqual(a, b []Value) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !equalValues(a[i], b[i]) {
			return false
		}
	}
	return true
}

func (d *DB) windowFrameBounds(over *overClause, src []*rowCtx, part *windowPart, p int, env *evalEnv) (int, int, error) {
	n := len(part.order)
	hasOrder := len(over.OrderBy) > 0
	if over.Frame == nil {
		if hasOrder {
			return 0, p, nil
		}
		return 0, n - 1, nil
	}
	frame := over.Frame
	resolve := func(b frameBound) (int, error) {
		switch b.Kind {
		case "unbounded preceding":
			return 0, nil
		case "unbounded following":
			return n - 1, nil
		case "current row":
			return p, nil
		case "preceding", "following":
			if frame.Unit == "RANGE" {
				return 0, fmt.Errorf("RANGE window frames with offsets are not supported")
			}
			v, err := evalX(b.Offset, src[part.order[p]], env)
			if err != nil {
				return 0, err
			}
			delta := int(valueNumber(v))
			if b.Kind == "preceding" {
				return p - delta, nil
			}
			return p + delta, nil
		}
		return 0, fmt.Errorf("unknown window frame bound %q", b.Kind)
	}
	start, err := resolve(frame.Start)
	if err != nil {
		return 0, -1, err
	}
	end, err := resolve(frame.End)
	if err != nil {
		return 0, -1, err
	}
	if start < 0 {
		start = 0
	}
	if end > n-1 {
		end = n - 1
	}
	if start > end {
		return 0, -1, nil
	}
	return start, end, nil
}

// ---- expression evaluation --------------------------------------------------

func evalX(e xexpr, c *rowCtx, env *evalEnv) (Value, error) {
	switch x := e.(type) {
	case *litExpr:
		return x.V, nil
	case *paramExpr:
		if x.I < 0 || x.I >= len(env.args) {
			return NullValue(), fmt.Errorf("parameter $%d out of range", x.I+1)
		}
		return ValueFromAny(env.args[x.I])
	case *colExpr:
		if strings.HasPrefix(x.Name, "@@") {
			if env.db != nil {
				if v, ok := env.db.systemVariable(x.Name); ok {
					return v, nil
				}
			}
			return NullValue(), wrapError(ErrorNotFound, ErrNotFound, "unknown variable %q", x.Name)
		}
		if strings.HasPrefix(x.Name, "$.") {
			base, ok := c.get(x.Table, "$")
			if !ok || base.IsNull() {
				return NullValue(), nil
			}
			if node, isNode := jsonbNode(base); isNode {
				segs, err := jsonPathSegments(x.Name)
				if err != nil {
					return NullValue(), err
				}
				if found, ok := nodeFollowPath(node, segs); ok {
					return jsonNodeScalarValue(found), nil
				}
				return NullValue(), nil
			}
			v, err := jsonPathValue(base.S, strings.Split(strings.TrimPrefix(x.Name, "$."), "."))
			if err != nil {
				return NullValue(), err
			}
			return v, nil
		}
		v, ok := c.get(x.Table, x.Name)
		if !ok {
			return NullValue(), wrapError(ErrorNotFound, ErrNotFound, "unknown column %q", x.Name)
		}
		return v, nil
	case *unaryExpr:
		v, err := evalX(x.E, c, env)
		if err != nil {
			return NullValue(), err
		}
		if x.Op == "NOT" {
			if v.IsNull() {
				return NullValue(), nil
			}
			return BoolValue(!truthy(v)), nil
		}
		if x.Op == "-" {
			if v.Kind == TypeDouble || v.Kind == TypeReal {
				return FloatValue(-valueNumber(v)), nil
			}
			return IntValue(-int64(valueNumber(v))), nil
		}
		return v, nil
	case *binaryExpr:
		return evalBinary(x, c, env)
	case *castExpr:
		v, err := evalX(x.E, c, env)
		if err != nil {
			return NullValue(), err
		}
		if env.db != nil {
			return env.db.castExplicitInLocation(v, x.T)
		}
		return v.CastExplicit(x.T)
	case *arrayExpr:
		items := make([]Value, len(x.Items))
		for i, it := range x.Items {
			v, err := evalX(it, c, env)
			if err != nil {
				return NullValue(), err
			}
			items[i] = v
		}
		return inferArrayValue(items)
	case *caseExpr:
		for _, w := range x.Whens {
			v, err := evalX(w[0], c, env)
			if err != nil {
				return NullValue(), err
			}
			if truthy(v) {
				return evalX(w[1], c, env)
			}
		}
		if x.Else != nil {
			return evalX(x.Else, c, env)
		}
		return NullValue(), nil
	case *inExpr:
		v, err := evalX(x.E, c, env)
		if err != nil {
			return NullValue(), err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		sawNull := false
		for _, item := range x.List {
			other, err := evalX(item, c, env)
			if err != nil {
				return NullValue(), err
			}
			if other.IsNull() {
				sawNull = true
				continue
			}
			if equalValues(v, other) {
				return BoolValue(!x.Not), nil
			}
		}
		if sawNull {
			return NullValue(), nil
		}
		return BoolValue(x.Not), nil
	case *betweenExpr:
		v, err := evalX(x.E, c, env)
		if err != nil {
			return NullValue(), err
		}
		lo, err := evalX(x.Lo, c, env)
		if err != nil {
			return NullValue(), err
		}
		hi, err := evalX(x.Hi, c, env)
		if err != nil {
			return NullValue(), err
		}
		if v.IsNull() || lo.IsNull() || hi.IsNull() {
			return NullValue(), nil
		}
		ok := compareValues(v, lo) >= 0 && compareValues(v, hi) <= 0
		return BoolValue(ok != x.Not), nil
	case *isNullExpr:
		v, err := evalX(x.E, c, env)
		if err != nil {
			return NullValue(), err
		}
		return BoolValue(v.IsNull() != x.Not), nil
	case *isBoolExpr:
		v, err := evalX(x.E, c, env)
		if err != nil {
			return NullValue(), err
		}
		if v.IsNull() {
			return BoolValue(x.Not), nil
		}
		matched := v.Kind == TypeBoolean && (v.I != 0) == x.Value
		return BoolValue(matched != x.Not), nil
	case *likeExpr:
		v, err := evalX(x.E, c, env)
		if err != nil {
			return NullValue(), err
		}
		pat, err := evalX(x.Pattern, c, env)
		if err != nil {
			return NullValue(), err
		}
		if v.IsNull() || pat.IsNull() {
			return NullValue(), nil
		}
		s, pattern := v.String(), pat.String()
		if x.I {
			s, pattern = strings.ToLower(s), strings.ToLower(pattern)
		}
		ok := likeMatch(s, pattern)
		return BoolValue(ok != x.Not), nil
	case *matchExpr:
		v, err := evalX(x.E, c, env)
		if err != nil {
			return NullValue(), err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		return BoolValue(x.Re.MatchString(v.String()) != x.Not), nil
	case *prefixExpr:
		v, err := evalX(x.E, c, env)
		if err != nil {
			return NullValue(), err
		}
		pat, err := evalX(x.Pattern, c, env)
		if err != nil {
			return NullValue(), err
		}
		if v.IsNull() || pat.IsNull() {
			return NullValue(), nil
		}
		s, prefix := v.String(), pat.String()
		ok := strings.HasPrefix(s, prefix)
		if x.Suffix {
			ok = strings.HasSuffix(s, prefix)
		}
		return BoolValue(ok != x.Not), nil
	case *funcExpr:
		if x.Over != nil && env.window != nil {
			if vals := env.window.values[x]; vals != nil && c.winRow >= 0 && c.winRow < len(vals) {
				return vals[c.winRow], nil
			}
			return NullValue(), fmt.Errorf("window function was not evaluated")
		}
		return env.db.evalFunc(x, c, env)
	default:
		return NullValue(), fmt.Errorf("unsupported expression")
	}
}

func evalBinary(x *binaryExpr, c *rowCtx, env *evalEnv) (Value, error) {
	if x.Op == "AND" {
		l, err := evalX(x.L, c, env)
		if err != nil {
			return NullValue(), err
		}
		if !truthy(l) {
			return BoolValue(false), nil
		}
		r, err := evalX(x.R, c, env)
		if err != nil {
			return NullValue(), err
		}
		return BoolValue(truthy(r)), nil
	}
	if x.Op == "OR" {
		l, err := evalX(x.L, c, env)
		if err != nil {
			return NullValue(), err
		}
		if truthy(l) {
			return BoolValue(true), nil
		}
		r, err := evalX(x.R, c, env)
		if err != nil {
			return NullValue(), err
		}
		return BoolValue(truthy(r)), nil
	}
	l, err := evalX(x.L, c, env)
	if err != nil {
		return NullValue(), err
	}
	r, err := evalX(x.R, c, env)
	if err != nil {
		return NullValue(), err
	}
	if l.IsNull() || r.IsNull() {
		switch x.Op {
		case "=", "<>", "!=", "<", ">", "<=", ">=":
			return NullValue(), nil
		}
	}
	switch x.Op {
	case "=":
		return BoolValue(equalValues(l, r)), nil
	case "<>", "!=":
		return BoolValue(!equalValues(l, r)), nil
	case "<", ">", "<=", ">=":
		cmp := compareValues(l, r)
		switch x.Op {
		case "<":
			return BoolValue(cmp < 0), nil
		case ">":
			return BoolValue(cmp > 0), nil
		case "<=":
			return BoolValue(cmp <= 0), nil
		default:
			return BoolValue(cmp >= 0), nil
		}
	case "+", "-", "*", "/", "%", "||":
		return arithmetic(x.Op, l, r)
	}
	return NullValue(), fmt.Errorf("unsupported operator %q", x.Op)
}

func arithmetic(op string, l, r Value) (Value, error) {
	if op == "||" {
		return StringValue(l.String() + r.String()), nil
	}
	if l.IsNull() || r.IsNull() {
		return NullValue(), nil
	}
	if l.Kind == TypeNumeric || r.Kind == TypeNumeric {
		switch op {
		case "+", "-", "*", "/":
			return numericArithmetic(op, l, r)
		}
	}
	if isIntegerKind(l.Kind) && isIntegerKind(r.Kind) {
		li, ri := l.I, r.I
		switch op {
		case "+":
			return IntValue(li + ri), nil
		case "-":
			return IntValue(li - ri), nil
		case "*":
			return IntValue(li * ri), nil
		case "/":
			if ri == 0 {
				return NullValue(), nil
			}
			return IntValue(li / ri), nil
		case "%":
			if ri == 0 {
				return NullValue(), nil
			}
			return IntValue(li % ri), nil
		}
	}
	lf, rf := valueNumber(l), valueNumber(r)
	switch op {
	case "+":
		return numericResult(l, r, lf+rf), nil
	case "-":
		return numericResult(l, r, lf-rf), nil
	case "*":
		return numericResult(l, r, lf*rf), nil
	case "/":
		if rf == 0 {
			return NullValue(), nil
		}
		if isFloatKind(l.Kind) || isFloatKind(r.Kind) {
			return FloatValue(lf / rf), nil
		}
		return IntValue(int64(lf / rf)), nil
	case "%":
		if int64(rf) == 0 {
			return NullValue(), nil
		}
		return IntValue(int64(lf) % int64(rf)), nil
	}
	return NullValue(), fmt.Errorf("unsupported arithmetic operator %q", op)
}

func numericResult(l, r Value, f float64) Value {
	if isFloatKind(l.Kind) || isFloatKind(r.Kind) {
		return FloatValue(f)
	}
	return IntValue(int64(f))
}

func isFloatKind(t Type) bool {
	return t == TypeReal || t == TypeDouble || t == TypeNumeric
}

func valueNumber(v Value) float64 {
	if v.IsNull() {
		return 0
	}
	if v.Kind == TypeNumeric {
		return numericFloat(v)
	}
	if isFloatKind(v.Kind) {
		return v.F
	}
	if v.Kind == TypeBoolean {
		if v.I != 0 {
			return 1
		}
		return 0
	}
	return float64(v.I)
}

func truthy(v Value) bool {
	if v.IsNull() {
		return false
	}
	if v.Kind == TypeBoolean {
		return v.I != 0
	}
	if isNumericKind(v.Kind) {
		return valueNumber(v) != 0
	}
	return v.S != ""
}

func likeMatch(s, pattern string) bool {
	// SQL LIKE is anchored at both ends: % matches any run of characters and
	// _ matches exactly one character. The previous conversion to shell-style
	// globs made a trailing % unanchored, so 'a%' also matched 'beta'.
	runes, pat := []rune(s), []rune(pattern)
	si, pi := 0, 0
	star, retry := -1, 0
	for si < len(runes) {
		switch {
		case pi < len(pat) && pat[pi] == '_':
			pi++
			si++
		case pi < len(pat) && pat[pi] == runes[si]:
			pi++
			si++
		case pi < len(pat) && pat[pi] == '%':
			star = pi
			pi++
			retry = si
		case star >= 0:
			pi = star + 1
			retry++
			si = retry
		default:
			return false
		}
	}
	for pi < len(pat) && pat[pi] == '%' {
		pi++
	}
	return pi == len(pat)
}

// ---- sequences --------------------------------------------------------------

func (d *DB) nextVal(name string) (Value, error) {
	name = strings.ToLower(name)
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sequences[name]
	if s == nil {
		s = &Sequence{Name: name, StartWith: 1, CurrentVal: 1, IncrementBy: 1,
			MinVal: 1, MaxVal: math.MaxInt64}
		d.sequences[name] = s
	}
	var v int64
	if !s.IsCalled {
		v = s.CurrentVal
		s.IsCalled = true
	} else {
		s.CurrentVal += s.IncrementBy
		if s.CurrentVal > s.MaxVal {
			if !s.IsCycle {
				return NullValue(), fmt.Errorf("sequence %q exceeded maximum value", name)
			}
			s.CurrentVal = s.MinVal
		}
		v = s.CurrentVal
	}
	return IntValue(v), nil
}

func (d *DB) currVal(name string) (Value, error) {
	d.mu.RLock()
	s := d.sequences[strings.ToLower(name)]
	d.mu.RUnlock()
	if s == nil {
		return NullValue(), wrapError(ErrorNotFound, ErrNotFound, "sequence %q does not exist", name)
	}
	return IntValue(s.CurrentVal), nil
}

func (d *DB) advanceSeqAtLeast(name string, v int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s := d.sequences[strings.ToLower(name)]; s != nil {
		if !s.IsCalled || v >= s.CurrentVal {
			s.CurrentVal = v
			s.IsCalled = true
		}
	}
}

func (d *DB) nextValRange(name string, count int64) (Value, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sequences[strings.ToLower(name)]
	if s == nil {
		s = &Sequence{Name: strings.ToLower(name), StartWith: 1, CurrentVal: 1,
			IncrementBy: 1, MinVal: 1, MaxVal: math.MaxInt64}
		d.sequences[strings.ToLower(name)] = s
	}
	if count <= 0 {
		return NullValue(), fmt.Errorf("range count must be positive")
	}
	start := s.CurrentVal
	if s.IsCalled {
		start += s.IncrementBy
	}
	s.IsCalled = true
	end := start + (count-1)*s.IncrementBy
	s.CurrentVal = end
	return Value{Kind: TypeArray, Extra: []Value{IntValue(start), IntValue(end)}}, nil
}

func (d *DB) evalFunc(x *funcExpr, c *rowCtx, env *evalEnv) (Value, error) {
	name := strings.ToLower(x.Name)
	if x.Over == nil && isAggregate(name) {
		return d.evalAggregate(name, x, c, env)
	}
	if _, ok := d.lookupHostFunction(name); ok {
		args := make([]Value, 0, len(x.Args))
		for _, a := range x.Args {
			v, err := evalX(a, c, env)
			if err != nil {
				return NullValue(), err
			}
			args = append(args, v)
		}
		return d.callHostFunction(name, args, env)
	}
	switch name {
	case "passwd":
		if len(x.Args) != 1 {
			return NullValue(), fmt.Errorf("PASSWD requires one argument")
		}
		if env.constCache != nil {
			if v, ok := env.constCache[x]; ok {
				return v, nil
			}
		}
		v, err := evalX(x.Args[0], c, env)
		if err != nil {
			return NullValue(), err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		out := env.db.passwdValue(asString(v))
		if _, literal := x.Args[0].(*litExpr); literal {
			if env.constCache == nil {
				env.constCache = make(map[*funcExpr]Value)
			}
			env.constCache[x] = out
		}
		return out, nil
	case "nextval", "currval", "nextval_range":
		args := make([]Value, 0, len(x.Args))
		for _, a := range x.Args {
			v, err := evalX(a, c, env)
			if err != nil {
				return NullValue(), err
			}
			args = append(args, v)
		}
		if len(args) < 1 {
			return NullValue(), fmt.Errorf("%s requires an argument", name)
		}
		switch name {
		case "nextval":
			return d.nextVal(args[0].String())
		case "currval":
			return d.currVal(args[0].String())
		default:
			count := int64(1)
			if len(args) > 1 {
				count = int64(valueNumber(args[1]))
			}
			return d.nextValRange(args[0].String(), count)
		}
	}
	args := make([]Value, 0, len(x.Args))
	for _, a := range x.Args {
		v, err := evalX(a, c, env)
		if err != nil {
			return NullValue(), err
		}
		args = append(args, v)
	}
	return d.callFunction(name, args)
}

func (d *DB) evalAggregate(name string, x *funcExpr, c *rowCtx, env *evalEnv) (Value, error) {
	if env.agg == nil || !env.agg.visible {
		return NullValue(), nil
	}
	if env.agg.empty {
		// COUNT over zero rows is 0; every other aggregate is NULL. Never
		// evaluate the argument against the synthetic row: it has no columns.
		if name == "count" {
			return IntValue(0), nil
		}
		if name == "total" {
			return FloatValue(0), nil
		}
		return NullValue(), nil
	}
	if name == "count" && x.Star {
		return IntValue(int64(len(env.agg.rows))), nil
	}
	var arg xexpr
	if len(x.Args) > 0 {
		arg = x.Args[0]
	} else {
		arg = &litExpr{V: IntValue(1)}
	}
	seen := map[string]bool{}
	var sum float64
	var intSum int64
	intOnly := true
	intOverflow := false
	count := 0
	var min, max Value
	for _, row := range env.agg.rows {
		v, err := evalX(arg, row, env)
		if err != nil {
			return NullValue(), err
		}
		if v.IsNull() {
			continue
		}
		if x.Distinct {
			key := v.String()
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		if count == 0 {
			min, max = v, v
		} else {
			if compareValues(v, min) < 0 {
				min = v
			}
			if compareValues(v, max) > 0 {
				max = v
			}
		}
		switch v.Kind {
		case TypeBoolean, TypeSmallInt, TypeInteger, TypeBigInt:
			if intOnly {
				if (v.I > 0 && intSum > math.MaxInt64-v.I) || (v.I < 0 && intSum < math.MinInt64-v.I) {
					intOverflow = true
					intOnly = false
				} else {
					intSum += v.I
				}
			}
		default:
			intOnly = false
		}
		sum += valueNumber(v)
		count++
	}
	switch name {
	case "count":
		return IntValue(int64(count)), nil
	case "sum":
		if count == 0 {
			return NullValue(), nil
		}
		if intOverflow {
			return NullValue(), fmt.Errorf("integer overflow in sum()")
		}
		if intOnly {
			return IntValue(intSum), nil
		}
		return FloatValue(sum), nil
	case "avg":
		if count == 0 {
			return NullValue(), nil
		}
		return FloatValue(sum / float64(count)), nil
	case "min":
		return min, nil
	case "max":
		return max, nil
	case "total":
		return FloatValue(sum), nil
	}
	return NullValue(), nil
}

func flattenGroups(groups [][]string) []string {
	var out []string
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

// combineLateralJSON evaluates a JSON_TABLE once per left row (correlated
// source such as c.$), then applies the join's ON/LEFT semantics.
func (d *DB) combineLateralJSON(left []*rowCtx, ref xtable, args []any, tx *Tx) ([]*rowCtx, error) {
	env := &evalEnv{db: d, args: args, tx: tx}
	alias := ref.Alias
	if alias == "" {
		alias = "json_table"
	}
	out := make([]*rowCtx, 0, len(left))
	for _, l := range left {
		jt, err := d.jsonTableRows(ref.JSON, args, ref.Alias, l)
		if err != nil {
			return nil, err
		}
		matched := 0
		for _, r := range jt.rows {
			c := mergeRows(l, r)
			if ref.On != nil {
				v, err := evalX(ref.On, c, env)
				if err != nil {
					return nil, err
				}
				if !truthy(v) {
					continue
				}
			}
			out = append(out, c)
			matched++
		}
		if matched == 0 && (ref.Join == "LEFT" || ref.Join == "FULL") {
			nulls := make(Row, len(jt.cols))
			for i := range nulls {
				nulls[i] = TypedNull(jt.cols[i].Type)
			}
			names := columnNames(jt.cols)
			right := &rowCtx{values: nulls, names: names, scopes: map[string]int{alias: 0}}
			out = append(out, mergeRows(l, right))
		}
	}
	return out, nil
}
