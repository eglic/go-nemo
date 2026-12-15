// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"

	"git.ziima.cn/eglic/nss-core/fence"
	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/httpd/render"
	"git.ziima.cn/eglic/nss-core/httpd/server"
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

	var coreSrv *server.Server
	ws, err := web.New(web.Config{
		DB: db, Dir: dir, Bind: *bind, Port: *port,
		Prefix: *prefix, ReadOnly: *readonly, Dev: *dev,
		Shutdown: func() {
			if coreSrv != nil {
				_ = coreSrv.Shutdown()
			}
		},
	})
	if err != nil {
		printError(stderr, err)
		return exitError
	}

	refs := httpd.RefSources{"web": ws.WebFS()}
	wfs := fence.NewEmpty()
	wfs.SetSourceResolver(refs)
	if err := wfs.MountReadonly("/db", dir); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := wfs.MountReadonly("/assets", "embed+web://assets"); err != nil {
		printError(stderr, err)
		return exitError
	}

	coreSrv = server.NewServer(
		server.WithListen(net.JoinHostPort(*bind, strconv.Itoa(*port))),
		server.WithPrefix(ws.Prefix()),
	)
	st := coreSrv.DefaultSite()
	st.SetDocRoot(wfs)
	st.SetRefResolver(refs)
	st.AddIndexFile("index.html")
	html, ok := st.GetRender("html").(*render.HTMLRender)
	if !ok {
		printError(stderr, fmt.Errorf("html 渲染器不可用"))
		return exitError
	}
	if err := html.SetTemplateRoot("embed+web:/"); err != nil {
		printError(stderr, err)
		return exitError
	}
	html.SetShared("head.html", "menu.html", "foot.html")
	if err := ws.Mount(st); err != nil {
		printError(stderr, err)
		return exitError
	}
	fmt.Fprintf(stdout, "web: %s\n", ws.URL())
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	if err := coreSrv.RunContext(ctx); err != nil {
		printError(stderr, err)
		return exitError
	}
	return exitOK
}
