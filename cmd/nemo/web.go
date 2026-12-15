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
	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/httpd/render"
	"git.ziima.cn/eglic/nss-core/httpd/server"
	coresite "git.ziima.cn/eglic/nss-core/httpd/site"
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

	// 1. 嵌入资源解析器：应用只需要一个文件系统时，按名字返回它（这里名字 "web"）。
	embedFS := func(name string) iofs.FS {
		if name == "web" {
			return ws.WebFS()
		}
		return nil
	}

	// 2. 站点根围栏只读视图；装入 embed 解析器，供 MountReadonly 解析 embed+web:// 引用。
	wfs := fence.NewEmpty()
	wfs.SetEmbedFSResolver(embedFS)

	// 3. 把数据库目录只读挂到 /db（Host 层文件服务与页面路由共用同一块根围栏）。
	if err := wfs.MountReadonly("/db", dir); err != nil {
		printError(stderr, err)
		return exitError
	}

	// 4. 把嵌入/开发目录里的 assets 挂到 /assets。
	if err := wfs.MountReadonly("/assets", "embed+web://assets"); err != nil {
		printError(stderr, err)
		return exitError
	}

	// 5. 建核心 Server（监听地址与前缀），并取它的默认 Site。
	coreSrv = server.NewServer(
		server.WithListen(net.JoinHostPort(*bind, strconv.Itoa(*port))),
		server.WithPrefix(ws.Prefix()),
	)
	st := coreSrv.DefaultSite()

	// 6. 站点装配：根围栏、目录默认索引文件（站点不解析 embed 引用）。
	st.SetDocRoot(wfs)
	st.AddIndexFile("index.html")

	// 7. 懒取预设 html 渲染器，再配置它挂载的模板引擎：
	//    模板根、文件扩展名、缓存版本算法、共享片段模板都属于引擎。
	html, ok := st.GetRender("html").(*render.HTMLRender)
	if !ok {
		printError(stderr, fmt.Errorf("html 渲染器不可用"))
		return exitError
	}
	tpl := html.GetDefaultEngine()
	// 模板引擎复用围栏上的 embed 解析器，再解析模板根引用。
	tpl.SetEmbedFSResolver(wfs.GetEmbedFSResolver())
	if err := tpl.SetTemplateRoot("embed+web:/"); err != nil {
		printError(stderr, err)
		return exitError
	}
	tpl.SetFileExtension("html")
	// 开发期模板改动后自动重新编译：路径 + Size + MTime 一起哈希。
	tpl.SetFileHashComputer(render.HashFilePathStat)
	// 只写名称，扩展名由 SetFileExtension("html") 补齐。
	tpl.SetShared("head", "menu", "foot")

	// 8. 显式注册页面/API Handler：静态路径走 Tag（AddNativeHandler），
	//    /db 的动态路径走 Site 的 Mount 模式。装配集中在这里，便于 nss-ci 扫描与增删注册项。
	if err := st.AddNativeHandler("/", httpd.HandlerFunc(ws.HandleIndex)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.AddNativeHandler("/query", httpd.HandlerFunc(ws.HandleQuery)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.AddNativeHandler("/events", httpd.HandlerFunc(ws.HandleEvents)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.AddNativeHandler("/folder", httpd.HandlerFunc(ws.HandleFolder)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.AddNativeHandler("/help", httpd.HandlerFunc(ws.HandleHelp)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.AddNativeHandler("/spaces", httpd.HandlerFunc(ws.HandleSpaces)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.AddNativeHandler("/db", httpd.HandlerFunc(ws.HandleDB)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.AddNativeHandler("/api/query", httpd.HandlerFunc(ws.HandleAPIQuery)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.AddNativeHandler("/api/history/pin", httpd.HandlerFunc(ws.HandleHistoryPin)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.AddNativeHandler("/api/history/delete", httpd.HandlerFunc(ws.HandleHistoryDelete)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.AddNativeHandler("/api/ping", httpd.HandlerFunc(ws.HandlePing)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.AddNativeHandler("/api/shutdown", httpd.HandlerFunc(ws.HandleShutdown)); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.MountModule(coresite.Mount{Name: "db-schema", Type: "handler", Path: "/db/{sn}", Handler: httpd.HandlerFunc(ws.HandleDB)}); err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := st.MountModule(coresite.Mount{Name: "db-table", Type: "handler", Path: "/db/{sn}/{sn}", Handler: httpd.HandlerFunc(ws.HandleDB)}); err != nil {
		printError(stderr, err)
		return exitError
	}
	fmt.Fprintf(stdout, "web: %s\n", ws.URL())

	// 9. 启动服务；收到中断信号后由 Server 优雅退出。
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	if err := coreSrv.RunContext(ctx); err != nil {
		printError(stderr, err)
		return exitError
	}
	return exitOK
}
