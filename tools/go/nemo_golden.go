// SPDX-License-Identifier: MIT

// Compatibility helper for C++ <-> Go checks.
//
// Usage:
//   go run ./tools/go create <dir>            create data.nm/WAL/master.nm with Go
//   go run ./tools/go bench  <dir> <rows>     run fixed insert/checkpoint/query workload
//   go run ./tools/go bench_create <dir> <rows> create a read-only dataset in one Tx with multi-row INSERTs
//   go run ./tools/go bench_read <dir>        time aggregate and scan on an existing dataset
//   go run ./tools/go read   <dir>            print golden rows from either engine
//   go run ./tools/go sql    <dir> <sql>      execute SQL, print rows/OK/ERROR
//   go run ./tools/go crash  <dir> <sql>      execute SQL and exit without close()
//   go run ./tools/go crash_tx <dir> <sql>    execute SQL in a native Tx, then exit

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

func fail(err error) {
	fmt.Printf("ERROR open: %v\n", err)
	os.Exit(0)
}

func splitStatements(sql string) []string {
	var out []string
	for _, stmt := range strings.Split(sql, ";") {
		if stmt = strings.TrimSpace(stmt); stmt != "" {
			out = append(out, stmt)
		}
	}
	return out
}

func main() {
	if len(os.Args) < 3 || len(os.Args) > 4 {
		fmt.Fprintln(os.Stderr, "usage: nemo_golden create|read|sql|crash|bench_create|bench_read <dir> [arg]")
		os.Exit(2)
	}
	mode, dir := os.Args[1], os.Args[2]

	if mode == "create" || mode == "bench" || mode == "bench_create" {
		_ = os.Remove(filepath.Join(dir, "data.nm"))
		_ = os.Remove(filepath.Join(dir, "master.nm"))
		_ = os.RemoveAll(filepath.Join(dir, "wal"))
	}

	db, err := engine.Open(dir)
	if err != nil {
		fail(err)
	}
	ctx := context.Background()

	switch mode {
	case "create":
		for _, q := range []string{
			"CREATE TABLE golden (id INTEGER, name TEXT)",
			"INSERT INTO golden VALUES (1, 'alpha')",
			"INSERT INTO golden VALUES (2, 'beta')",
		} {
			if _, err := db.Exec(ctx, q, nil); err != nil {
				fmt.Printf("ERROR create: %v\n", err)
				os.Exit(0)
			}
		}
		if err := db.Checkpoint(); err != nil {
			fmt.Printf("ERROR checkpoint: %v\n", err)
			os.Exit(0)
		}
	case "read":
		rs, err := db.Query(ctx, "SELECT id, name FROM golden ORDER BY id", nil)
		if err != nil {
			fmt.Printf("ERROR select: %v\n", err)
			os.Exit(0)
		}
		for _, row := range rs.Rows {
			fmt.Printf("%s|%s\n", row[0].String(), row[1].String())
		}
	case "bench":
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "bench mode requires a row count")
			os.Exit(2)
		}
		rows, err := strconv.Atoi(os.Args[3])
		if err != nil {
			fmt.Printf("ERROR bench: %v\n", err)
			os.Exit(0)
		}
		t0 := time.Now()
		if _, err := db.Exec(ctx, "CREATE TABLE bench (id INTEGER, name TEXT, value DOUBLE)", nil); err != nil {
			fmt.Printf("ERROR bench: %v\n", err)
			os.Exit(0)
		}
		for i := 1; i <= rows; i++ {
			sql := fmt.Sprintf("INSERT INTO bench VALUES (%d, 'row_%d', %.6f)", i, i, float64(i)*1.5)
			if _, err := db.Exec(ctx, sql, nil); err != nil {
				fmt.Printf("ERROR bench: %v\n", err)
				os.Exit(0)
			}
		}
		t1 := time.Now()
		if err := db.Checkpoint(); err != nil {
			fmt.Printf("ERROR checkpoint: %v\n", err)
			os.Exit(0)
		}
		t2 := time.Now()
		agg, err := db.Query(ctx, "SELECT COUNT(*), SUM(value) FROM bench", nil)
		if err != nil {
			fmt.Printf("ERROR bench: %v\n", err)
			os.Exit(0)
		}
		_ = agg
		t3 := time.Now()
		scan, err := db.Query(ctx, "SELECT id, name FROM bench ORDER BY id", nil)
		if err != nil {
			fmt.Printf("ERROR bench: %v\n", err)
			os.Exit(0)
		}
		t4 := time.Now()
		fmt.Printf("insert_ms=%.6f\ncheckpoint_ms=%.6f\naggregate_ms=%.6f\nscan_ms=%.6f\nscanned=%d\n",
			float64(t1.Sub(t0).Nanoseconds())/1e6,
			float64(t2.Sub(t1).Nanoseconds())/1e6,
			float64(t3.Sub(t2).Nanoseconds())/1e6,
			float64(t4.Sub(t3).Nanoseconds())/1e6,
			len(scan.Rows))
	case "bench_create":
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "bench_create mode requires a row count")
			os.Exit(2)
		}
		rows, err := strconv.Atoi(os.Args[3])
		if err != nil {
			fmt.Printf("ERROR bench_create: %v\n", err)
			os.Exit(0)
		}
		t0 := time.Now()
		if _, err := db.Exec(ctx, "CREATE TABLE bench (id INTEGER, name TEXT, value DOUBLE)", nil); err != nil {
			fmt.Printf("ERROR bench_create: %v\n", err)
			os.Exit(0)
		}
		// Use the engine's multi-row VALUES path inside a single transaction.
		// Autocommit would Flush after every chunk and turn bulk load into
		// repeated rewrites of the growing table.
		tx, err := db.Begin()
		if err != nil {
			fmt.Printf("ERROR bench_create: %v\n", err)
			os.Exit(0)
		}
		const batchSize = 100
		for start := 1; start <= rows; start += batchSize {
			end := start + batchSize - 1
			if end > rows {
				end = rows
			}
			var b strings.Builder
			b.WriteString("INSERT INTO bench VALUES ")
			for i := start; i <= end; i++ {
				if i > start {
					b.WriteString(", ")
				}
				fmt.Fprintf(&b, "(%d, 'row_%d', %.6f)", i, i, float64(i)*1.5)
			}
			if _, err := tx.Exec(ctx, b.String(), nil); err != nil {
				fmt.Printf("ERROR bench_create: %v\n", err)
				os.Exit(0)
			}
		}
		if err := tx.Commit(); err != nil {
			fmt.Printf("ERROR bench_create: %v\n", err)
			os.Exit(0)
		}
		t1 := time.Now()
		if err := db.Checkpoint(); err != nil {
			fmt.Printf("ERROR checkpoint: %v\n", err)
			os.Exit(0)
		}
		t2 := time.Now()
		fmt.Printf("create_ms=%.6f\ncheckpoint_ms=%.6f\nrows=%d\n",
			float64(t1.Sub(t0).Nanoseconds())/1e6,
			float64(t2.Sub(t1).Nanoseconds())/1e6,
			rows)
	case "bench_read":
		t0 := time.Now()
		agg, err := db.Query(ctx, "SELECT COUNT(*), SUM(value) FROM bench", nil)
		if err != nil {
			fmt.Printf("ERROR bench_read: %v\n", err)
			os.Exit(0)
		}
		sum := ""
		if len(agg.Rows) > 0 && len(agg.Rows[0]) > 1 {
			sum = agg.Rows[0][1].String()
		}
		t1 := time.Now()
		scan, err := db.Query(ctx, "SELECT id, name FROM bench ORDER BY id", nil)
		if err != nil {
			fmt.Printf("ERROR bench_read: %v\n", err)
			os.Exit(0)
		}
		t2 := time.Now()
		fmt.Printf("aggregate_ms=%.6f\nscan_ms=%.6f\nscanned=%d\nsum=%s\n",
			float64(t1.Sub(t0).Nanoseconds())/1e6,
			float64(t2.Sub(t1).Nanoseconds())/1e6,
			len(scan.Rows),
			sum)
	case "sql", "crash", "crash_tx":
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "sql/crash modes require a SQL statement")
			os.Exit(2)
		}
		sql := os.Args[3]
		if mode == "crash_tx" {
			tx, err := db.Begin()
			if err != nil {
				fmt.Printf("ERROR begin: %v\n", err)
				os.Exit(0)
			}
			if _, err := tx.Exec(ctx, sql, nil); err != nil {
				fmt.Printf("ERROR execute: %v\n", err)
				os.Exit(0)
			}
			fmt.Println("CRASH")
			os.Exit(0)
		}
		if mode == "crash" {
			for _, stmt := range splitStatements(sql) {
				if _, err := db.Exec(ctx, stmt, nil); err != nil {
					fmt.Printf("ERROR execute: %v\n", err)
					os.Exit(0)
				}
			}
			fmt.Println("CRASH")
			os.Exit(0)
		}
		head := strings.ToUpper(strings.TrimSpace(sql))
		if strings.HasPrefix(head, "SELECT") || strings.HasPrefix(head, "WITH") || strings.Contains(head, " RETURNING ") {
			rs, err := db.Query(ctx, sql, nil)
			if err != nil {
				fmt.Printf("ERROR execute: %v\n", err)
				os.Exit(0)
			}
			for _, row := range rs.Rows {
				parts := make([]string, len(row))
				for i, v := range row {
					parts[i] = v.String()
				}
				fmt.Println(strings.Join(parts, "|"))
			}
		} else {
			res, err := db.Exec(ctx, sql, nil)
			if err != nil {
				fmt.Printf("ERROR execute: %v\n", err)
				os.Exit(0)
			}
			fmt.Printf("OK %d\n", res.RowsAffected)
		}
	default:
		fmt.Fprintln(os.Stderr, "unknown mode:", mode)
		os.Exit(2)
	}

	if err := db.Close(); err != nil {
		fmt.Printf("ERROR close: %v\n", err)
		os.Exit(1)
	}
}
