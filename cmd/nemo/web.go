// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	iofs "io/fs"
	"net"
	"os"
	"os/signal"
	"strconv"

	"git.ziima.cn/eglic/nss-core/fence"
	corefilter "git.ziima.cn/eglic/nss-core/httpd/filter"
	"git.ziima.cn/eglic/nss-core/httpd/render"
	"git.ziima.cn/eglic/nss-core/httpd/server"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web/api"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web/ui"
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

	// 1. Embed resolver: application returns one filesystem by name ("web").
	embedFS := func(name string) iofs.FS {
		if name == "web" {
			return ws.WebFS()
		}
		return nil
	}

	// 2. DocRoot is the database directory itself (read-only), used only as a
	//    file-listing source. The embed resolver lets /assets mount from embed.
	wfs, err := fence.NewFromHost(dir, fence.MOUNT_READ_ONLY)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	wfs.SetEmbedFSResolver(embedFS)

	// 3. Site-level /assets from embedded or --dev directory.
	if err := wfs.MountReadonly("/assets", "embed+web://assets"); err != nil {
		printError(stderr, err)
		return exitError
	}

	// 4. Core server + default site.
	coreSrv = server.NewServer(
		server.WithListen(net.JoinHostPort(*bind, strconv.Itoa(*port))),
		server.WithPrefix(ws.Prefix()),
	)
	st := coreSrv.DefaultSite()
	st.SetDocRoot(wfs)

	// 5. Lazy renderer acquisition via Site.GetRender().
	html, ok := st.GetRender("html").(*render.HTMLRender)
	if !ok {
		printError(stderr, fmt.Errorf("html 渲染器不可用"))
		return exitError
	}
	tpl := html.GetDefaultEngine()
	tpl.SetEmbedFSResolver(wfs.GetEmbedFSResolver())
	if err := tpl.SetTemplateRoot("embed+web:/"); err != nil {
		printError(stderr, err)
		return exitError
	}
	tpl.SetFileExtension("html")
	tpl.SetFileHashComputer(render.HashFilePathStat)
	tpl.SetShared("head", "menu", "foot")
	// JSON renderer is lazily acquired and registered for API result envelopes.
	jsonRender := st.GetRender("json")
	if jsonRender == nil {
		printError(stderr, fmt.Errorf("json 渲染器不可用"))
		return exitError
	}
	// The site default is a selector so Result.Meta.MVC.Render can choose html
	// for pages and json for API envelopes instead of hard-wiring html.
	st.AddRender("select", &render.SelectRender{HTML: html, JSON: jsonRender, Default: "html"})
	st.SetRenderer(st.GetRender("select"))

	// 6. Filters: Firewall for security (all requests), ReqID + Token scoped to
	//    /api, and DocRootGuard so the database directory is listing-only.
	st.AddFilterLast(corefilter.NewFirewallFilter())
	st.AddFilterLast(web.APIScopedFilter{Inner: corefilter.ReqIDFilter{}})
	st.AddFilterLast(web.APIScopedFilter{Inner: corefilter.TokenFilter{}})
	st.AddFilterLast(web.DocRootGuard{})

	// 7. UI routes: home + /ui/* pages.
	st.AddNativeHandler("/", ui.NewIndex(ws))
	st.AddNativeHandler("/ui/space", ui.NewSpacePage(ws))
	st.AddNativeHandler("/ui/types/enum", ui.NewEnumPage(ws))
	st.AddNativeHandler("/ui/schemas", ui.NewSchemasPage(ws))
	st.AddNativeHandler("/ui/schemas/{name}", ui.NewSchemaDetail(ws))
	st.AddNativeHandler("/ui/tables", ui.NewTablesPage(ws))
	st.AddNativeHandler("/ui/tables/{name}", ui.NewTableDetail(ws))
	st.AddNativeHandler("/ui/files", ui.NewFilesPage(ws))
	st.AddNativeHandler("/ui/query", ui.NewQueryPage(ws))
	st.AddNativeHandler("/ui/data/{schema}/{table}", ui.NewDataPage(ws))
	st.AddNativeHandler("/ui/help", ui.NewHelpPage(ws))
	st.AddNativeHandler("/ui/help/{topic}", ui.NewHelpPage(ws))

	// 8. API routes: /api/op/* (POST + JSON) and supporting endpoints.
	st.AddNativeHandler("/api/ping", api.NewPing(ws))
	st.AddNativeHandler("/api/shutdown", api.NewShutdown(ws))
	st.AddNativeHandler("/api/query", api.NewQuery(ws))
	st.AddNativeHandler("/api/op/space/create", api.NewSpaceCreate(ws))
	st.AddNativeHandler("/api/op/schema/create", api.NewSchemaCreate(ws))
	st.AddNativeHandler("/api/op/table/create", api.NewTableCreate(ws))
	st.AddNativeHandler("/api/op/enum/create", api.NewEnumCreate(ws))
	st.AddNativeHandler("/api/op/column/add", api.NewColumnAdd(ws))
	st.AddNativeHandler("/api/op/column/drop", api.NewColumnDrop(ws))
	st.AddNativeHandler("/api/op/column/rename", api.NewColumnRename(ws))
	st.AddNativeHandler("/api/op/table/ddl", api.NewTableDDL(ws))
	st.AddNativeHandler("/api/op/sequences", api.NewSequences(ws))

	fmt.Fprintf(stdout, "web: %s\n", ws.URL())

	// 9. Graceful shutdown on interrupt.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	if err := coreSrv.RunContext(ctx); err != nil {
		printError(stderr, err)
		return exitError
	}
	return exitOK
}
