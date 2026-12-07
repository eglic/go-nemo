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
		fmt.Fprintln(stdout, engine.EngineVersion())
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
		fmt.Fprintln(stderr, "vacuum is not implemented; use checkpoint or archive instead")
		return exitNotImpl
	case "web":
		// TODO(cli): web is the next phase.
		fmt.Fprintf(stderr, "%s: not implemented yet\n", args[0])
		return exitNotImpl
	default:
		return runShell(ctx, args, stdin, stdout, stderr)
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `usage:
  nss-nemo <db>                         interactive shell
  nss-nemo -c "SQL" <db>                execute one SQL string
  nss-nemo -f script.sql <db>           execute a SQL script
  nss-nemo dump <db> --ddl -o schema.sql
  nss-nemo dump <db> --data --table T --format sql|csv [-o out]
  nss-nemo load <db> --table T --csv file [--header] [--null \N]
  nss-nemo info <db|file.nmz>
  nss-nemo checkpoint <db>
  nss-nemo archive <db> [-o out.nmz]
  nss-nemo extract file.nmz -o <dir> [--force]
  nss-nemo vacuum <db>                 (not implemented)
  nss-nemo web <db>                    (not implemented)
`)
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

func openDB(arg string) (*engine.DB, error) {
	dir, err := resolvePath(arg)
	if err != nil {
		return nil, err
	}
	return engine.Open(dir)
}

func openDBLocked(arg string) (*engine.DB, error) {
	dir, err := resolvePath(arg)
	if err != nil {
		return nil, err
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
