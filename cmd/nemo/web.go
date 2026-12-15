// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

	// 1. 资源引用解析器：把名字 "web" 绑定到当前模板/素材文件系统（embed 或 --dev 目录）。
	refs := httpd.RefSources{"web": ws.WebFS()}

	// 2. 站点根围栏只读视图；装入引用解析器，供 MountReadonly 解析 embed+web:// 引用。
	wfs := fence.NewEmpty()
	wfs.SetSourceResolver(refs)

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

	// 6. 站点装配：根围栏、引用解析器、目录默认索引文件。
	st.SetDocRoot(wfs)
	st.SetRefResolver(refs)
	st.AddIndexFile("index.html")

	// 7. 懒取预设 html 渲染器，再配置它挂载的模板引擎：
	//    模板根、文件扩展名、缓存版本算法、共享片段模板都属于引擎。
	html, ok := st.GetRender("html").(*render.HTMLRender)
	if !ok {
		printError(stderr, fmt.Errorf("html 渲染器不可用"))
		return exitError
	}
	tpl := html.GetDefaultEngine()
	if err := tpl.SetTemplateRoot("embed+web:/"); err != nil {
		printError(stderr, err)
		return exitError
	}
	tpl.SetFileExtension("html")
	tpl.SetFileHashComputer(func(fsys iofs.FS, name string) (string, error) {
		raw, err := iofs.ReadFile(fsys, name)
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(raw)
		return hex.EncodeToString(sum[:8]), nil
	})
	tpl.SetShared("head.html", "menu.html", "foot.html")

	// 8. 注册页面/API 处理器：静态路径走 Tag，/db 动态路径走 Mount。
	if err := ws.Mount(st); err != nil {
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
