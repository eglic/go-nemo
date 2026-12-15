// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"time"

	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
	"git.ziima.cn/eglic/nss-nemo/engine"
)

func runWeb(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	fs.SetOutput(stderr)
	bind := fs.String("bind", "127.0.0.1", "listen address")
	port := fs.Int("port", 8888, "listen port")
	readonly := fs.Bool("readonly", false, "open the database read-only")
	prefix := fs.String("prefix", "", "URL prefix, for example /nss")
	dev := fs.String("dev", "", "serve templates/assets from this web directory")
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	dbArg := fs.Arg(0)
	if dbArg == "" {
		fmt.Fprintln(stderr, "web: database argument is required")
		return exitUsage
	}
	target, err := parseDBTarget(dbArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	dir := target.dir
	if !databaseExists(dir) {
		printError(stderr, missingDatabaseError(dir))
		return exitError
	}
	target.opts.ReadOnly = *readonly
	db, err := engine.OpenWithOptions(dir, target.opts)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer db.Close()

	if *bind != "127.0.0.1" && *bind != "::1" && *bind != "localhost" && !*readonly {
		fmt.Fprintln(stderr, "WARNING: web is listening on a non-loopback address without authentication")
	}

	var httpSrv *http.Server
	srv, err := web.New(web.Config{
		DB: db, Dir: dir, Bind: *bind, Port: *port,
		Prefix: *prefix, ReadOnly: *readonly, Dev: *dev,
		Shutdown: func() {
			if httpSrv != nil {
				_ = httpSrv.Shutdown(context.Background())
			}
		},
	})
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(*bind, strconv.Itoa(*port)))
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	httpSrv = &http.Server{
		Addr:              ln.Addr().String(),
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	fmt.Fprintf(stdout, "web: %s\n", srv.URL())
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		_ = httpSrv.Shutdown(context.Background())
	}()
	if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		printError(stderr, err)
		return exitError
	}
	return exitOK
}
