// SPDX-License-Identifier: MIT

// Package cli implements the nss-nemo command line tool.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

const (
	exitOK      = 0
	exitError   = 1
	exitUsage   = 2
	exitNotImpl = 3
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
	_, err := os.Stat(filepath.Join(dir, "data.nm"))
	return err == nil
}

func missingDatabaseError(dir string) error {
	return fmt.Errorf("database %q does not exist; create it with: %s %s --create", dir, engine.ProductName, dir)
}

func openExistingDB(dir string) (*engine.DB, error) {
	if !databaseExists(dir) {
		return nil, missingDatabaseError(dir)
	}
	return engine.Open(dir)
}

func openDB(arg string) (*engine.DB, error) {
	dir, err := resolvePath(arg)
	if err != nil {
		return nil, err
	}
	return openExistingDB(dir)
}

func openDBLocked(arg string) (*engine.DB, error) {
	dir, err := resolvePath(arg)
	if err != nil {
		return nil, err
	}
	if !databaseExists(dir) {
		return nil, missingDatabaseError(dir)
	}
	return engine.OpenWithOptions(dir, engine.OpenOptions{Lock: true})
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

func errorCode(err error) int {
	if err == nil {
		return exitOK
	}
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	return exitError
}

func printError(w io.Writer, err error) {
	if err == nil {
		return
	}
	fmt.Fprintf(w, "error: %v\n", err)
}
