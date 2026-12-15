// SPDX-License-Identifier: MIT

// Package cli implements the nss-nemo command line tool.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

const (
	cliCopyright = "Copyright (c) 2026 北京重一科技有限公司"
	cliSource    = "https://git.ziima.cn/eglic/nss-nemo"
)

// Run is the testable entry point; main only wires the standard streams.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return exitUsage
	}
	switch args[0] {
	case "help", "-h", "--help":
		usage(stdout)
		return exitOK
	case "version", "-V", "--version":
		printVersion(stdout)
		return exitOK
	case "dump":
		return runDump(ctx, args[1:], stdout, stderr)
	case "load":
		return runLoad(ctx, args[1:], stdout, stderr)
	case "remount":
		return runRemount(ctx, args[1:], stdout, stderr)
	case "check":
		return runCheck(ctx, args[1:], stdout, stderr)
	case "info":
		if len(args) > 1 && isArchivePath(args[1]) {
			return runArchiveInfo(args[1:], stdout, stderr)
		}
		return runInfo(ctx, args[1:], stdout, stderr)
	case "checkpoint":
		return runCheckpoint(ctx, args[1:], stdout, stderr)
	case "archive":
		return runArchive(ctx, args[1:], stdout, stderr)
	case "extract":
		return runExtract(ctx, args[1:], stdout, stderr)
	case "vacuum":
		return runVacuum(ctx, args[1:], stdout, stderr)
	case "web":
		return runWeb(ctx, args[1:], stdout, stderr)
	default:
		return runShell(ctx, args, stdin, stdout, stderr)
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `nemo is a local embedded relational database CLI.

usage:
  nemo <db> [--create]                  interactive shell; --create makes a new database
  nemo -c "SQL" <db>                    execute one SQL string
  nemo -f script.sql <db>               execute a SQL script
  nemo dump <db> --ddl -o schema.sql
  nemo dump <db> --data --table T --format sql|csv [-o out]
  nemo load <db> --table T --csv file [--header] [--null \N]
  nemo remount <db> [schema]          reload mounted external SQLite schemas
  nemo check <db>                      report consistency issues
  nemo info <db|file.nmz>
  nemo checkpoint <db>
  nemo archive <db> [-o out.nmz]
  nemo extract file.nmz -o <dir> [--force]
  nemo vacuum <db>                     compact table pages and state
  nemo web <db> [--bind 127.0.0.1] [--port 8888] [--readonly] [--prefix <prefix>] [--dev <dir>]
`)
}

func printVersion(w io.Writer) {
	fmt.Fprintln(w, engine.EngineVersion())
	fmt.Fprintln(w, cliCopyright)
	fmt.Fprintf(w, "Source: %s\n", cliSource)
}

// dbTarget is a resolved database directory plus creation-time options from a
// connection string such as
//
//	nss-nemo:///path/to/db?NemoPageSize=8192&JsonPageSize=1536
//
// Page-size options only apply when data.nm/json.nm is first created; existing
// files keep their header value.
type dbTarget struct {
	dir  string
	opts engine.OpenOptions
}

func parseDBTarget(arg string) (dbTarget, error) {
	raw := strings.TrimSpace(arg)
	var opts engine.OpenOptions
	pathPart := raw
	if strings.HasPrefix(raw, "nss-nemo://") {
		rest := strings.TrimPrefix(raw, "nss-nemo://")
		p, query, _ := strings.Cut(rest, "?")
		pathPart = p
		if query != "" {
			vals, err := url.ParseQuery(query)
			if err != nil {
				return dbTarget{}, fmt.Errorf("invalid connection string options: %w", err)
			}
			for key, list := range vals {
				for _, value := range list {
					switch strings.ToLower(key) {
					case "nemopagesize":
						n, err := parsePageSizeOption(key, value)
						if err != nil {
							return dbTarget{}, err
						}
						opts.NemoPageSize = n
					case "jsonpagesize":
						n, err := parsePageSizeOption(key, value)
						if err != nil {
							return dbTarget{}, err
						}
						opts.JSONPageSize = n
					case "fifopagesize":
						n, err := parsePageSizeOption(key, value)
						if err != nil {
							return dbTarget{}, err
						}
						opts.FifoPageSize = n
					case "automountsqlite":
						n, err := strconv.Atoi(value)
						if err != nil || n < 0 || n > 12 {
							return dbTarget{}, fmt.Errorf("AutoMountSQLite expects 0..12")
						}
						opts.AutoMountSQLite = n
						opts.AutoMountSQLiteSet = true
					default:
						return dbTarget{}, fmt.Errorf("unknown connection option %q", key)
					}
				}
			}
		}
	}
	dir, err := resolvePath(pathPart)
	if err != nil {
		return dbTarget{}, err
	}
	return dbTarget{dir: dir, opts: opts}, nil
}

func parsePageSizeOption(name, value string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || n < 512 || n > 65536 {
		return 0, fmt.Errorf("%s must be between 512 and 65536, got %q", name, value)
	}
	return n, nil
}

func resolvePath(arg string) (string, error) {
	s := strings.TrimSpace(arg)
	s = strings.TrimPrefix(s, "nss-nemo://")
	s = strings.TrimPrefix(s, "file:")
	if s == "" {
		return "", errors.New("database path is empty")
	}
	if strings.ContainsAny(s, `/\`) || filepath.IsAbs(s) {
		return filepath.Abs(s)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(cwd, ".nemo", s), nil
}

func databaseExists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "main.nm"))
	return err == nil
}

func missingDatabaseError(dir string) error {
	return fmt.Errorf("database %q does not exist; create it with: %s %s --create", dir, engine.ProductName, dir)
}

func openExistingDB(dir string, opts engine.OpenOptions) (*engine.DB, error) {
	if !databaseExists(dir) {
		return nil, missingDatabaseError(dir)
	}
	return engine.OpenWithOptions(dir, opts)
}

func openDB(arg string) (*engine.DB, error) {
	target, err := parseDBTarget(arg)
	if err != nil {
		return nil, err
	}
	return openExistingDB(target.dir, target.opts)
}

func openDBLocked(arg string) (*engine.DB, error) {
	target, err := parseDBTarget(arg)
	if err != nil {
		return nil, err
	}
	if !databaseExists(target.dir) {
		return nil, missingDatabaseError(target.dir)
	}
	target.opts.Lock = true
	return engine.OpenWithOptions(target.dir, target.opts)
}

// parseFlags accepts both "command flags... positional" and the more common
// "command positional flags..." form. The stdlib flag package stops at the
// first positional argument, so positional arguments are collected and moved
// to the end before parsing.
func parseFlags(fs *flag.FlagSet, args []string) error {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if len(a) > 1 && strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				continue
			}
			f := fs.Lookup(name)
			if f == nil {
				continue
			}
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		positional = append(positional, a)
	}
	return fs.Parse(append(flags, positional...))
}

func printError(w io.Writer, err error) {
	if err == nil {
		return
	}
	fmt.Fprintf(w, "error: %v\n", err)
}
