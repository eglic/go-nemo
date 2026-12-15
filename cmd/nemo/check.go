// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// runCheck reports startup consistency issues (orphan objects, missing LOG
// archive tables) without changing the database.
func runCheck(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	dbArg := fs.Arg(0)
	if dbArg == "" {
		fmt.Fprintln(stderr, "check: database argument is required")
		return exitUsage
	}
	db, err := openDB(dbArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	issues := db.HealthIssues()
	if _, err := os.Stat(filepath.Join(db.Path(), "main.kv")); err == nil {
		if _, err := db.KVTableStore(); err != nil {
			issues = append(issues, "main.kv: "+err.Error())
		}
	}
	path := db.Path()
	if err := db.Close(); err != nil {
		printError(stderr, err)
		return exitError
	}
	if len(issues) == 0 {
		fmt.Fprintf(stdout, "OK %s\n", path)
		return exitOK
	}
	for _, issue := range issues {
		fmt.Fprintln(stdout, issue)
	}
	fmt.Fprintf(stderr, "check: %d issue(s)\n", len(issues))
	return exitError
}
