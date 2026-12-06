// Golden-file helper for C++ <-> Go database compatibility checks.
//
// Usage:
//   go run ./tools/go create <dir>   create data.nm/WAL/master.nm with Go
//   go run ./tools/go read   <dir>   print rows from a database created by either engine

package main

import (
	"context"
	"fmt"
	"os"

	"nss-nemo/engine"
)

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: nemo_golden create|read <dir>")
		os.Exit(2)
	}
	mode, dir := os.Args[1], os.Args[2]
	db, err := engine.Open(dir)
	must(err)
	ctx := context.Background()
	switch mode {
	case "create":
		for _, q := range []string{
			"CREATE TABLE golden (id INTEGER, name TEXT)",
			"INSERT INTO golden VALUES (1, 'alpha')",
			"INSERT INTO golden VALUES (2, 'beta')",
		} {
			_, err = db.Exec(ctx, q, nil)
			must(err)
		}
		must(db.Checkpoint())
	case "read":
		rs, err := db.Query(ctx, "SELECT id, name FROM golden ORDER BY id", nil)
		must(err)
		for _, row := range rs.Rows {
			fmt.Printf("%d|%s\n", row[0].I, row[1].S)
		}
	default:
		fmt.Fprintln(os.Stderr, "unknown mode:", mode)
		os.Exit(2)
	}
	must(db.Close())
}
