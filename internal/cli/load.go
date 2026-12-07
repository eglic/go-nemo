// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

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
