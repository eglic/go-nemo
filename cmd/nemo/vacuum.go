// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine/vacuum"
)

func runVacuum(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vacuum", flag.ContinueOnError)
	fs.SetOutput(stderr)
	engineName := fs.String("engine", "all", "engine to vacuum: all|nemo|json|fifo")
	full := fs.Bool("full", true, "rebuild and compact interior holes (false = quick tail reclaim)")
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	dbArg := fs.Arg(0)
	if dbArg == "" {
		fmt.Fprintln(stderr, "vacuum: database argument is required")
		return exitUsage
	}
	opts := vacuum.Options{Full: *full, Online: false}
	name := strings.ToLower(strings.TrimSpace(*engineName))
	kvOnly := name == "kv"
	if name != "" && name != "all" && !kvOnly {
		eng, err := vacuum.ParseEngine(name)
		if err != nil {
			printError(stderr, err)
			return exitUsage
		}
		opts.Engines = []vacuum.Engine{eng}
	}
	db, err := openDBLocked(dbArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer db.Close()
	var stats []vacuum.Stats
	if !kvOnly {
		stats, err = db.Vacuum(ctx, opts)
		if err != nil {
			printError(stderr, err)
			return exitError
		}
	}
	for _, s := range stats {
		fmt.Fprintf(stdout, "%-5s %d -> %d bytes (%s)\n", s.Engine, s.BeforeSize, s.AfterSize, s.Duration.Round(time.Millisecond))
	}
	if name == "all" || kvOnly {
		if len(db.KVTableDefs()) > 0 {
			start := time.Now()
			st, err := db.KVTableStore()
			if err != nil {
				printError(stderr, err)
				return exitError
			}
			before := st.Stats().FileBytes
			if err := st.Compact(); err != nil {
				printError(stderr, err)
				return exitError
			}
			after := st.Stats().FileBytes
			fmt.Fprintf(stdout, "kv    %d -> %d bytes (%s)\n", before, after, time.Since(start).Round(time.Millisecond))
		}
	}
	return exitOK
}
