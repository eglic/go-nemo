// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
)

func runVacuum(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vacuum", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	dbArg := fs.Arg(0)
	if dbArg == "" {
		fmt.Fprintln(stderr, "vacuum: database argument is required")
		return exitUsage
	}
	db, err := openDBLocked(dbArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer db.Close()
	if _, err := db.Exec(ctx, "VACUUM", nil); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := db.CompactJSON(); err != nil {
		printError(stderr, err)
		return exitError
	}
	fmt.Fprintln(stdout, "vacuum complete")
	return exitOK
}
