// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

func runLoad(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("load", flag.ContinueOnError)
	fs.SetOutput(stderr)
	table := fs.String("table", "", "target table")
	path := fs.String("csv", "", "CSV file path")
	header := fs.Bool("header", false, "first CSV row is a header")
	nullValue := fs.String("null", `\N`, "CSV cell value that means NULL")
	batch := fs.Int("batch", 500, "rows per InsertRows batch; <=0 means one batch")
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	dbArg := fs.Arg(0)
	if dbArg == "" || *table == "" || *path == "" {
		fmt.Fprintln(stderr, "load: <db> --table T --csv file are required")
		return exitUsage
	}
	db, err := openDBLocked(dbArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer db.Close()

	if def, ok := findKVDef(db, *table); ok {
		return loadKVCSV(db, def, *path, *header, *nullValue, stdout, stderr)
	}
	cat, err := db.Catalog(ctx)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	info := findTable(cat, *table)
	if info == nil {
		printError(stderr, fmt.Errorf("table %q does not exist", *table))
		return exitError
	}
	f, err := os.Open(*path)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	records, err := r.ReadAll()
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	if len(records) == 0 {
		fmt.Fprintln(stdout, "loaded 0 rows")
		return exitOK
	}

	cols := make([]string, len(info.Columns))
	for i, c := range info.Columns {
		cols[i] = c.Name
	}
	start := 0
	if *header {
		if len(records[0]) != len(cols) {
			printError(stderr, fmt.Errorf("header has %d columns, table has %d", len(records[0]), len(cols)))
			return exitError
		}
		order := make([]int, len(records[0]))
		for i, name := range records[0] {
			idx := -1
			for j, c := range info.Columns {
				if strings.EqualFold(c.Name, strings.TrimSpace(name)) {
					idx = j
					break
				}
			}
			if idx < 0 {
				printError(stderr, fmt.Errorf("unknown CSV column %q", name))
				return exitError
			}
			order[i] = idx
		}
		cols = cols[:0]
		for _, idx := range order {
			cols = append(cols, info.Columns[idx].Name)
		}
		start = 1
	}

	rows := make([]engine.Row, 0, len(records)-start)
	for line, rec := range records[start:] {
		if len(rec) != len(cols) {
			printError(stderr, fmt.Errorf("line %d: got %d fields, want %d", line+start+1, len(rec), len(cols)))
			return exitError
		}
		row := make(engine.Row, len(rec))
		for i, cell := range rec {
			if cell == *nullValue {
				row[i] = engine.NullValue()
				continue
			}
			row[i] = engine.StringValue(cell)
		}
		if *header {
			ordered := make(engine.Row, len(info.Columns))
			for i := range ordered {
				ordered[i] = engine.NullValue()
			}
			for i, idx := range orderForHeader(info, records[0]) {
				ordered[idx] = row[i]
			}
			row = ordered
			cols = allColumnNames(info)
		}
		rows = append(rows, row)
	}

	// TODO(cli): switch to a transaction-scoped InsertRows once the engine
	// exposes it, so multi-batch loads are atomic across batches.
	loaded := 0
	for start := 0; start < len(rows); {
		end := len(rows)
		if *batch > 0 && start+*batch < end {
			end = start + *batch
		}
		res, err := db.InsertRows(ctx, info.Name, cols, rows[start:end])
		if err != nil {
			printError(stderr, err)
			return exitError
		}
		loaded += int(res.RowsAffected)
		start = end
	}
	fmt.Fprintf(stdout, "loaded %d rows\n", loaded)
	return exitOK
}

func findTable(cat engine.Catalog, name string) *engine.TableInfo {
	for i := range cat.Tables {
		if strings.EqualFold(cat.Tables[i].Name, name) {
			return &cat.Tables[i]
		}
	}
	return nil
}

func allColumnNames(info *engine.TableInfo) []string {
	out := make([]string, len(info.Columns))
	for i, c := range info.Columns {
		out[i] = c.Name
	}
	return out
}

func orderForHeader(info *engine.TableInfo, header []string) []int {
	out := make([]int, len(header))
	for i, name := range header {
		for j, c := range info.Columns {
			if strings.EqualFold(c.Name, strings.TrimSpace(name)) {
				out[i] = j
				break
			}
		}
	}
	return out
}

func loadKVCSV(db *engine.DB, def engine.KVTableDef, path string, header bool, nullValue string, stdout, stderr io.Writer) int {
	f, err := os.Open(path)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	records, err := r.ReadAll()
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	if len(records) == 0 {
		fmt.Fprintln(stdout, "loaded 0 rows")
		return exitOK
	}
	type colRef struct {
		name string
		typ  engine.Type
	}
	cols := []colRef{{"__key", engine.TypeText}}
	for _, c := range def.Columns {
		cols = append(cols, colRef{c.Name, c.Type})
	}
	cols = append(cols, colRef{"__ttl", engine.TypeTimestamp})
	width := len(cols)
	order := make([]int, len(cols))
	for i := range order {
		order[i] = i
	}
	start := 0
	if header {
		width = len(records[0])
		order = make([]int, width)
		for i, name := range records[0] {
			idx := -1
			for j, c := range cols {
				if strings.EqualFold(c.name, strings.TrimSpace(name)) {
					idx = j
					break
				}
			}
			if idx < 0 {
				printError(stderr, fmt.Errorf("unknown CSV column %q", name))
				return exitError
			}
			order[i] = idx
		}
		start = 1
	}
	st, err := db.KVTableStore()
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	loaded := 0
	for line, rec := range records[start:] {
		if len(rec) != width {
			printError(stderr, fmt.Errorf("line %d: got %d fields, want %d", line+start+1, len(rec), width))
			return exitError
		}
		row := make(engine.Row, len(def.Columns))
		for i := range row {
			row[i] = engine.NullValue()
		}
		key := ""
		var expireAt int64
		for i, cell := range rec {
			c := cols[order[i]]
			if c.name == "__key" {
				key = cell
				continue
			}
			if c.name == "__ttl" {
				if cell != "" && cell != nullValue {
					t, err := time.ParseInLocation("2006-01-02 15:04:05", cell, time.Local)
					if err != nil {
						printError(stderr, fmt.Errorf("line %d: __ttl: %w", line+start+1, err))
						return exitError
					}
					expireAt = t.UnixNano()
				}
				continue
			}
			for j, col := range def.Columns {
				if col.Name != c.name {
					continue
				}
				if cell == nullValue || cell == "" {
					continue
				}
				v, err := parseKVText(col.Type, cell)
				if err != nil {
					printError(stderr, fmt.Errorf("line %d column %s: %w", line+start+1, col.Name, err))
					return exitError
				}
				row[j] = v
				break
			}
		}
		if err := st.Put(def, key, row, expireAt); err != nil {
			printError(stderr, err)
			return exitError
		}
		loaded++
	}
	fmt.Fprintf(stdout, "loaded %d rows\n", loaded)
	return exitOK
}

func parseKVText(t engine.Type, s string) (engine.Value, error) {
	switch t {
	case engine.TypeSmallInt, engine.TypeInteger, engine.TypeBigInt:
		n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err != nil {
			return engine.NullValue(), err
		}
		return engine.Value{Kind: t, I: n}, nil
	case engine.TypeReal, engine.TypeDouble:
		f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return engine.NullValue(), err
		}
		return engine.Value{Kind: t, F: f}, nil
	case engine.TypeBoolean:
		b, err := strconv.ParseBool(strings.TrimSpace(s))
		if err != nil {
			return engine.NullValue(), err
		}
		return engine.BoolValue(b), nil
	case engine.TypeBytea:
		return engine.BytesValue([]byte(s)), nil
	case engine.TypeDict:
		return engine.NullValue(), fmt.Errorf("DICT columns need __val or SQL insert")
	default:
		return engine.StringValue(s), nil
	}
}
