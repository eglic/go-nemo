// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

const dumpBatchRows = 128

func runDump(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dump", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ddl := fs.Bool("ddl", false, "dump schema DDL")
	data := fs.Bool("data", false, "dump table data")
	table := fs.String("table", "", "table for --data")
	format := fs.String("format", "sql", "data format: sql or csv")
	outPath := fs.String("o", "-", "output file, or - for stdout")
	header := fs.Bool("header", false, "write CSV header")
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	if *ddl == *data {
		fmt.Fprintln(stderr, "dump: choose exactly one of --ddl or --data")
		return exitUsage
	}
	dbArg := fs.Arg(0)
	if dbArg == "" {
		fmt.Fprintln(stderr, "dump: database argument is required")
		return exitUsage
	}
	if *data && *table == "" {
		fmt.Fprintln(stderr, "dump: --data requires --table")
		return exitUsage
	}
	db, err := openDB(dbArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer db.Close()

	out := stdout
	var file *os.File
	if *outPath != "" && *outPath != "-" {
		file, err = os.Create(*outPath)
		if err != nil {
			printError(stderr, err)
			return exitError
		}
		defer file.Close()
		out = file
	}

	if *ddl {
		if err := writeSpacesDDL(db, out); err != nil {
			printError(stderr, err)
			return exitError
		}
		cat, err := db.Catalog(ctx)
		if err != nil {
			printError(stderr, err)
			return exitError
		}
		if err := writeDDL(out, cat, ""); err != nil {
			printError(stderr, err)
			return exitError
		}
		if err := writeJSONDDL(ctx, db, out, ""); err != nil {
			printError(stderr, err)
			return exitError
		}
		if err := writeFIFODDL(ctx, db, out); err != nil {
			printError(stderr, err)
			return exitError
		}
		if err := writeLogDDL(ctx, db, out); err != nil {
			printError(stderr, err)
			return exitError
		}
		if err := writeKVDDL(db, out, ""); err != nil {
			printError(stderr, err)
			return exitError
		}
		return exitOK
	}

	if def, ok := findKVDef(db, *table); ok {
		if strings.EqualFold(*format, "sql") {
			if err := writeKVDataSQL(db, def, out); err != nil {
				printError(stderr, err)
				return exitError
			}
		} else if strings.EqualFold(*format, "csv") {
			if err := writeKVDataCSV(db, def, *header, out); err != nil {
				printError(stderr, err)
				return exitError
			}
		} else {
			fmt.Fprintf(stderr, "dump: unsupported format %q\n", *format)
			return exitUsage
		}
		return exitOK
	}
	if strings.EqualFold(*format, "sql") {
		fifoQueues, err := db.FIFOQueues()
		if err != nil {
			printError(stderr, err)
			return exitError
		}
		for _, q := range fifoQueues {
			if strings.EqualFold(q.Name, *table) {
				if err := writeFIFODataSQL(ctx, db, q, out); err != nil {
					printError(stderr, err)
					return exitError
				}
				return exitOK
			}
		}
		jsonCols, err := db.JSONCollections()
		if err != nil {
			printError(stderr, err)
			return exitError
		}
		for _, c := range jsonCols {
			if strings.EqualFold(c.Name, *table) {
				if err := writeJSONDataSQL(ctx, db, c.Name, out); err != nil {
					printError(stderr, err)
					return exitError
				}
				return exitOK
			}
		}
	}
	logTables, err := db.LogTables()
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	for _, l := range logTables {
		if strings.EqualFold(l.Name, *table) || strings.EqualFold(baseTableName(l.Name), *table) {
			if strings.EqualFold(*format, "sql") {
				err = writeLogDataSQL(ctx, db, l, out)
			} else if strings.EqualFold(*format, "csv") {
				err = writeLogDataCSV(ctx, db, l, *header, out)
			} else {
				err = fmt.Errorf("unsupported format %q", *format)
			}
			if err != nil {
				printError(stderr, err)
				return exitError
			}
			return exitOK
		}
	}
	switch strings.ToLower(*format) {
	case "sql":
		err = writeDataSQL(ctx, db, *table, out)
	case "csv":
		err = writeDataCSV(ctx, db, *table, *header, out)
	default:
		fmt.Fprintf(stderr, "dump: unsupported format %q\n", *format)
		return exitUsage
	}
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	return exitOK
}

func writeDDL(w io.Writer, cat engine.Catalog, onlyTable string) error {
	externalSchemas := make(map[string]bool, len(cat.ExternalSchemas))
	for _, name := range cat.ExternalSchemas {
		externalSchemas[name] = true
	}
	if onlyTable == "" {
		for _, e := range cat.Enums {
			fmt.Fprintln(w, enumDDL(e))
		}
		for _, name := range cat.Schemas {
			if name == "main" || name == "" || externalSchemas[name] {
				continue
			}
			fmt.Fprintf(w, "CREATE SCHEMA IF NOT EXISTS %s;\n", name)
		}
		for _, s := range cat.Sequences {
			fmt.Fprintln(w, sequenceDDL(s))
		}
	}
	for _, t := range cat.Tables {
		if t.External {
			continue
		}
		if onlyTable != "" && !strings.EqualFold(t.Name, onlyTable) {
			continue
		}
		fmt.Fprintln(w, tableDDL(t))
	}
	for _, idx := range cat.Indexes {
		if strings.HasPrefix(idx.Name, "__nemo_unique__") {
			continue
		}
		if onlyTable != "" && !strings.EqualFold(idx.Table, onlyTable) {
			continue
		}
		unique := ""
		if idx.Unique {
			unique = "UNIQUE "
		}
		fmt.Fprintf(w, "CREATE %sINDEX %s ON %s(%s);\n", unique, idx.Name, idx.Table, strings.Join(idx.Columns, ","))
	}
	if onlyTable == "" {
		views := make([]string, 0, len(cat.Views))
		for name := range cat.Views {
			views = append(views, name)
		}
		sort.Strings(views)
		for _, name := range views {
			sqlText := strings.TrimSpace(cat.Views[name])
			sqlText = strings.TrimSuffix(sqlText, ";")
			fmt.Fprintf(w, "CREATE VIEW %s AS %s;\n", name, sqlText)
		}
	}
	return nil
}

func tableDDL(t engine.TableInfo) string {
	var cols []string
	for _, c := range t.Columns {
		typ := c.Type
		if strings.EqualFold(typ, "ENUM") && c.EnumName != "" {
			typ = c.EnumName
		}
		if strings.EqualFold(typ, "ARRAY") {
			elem := c.ElemType
			if strings.EqualFold(elem, "ENUM") && c.EnumName != "" {
				elem = c.EnumName
			}
			typ = fmt.Sprintf("ARRAY(%s,%d)", elem, c.Length)
		} else if c.Length > 0 && (strings.EqualFold(typ, "VARCHAR") || strings.EqualFold(typ, "CHAR")) {
			typ = fmt.Sprintf("%s(%d)", typ, c.Length)
		}
		parts := []string{c.Name, typ}
		if c.PrimaryKey {
			parts = append(parts, "PRIMARY KEY")
		} else if c.Unique {
			parts = append(parts, "UNIQUE")
		}
		if !c.Nullable && !c.PrimaryKey {
			parts = append(parts, "NOT NULL")
		}
		if c.AutoIncrement {
			parts = append(parts, "AUTOINCREMENT")
		}
		if c.HasDefault {
			parts = append(parts, "DEFAULT", defaultLiteral(c.Type, c.Default))
		}
		if c.CaseMode != "" {
			parts = append(parts, strings.ToUpper(c.CaseMode))
		}
		if c.Comment != "" {
			parts = append(parts, "COMMENT", quoteSQL(c.Comment))
		}
		cols = append(cols, strings.Join(parts, " "))
	}
	if len(t.PrimaryKey) > 0 {
		cols = append(cols, "PRIMARY KEY ("+strings.Join(t.PrimaryKey, ", ")+")")
	}
	for _, g := range t.UniqueGroups {
		cols = append(cols, "UNIQUE ("+strings.Join(g, ", ")+")")
	}
	comment := ""
	if t.Comment != "" {
		comment = " COMMENT=" + quoteSQL(t.Comment)
	}
	space := ""
	if !t.External && t.Space != "" && t.Space != "main" {
		space = " IN NEMO SPACE " + t.Space
	}
	return fmt.Sprintf("CREATE TABLE %s (\n  %s\n)%s%s;", t.Name, strings.Join(cols, ",\n  "), comment, space)
}

func sequenceDDL(s engine.SequenceInfo) string {
	out := fmt.Sprintf("CREATE SEQUENCE %s START WITH %d INCREMENT BY %d MINVALUE %d MAXVALUE %d",
		s.Name, s.StartWith, s.IncrementBy, s.MinVal, s.MaxVal)
	if s.IsCycle {
		out += " CYCLE"
	}
	return out + ";"
}

func defaultLiteral(typ, value string) string {
	if strings.EqualFold(value, "NULL") {
		return "NULL"
	}
	switch strings.ToUpper(typ) {
	case "BOOLEAN", "SMALLINT", "INTEGER", "BIGINT", "REAL", "DOUBLE", "NUMERIC",
		"DATE", "TIME", "TIMESTAMP", "TIMESTAMPTZ":
		if _, err := strconv.ParseFloat(value, 64); err == nil {
			return value
		}
	}
	return quoteSQL(value)
}

func writeDataSQL(ctx context.Context, db *engine.DB, table string, w io.Writer) error {
	sc, err := db.Scan(ctx, table)
	if err != nil {
		return err
	}
	defer sc.Close()
	fmt.Fprintln(w, "BEGIN;")
	var batch []string
	flush := func() {
		if len(batch) == 0 {
			return
		}
		fmt.Fprintf(w, "INSERT INTO %s VALUES %s;\n", table, strings.Join(batch, ",\n  "))
		batch = batch[:0]
	}
	for {
		row, err := sc.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		vals := make([]string, len(row))
		for i, v := range row {
			vals[i] = sqlLiteral(v)
		}
		batch = append(batch, "("+strings.Join(vals, ", ")+")")
		if len(batch) >= dumpBatchRows {
			flush()
		}
	}
	flush()
	return nil
}

func writeDataCSV(ctx context.Context, db *engine.DB, table string, header bool, w io.Writer) error {
	sc, err := db.Scan(ctx, table)
	if err != nil {
		return err
	}
	defer sc.Close()
	cw := csv.NewWriter(w)
	defer cw.Flush()
	cols := sc.Columns()
	if header {
		if err := cw.Write(cols); err != nil {
			return err
		}
	}
	for {
		row, err := sc.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = csvCell(v)
		}
		if err := cw.Write(cells); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func csvCell(v engine.Value) string {
	if v.IsNull() {
		return `\N`
	}
	return v.String()
}

func sqlLiteral(v engine.Value) string {
	if v.IsNull() {
		return "NULL"
	}
	switch v.Kind {
	case engine.TypeBoolean:
		if v.I != 0 {
			return "TRUE"
		}
		return "FALSE"
	case engine.TypeSmallInt, engine.TypeInteger, engine.TypeBigInt,
		engine.TypeDate, engine.TypeTime, engine.TypeTimestamp, engine.TypeTimestampTZ:
		return strconv.FormatInt(v.I, 10)
	case engine.TypeReal, engine.TypeDouble:
		return strconv.FormatFloat(v.F, 'g', -1, 64)
	case engine.TypeNumeric:
		return v.String()
	case engine.TypeBytea, engine.TypeUUID:
		return quoteSQL(v.String())
	default:
		return quoteSQL(v.String())
	}
}

func quoteSQL(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func quoteList(v []string) string {
	parts := make([]string, len(v))
	for i, s := range v {
		parts[i] = quoteSQL(s)
	}
	return strings.Join(parts, ", ")
}

func enumDDL(e engine.EnumInfo) string {
	values := make([]string, len(e.Values))
	hasDetail := e.CaseMode != "" || e.Comment != ""
	for i, v := range e.Values {
		values[i] = v.Value
		if v.Comment != "" {
			hasDetail = true
		}
	}
	if !hasDetail {
		return fmt.Sprintf("CREATE TYPE %s AS ENUM (%s);", e.Name, quoteList(values))
	}
	lines := make([]string, len(e.Values))
	for i, v := range e.Values {
		part := "CASE " + quoteSQL(v.Value)
		if v.Comment != "" {
			part += " COMMENT " + quoteSQL(v.Comment)
		}
		lines[i] = part
	}
	out := fmt.Sprintf("CREATE TYPE %s AS ENUM (\n    %s\n)", e.Name, strings.Join(lines, ",\n    "))
	if e.CaseMode != "" {
		out += " " + strings.ToUpper(e.CaseMode)
	}
	if e.Comment != "" {
		out += " COMMENT " + quoteSQL(e.Comment)
	}
	return out + ";"
}

// jsonTableDDL renders a JSON collection prototype back to DDL.
func jsonTableDDL(c engine.JSONCollectionInfo) string {
	fields := make([]string, 0, len(c.Def.Fields))
	for _, f := range c.Def.Fields {
		fields = append(fields, jsonFieldDDL(f, "  "))
	}
	out := "CREATE JSON TABLE " + c.Name + " PROTOTYPE {\n" + strings.Join(fields, ",\n") + "\n}"
	if c.Def.AllowExtra {
		out += " ALLOW EXTRA"
	}
	if c.Space != "" && c.Space != "main" {
		out += " IN JSON SPACE " + c.Space
	}
	if c.Def.Comment != "" {
		out += " COMMENT " + quoteSQL(c.Def.Comment)
	}
	return out + ";"
}

func jsonFieldDDL(f engine.JSONFieldDef, indent string) string {
	var b strings.Builder
	b.WriteString(indent)
	b.WriteString(f.Name)
	b.WriteString(": ")
	childIndent := indent + "  "
	if f.ObjectArray || len(f.Children) > 0 {
		if f.ObjectArray {
			b.WriteString("OBJECT ARRAY {")
		} else {
			b.WriteString("{")
		}
		children := make([]string, 0, len(f.Children))
		for _, child := range f.Children {
			children = append(children, jsonFieldDDL(child, childIndent))
		}
		if len(children) > 0 {
			b.WriteString("\n")
			b.WriteString(strings.Join(children, ",\n"))
			b.WriteString("\n")
			b.WriteString(indent)
		}
		b.WriteString("}")
	} else {
		typ := f.Spec
		if typ == "" {
			typ = f.Type.Name()
			if f.Type == engine.TypeEnum && f.EnumName != "" {
				typ = f.EnumName
			}
		}
		b.WriteString(typ)
	}
	if f.Required {
		b.WriteString(" REQUIRED")
	}
	if f.Key {
		b.WriteString(" PRIMARY KEY")
	}
	if f.HasDefault {
		b.WriteString(" DEFAULT ")
		b.WriteString(sqlLiteral(f.Default))
	}
	if f.Comment != "" {
		b.WriteString(" COMMENT ")
		b.WriteString(quoteSQL(f.Comment))
	}
	return b.String()
}

func writeJSONDDL(ctx context.Context, db *engine.DB, w io.Writer, onlyTable string) error {
	cols, err := db.JSONCollections()
	if err != nil {
		return err
	}
	for _, c := range cols {
		if onlyTable != "" && !strings.EqualFold(c.Name, onlyTable) {
			continue
		}
		fmt.Fprintln(w, jsonTableDDL(c))
		for _, idx := range c.Indexes {
			if strings.HasPrefix(idx.Name, "__json_key__") {
				continue
			}
			fmt.Fprintf(w, "CREATE INDEX %s ON %s (%s);\n", idx.Name, c.Name, idx.Path)
		}
	}
	return nil
}

// writeJSONDataSQL dumps JSON documents as `INSERT INTO <table> ($) VALUES (...)`.
func writeJSONDataSQL(ctx context.Context, db *engine.DB, name string, w io.Writer) error {
	rs, err := db.Query(ctx, "SELECT $ FROM "+name, nil)
	if err != nil {
		return err
	}
	// JSON 集合不支持显式事务：逐条（批量 VALUES）自动提交。
	batch := make([]string, 0, dumpBatchRows)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		fmt.Fprintf(w, "INSERT INTO %s ($) VALUES %s;\n", name, strings.Join(batch, ",\n  "))
		batch = batch[:0]
	}
	for _, row := range rs.Rows {
		if len(row) == 0 || row[0].IsNull() {
			continue
		}
		batch = append(batch, "("+quoteSQL(row[0].String())+")")
		if len(batch) >= dumpBatchRows {
			flush()
		}
	}
	flush()
	return nil
}

func fifoDDLType(c engine.ColumnInfo) string {
	typ := c.Type
	if (strings.EqualFold(typ, "VARCHAR") || strings.EqualFold(typ, "CHAR")) && c.Length > 0 {
		typ = fmt.Sprintf("%s(%d)", typ, c.Length)
	}
	return typ
}

func fifoTableDDL(q engine.FIFOQueueInfo) string {
	cols := make([]string, 0, len(q.Columns))
	for _, c := range q.Columns {
		part := c.Name + " " + fifoDDLType(c)
		if !c.Nullable {
			part += " NOT NULL"
		}
		cols = append(cols, part)
	}
	space := ""
	if q.Space != "" && q.Space != "main" {
		space = " IN FIFO SPACE " + q.Space
	}
	return fmt.Sprintf("CREATE FIFO TABLE %s (\n  %s\n)%s CAPACITY %d DELAY %d LEASE %d RETRY %d FAIL_ACTION %s;",
		q.Name, strings.Join(cols, ",\n  "), space, q.Capacity, q.DelaySeconds, q.LeaseSeconds, q.Retry, q.FailAction)
}

func writeFIFODDL(ctx context.Context, db *engine.DB, w io.Writer) error {
	queues, err := db.FIFOQueues()
	if err != nil {
		return err
	}
	for _, q := range queues {
		fmt.Fprintln(w, fifoTableDDL(q))
	}
	return nil
}

// writeFIFODataSQL dumps queued rows; FIFO statements do not use explicit
// transactions, so rows are emitted as standalone multi-row INSERTs.
func writeFIFODataSQL(ctx context.Context, db *engine.DB, q engine.FIFOQueueInfo, w io.Writer) error {
	names := make([]string, len(q.Columns))
	for i, c := range q.Columns {
		names[i] = c.Name
	}
	rs, err := db.Query(ctx, "SELECT "+strings.Join(names, ", ")+" FROM "+q.Name, nil)
	if err != nil {
		return err
	}
	batch := make([]string, 0, dumpBatchRows)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		fmt.Fprintf(w, "INSERT INTO %s (%s) VALUES %s;\n", q.Name, strings.Join(names, ", "), strings.Join(batch, ",\n  "))
		batch = batch[:0]
	}
	for _, row := range rs.Rows {
		vals := make([]string, len(row))
		for i, v := range row {
			vals[i] = sqlLiteral(v)
		}
		batch = append(batch, "("+strings.Join(vals, ", ")+")")
		if len(batch) >= dumpBatchRows {
			flush()
		}
	}
	flush()
	return nil
}

func baseTableName(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i+1:]
	}
	return name
}

func logColumnDDL(c engine.Column) string {
	typ := c.Type.String()
	if c.Length > 0 && (strings.EqualFold(typ, "VARCHAR") || strings.EqualFold(typ, "CHAR")) {
		typ = fmt.Sprintf("%s(%d)", typ, c.Length)
	}
	return c.Name + " " + typ
}

func logTableDDL(l engine.LogTableInfo) string {
	cols := make([]string, len(l.Columns))
	for i, c := range l.Columns {
		cols[i] = logColumnDDL(c)
	}
	segment := ""
	if l.SegmentRows > 0 {
		segment = fmt.Sprintf(" SEGMENT %d", l.SegmentRows)
	}
	return fmt.Sprintf("CREATE LOG TABLE %s (\n  %s\n)%s;", l.Name, strings.Join(cols, ",\n  "), segment)
}

func writeLogDDL(ctx context.Context, db *engine.DB, w io.Writer) error {
	logs, err := db.LogTables()
	if err != nil {
		return err
	}
	for _, l := range logs {
		fmt.Fprintln(w, logTableDDL(l))
	}
	return nil
}

func logSelectColumns(l engine.LogTableInfo) string {
	cols := make([]string, len(l.Columns))
	for i, c := range l.Columns {
		cols[i] = c.Name
	}
	return strings.Join(cols, ", ")
}

func writeLogDataSQL(ctx context.Context, db *engine.DB, l engine.LogTableInfo, w io.Writer) error {
	rs, err := db.Query(ctx, "SELECT "+logSelectColumns(l)+" FROM "+l.Name+" ORDER BY __seq", nil)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "-- LOG dump keeps visible columns only; __timestamp/__seq are reassigned on load.\n")
	cols := make([]string, len(l.Columns))
	for i, c := range l.Columns {
		cols[i] = c.Name
	}
	var batch []string
	flush := func() {
		if len(batch) == 0 {
			return
		}
		fmt.Fprintf(w, "INSERT INTO %s (%s) VALUES %s;\n", l.Name, strings.Join(cols, ", "), strings.Join(batch, ",\n  "))
		batch = batch[:0]
	}
	for _, row := range rs.Rows {
		vals := make([]string, len(row))
		for i, v := range row {
			vals[i] = sqlLiteral(v)
		}
		batch = append(batch, "("+strings.Join(vals, ", ")+")")
		if len(batch) >= dumpBatchRows {
			flush()
		}
	}
	flush()
	return nil
}

func writeLogDataCSV(ctx context.Context, db *engine.DB, l engine.LogTableInfo, header bool, w io.Writer) error {
	rs, err := db.Query(ctx, "SELECT "+logSelectColumns(l)+" FROM "+l.Name+" ORDER BY __seq", nil)
	if err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	defer cw.Flush()
	if header {
		names := make([]string, len(l.Columns))
		for i, c := range l.Columns {
			names[i] = c.Name
		}
		if err := cw.Write(names); err != nil {
			return err
		}
	}
	for _, row := range rs.Rows {
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = csvCell(v)
		}
		if err := cw.Write(cells); err != nil {
			return err
		}
	}
	return nil
}

// writeSpacesDDL emits custom (non-builtin) spaces before schemas/tables so a
// dump can be replayed into an empty database.
func writeSpacesDDL(db *engine.DB, w io.Writer) error {
	for _, sp := range db.MasterSpaces() {
		if sp.Builtin || sp.Name == "" || sp.Name == "main" {
			continue
		}
		out := fmt.Sprintf("CREATE %s SPACE %s PAGE %d", strings.ToUpper(sp.Engine), sp.Name, sp.PageSize)
		if sp.Comment != "" {
			out += " COMMENT " + quoteSQL(sp.Comment)
		}
		fmt.Fprintln(w, out+";")
	}
	return nil
}

func writeKVDDL(db *engine.DB, w io.Writer, only string) error {
	for _, def := range db.KVTableDefs() {
		name := def.Name
		if def.Schema != "main" {
			name = def.Schema + "." + def.Name
		}
		if only != "" && !strings.EqualFold(name, only) && !strings.EqualFold(def.Name, only) {
			continue
		}
		cols := make([]string, 0, len(def.Columns))
		for _, c := range def.Columns {
			typ := c.Type.Name()
			if c.Type == engine.TypeText {
				typ = "TEXT"
			}
			if c.Type == engine.TypeBytea {
				typ = "BYTEA"
			}
			if c.Type == engine.TypeDict {
				typ = "DICT"
			}
			part := c.Name + " " + typ
			if !c.Nullable {
				part += " NOT NULL"
			}
			cols = append(cols, part)
		}
		fmt.Fprintf(w, "CREATE KV TABLE %s (%s);\n", name, strings.Join(cols, ", "))
	}
	return nil
}

func findKVDef(db *engine.DB, name string) (engine.KVTableDef, bool) {
	schema, bare := "main", strings.ToLower(name)
	if i := strings.IndexByte(bare, '.'); i > 0 {
		schema, bare = bare[:i], bare[i+1:]
	}
	for _, d := range db.KVTableDefs() {
		if d.Schema == schema && d.Name == bare {
			return d, true
		}
	}
	return engine.KVTableDef{}, false
}

func writeKVDataSQL(db *engine.DB, def engine.KVTableDef, w io.Writer) error {
	st, err := db.KVTableStore()
	if err != nil {
		return err
	}
	rows, err := st.Scan(def, "", 0)
	if err != nil {
		return err
	}
	name := def.Name
	if def.Schema != "main" {
		name = def.Schema + "." + def.Name
	}
	cols := []string{"__key"}
	for _, c := range def.Columns {
		cols = append(cols, c.Name)
	}
	cols = append(cols, "__ttl")
	for _, row := range rows {
		vals := []string{quoteSQL(row.Key)}
		for i, c := range def.Columns {
			vals = append(vals, kvSQLValue(row.Values[i], c.Type))
		}
		if row.ExpireAt == 0 {
			vals = append(vals, "NULL")
		} else {
			vals = append(vals, quoteSQL(time.Unix(0, row.ExpireAt).Format("2006-01-02 15:04:05")))
		}
		fmt.Fprintf(w, "INSERT INTO %s (%s) VALUES (%s);\n", name, strings.Join(cols, ", "), strings.Join(vals, ", "))
	}
	return nil
}

func writeKVDataCSV(db *engine.DB, def engine.KVTableDef, header bool, w io.Writer) error {
	st, err := db.KVTableStore()
	if err != nil {
		return err
	}
	rows, err := st.Scan(def, "", 0)
	if err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	cols := []string{"__key"}
	for _, c := range def.Columns {
		cols = append(cols, c.Name)
	}
	cols = append(cols, "__ttl")
	if header {
		_ = cw.Write(cols)
	}
	for _, row := range rows {
		cells := []string{row.Key}
		for _, v := range row.Values {
			cells = append(cells, csvCell(v))
		}
		if row.ExpireAt == 0 {
			cells = append(cells, "")
		} else {
			cells = append(cells, time.Unix(0, row.ExpireAt).Format("2006-01-02 15:04:05"))
		}
		_ = cw.Write(cells)
	}
	cw.Flush()
	return cw.Error()
}

func kvSQLValue(v engine.Value, typ engine.Type) string {
	if v.IsNull() {
		return "NULL"
	}
	if typ == engine.TypeDict {
		return kvDictSQL(v)
	}
	return sqlLiteral(v)
}

func kvDictSQL(v engine.Value) string {
	m, _ := v.Extra.(map[string]engine.Value)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := "NULL"
	for _, k := range keys {
		out = "dict_set(" + out + ", " + quoteSQL(k) + ", " + sqlLiteral(m[k]) + ")"
	}
	return out
}
