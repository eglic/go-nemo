// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
)

// runRemount reloads one external SQLite schema, or every mounted schema when
// no argument is given. Writes happen through the SQLite driver; remount picks
// up new tables, columns and rows.
func runRemount(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("remount", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	dbArg := fs.Arg(0)
	if dbArg == "" {
		fmt.Fprintln(stderr, "remount: database argument is required")
		return exitUsage
	}
	db, err := openDB(dbArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer db.Close()
	if schema := fs.Arg(1); schema != "" {
		if err := db.RemountExternal(schema); err != nil {
			printError(stderr, err)
			return exitError
		}
		fmt.Fprintf(stdout, "remounted %s\n", schema)
		return exitOK
	}
	errs := db.RemountAllExternal()
	if len(errs) > 0 {
		for _, e := range errs {
			printError(stderr, e)
		}
		return exitError
	}
	fmt.Fprintln(stdout, "remounted all external schemas")
	return exitOK
}
