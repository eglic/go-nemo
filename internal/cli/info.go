// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

func runInfo(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("info", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	dbArg := fs.Arg(0)
	if dbArg == "" {
		fmt.Fprintln(stderr, "info: database argument is required")
		return exitUsage
	}
	target, err := parseDBTarget(dbArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	dir := target.dir
	db, err := openExistingDB(dir, target.opts)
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
	dataSize := int64(0)
	if st, err := os.Stat(filepath.Join(dir, "main.nm")); err == nil {
		dataSize = st.Size()
	}
	jsonSize := int64(0)
	if st, err := os.Stat(filepath.Join(dir, "main.jb")); err == nil {
		jsonSize = st.Size()
	}
	fifoSize := int64(0)
	if st, err := os.Stat(filepath.Join(dir, "main.mq")); err == nil {
		fifoSize = st.Size()
	}
	kvSize := int64(0)
	if st, err := os.Stat(filepath.Join(dir, "kv.nm")); err == nil {
		kvSize = st.Size()
	}
	mainKVSize := int64(0)
	if st, err := os.Stat(filepath.Join(dir, "main.kv")); err == nil {
		mainKVSize = st.Size()
	}
	logSize := int64(0)
	if st, err := os.Stat(filepath.Join(dir, "main.lg")); err == nil {
		logSize = st.Size()
	}
	masterSize := int64(0)
	if st, err := os.Stat(filepath.Join(dir, "master.ms")); err == nil {
		masterSize = st.Size()
	}
	walSegments := 0
	if entries, err := os.ReadDir(filepath.Join(dir, "wal")); err == nil {
		for _, e := range entries {
			if !e.IsDir() && filepath.Ext(e.Name()) == ".wal" {
				walSegments++
			}
		}
	}
	fmt.Fprintf(stdout, "path:            %s\n", dir)
	fmt.Fprintf(stdout, "engine:          %s\n", engine.EngineVersion())
	fmt.Fprintf(stdout, "content_version: %d\n", db.ContentVersion())
	fmt.Fprintf(stdout, "main.nm:         %d bytes\n", dataSize)
	fmt.Fprintf(stdout, "main.jb:         %d bytes\n", jsonSize)
	fmt.Fprintf(stdout, "main.mq:         %d bytes\n", fifoSize)
	fmt.Fprintf(stdout, "kv.nm:           %d bytes\n", kvSize)
	fmt.Fprintf(stdout, "main.kv:         %d bytes\n", mainKVSize)
	fmt.Fprintf(stdout, "main.lg:         %d bytes\n", logSize)
	fmt.Fprintf(stdout, "master.ms:       %d bytes\n", masterSize)
	fmt.Fprintf(stdout, "wal:             %d segment(s)\n", walSegments)
	externalTables := 0
	for _, table := range cat.Tables {
		if table.External {
			externalTables++
		}
	}
	fmt.Fprintf(stdout, "schemas:         %d\n", len(cat.Schemas))
	fmt.Fprintf(stdout, "external_schemas: %d\n", len(cat.ExternalSchemas))
	fmt.Fprintf(stdout, "tables:          %d\n", len(cat.Tables))
	jsonTables, _ := db.JSONCollections()
	fmt.Fprintf(stdout, "json_tables:     %d\n", len(jsonTables))
	fifoQueues := 0
	if fe := db.FIFOEngineIfAny(); fe != nil {
		fifoQueues = len(fe.Queues())
	}
	fmt.Fprintf(stdout, "fifo_queues:     %d\n", fifoQueues)
	if logs, err := db.LogTables(); err == nil {
		fmt.Fprintf(stdout, "log_tables:      %d\n", len(logs))
	}
	if st, err := db.KVStats(); err == nil {
		fmt.Fprintf(stdout, "kv_keys:         %d\n", st.Keys)
	}
	defs := db.KVTableDefs()
	fmt.Fprintf(stdout, "kv_tables:       %d\n", len(defs))
	if mainKVSize > 0 {
		if st, err := db.KVTableStore(); err == nil {
			ks := st.Stats()
			fmt.Fprintf(stdout, "kv_live_bytes:   %d\n", ks.LiveBytes)
			fmt.Fprintf(stdout, "kv_garbage_bytes:%d\n", ks.GarbageBytes)
			fmt.Fprintf(stdout, "kv_cache_bytes:  %d\n", ks.CacheBytes)
		}
	}
	fmt.Fprintf(stdout, "tablespaces:     %d\n", len(db.MasterSpaces()))
	fmt.Fprintf(stdout, "tablespace_bytes: %d\n", db.SpaceFileSizeTotal())
	fmt.Fprintf(stdout, "log_archive_issues: %d\n", len(db.LogArchiveIssues()))
	masterTables := db.MasterTables()
	for _, sp := range db.MasterSpaces() {
		tableCount := 0
		for _, mt := range masterTables {
			if mt.Engine == sp.Engine && mt.Space == sp.Name {
				tableCount++
			}
		}
		fmt.Fprintf(stdout, "space.%s.%s: tables=%d bytes=%d\n", sp.Engine, sp.Name, tableCount, db.SpaceFileSize(sp.Engine, sp.Name))
	}
	fmt.Fprintf(stdout, "external_spaces: %d\n", len(db.ExternalSpaces()))
	fmt.Fprintf(stdout, "external_tables: %d\n", externalTables)
	fmt.Fprintf(stdout, "views:           %d\n", len(cat.Views))
	fmt.Fprintf(stdout, "indexes:         %d\n", len(cat.Indexes))
	fmt.Fprintf(stdout, "sequences:       %d\n", len(cat.Sequences))
	return exitOK
}

func runCheckpoint(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("checkpoint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	dbArg := fs.Arg(0)
	if dbArg == "" {
		fmt.Fprintln(stderr, "checkpoint: database argument is required")
		return exitUsage
	}
	db, err := openDBLocked(dbArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer db.Close()
	if err := db.Checkpoint(); err != nil {
		printError(stderr, err)
		return exitError
	}
	fmt.Fprintln(stdout, "checkpoint complete")
	return exitOK
}
