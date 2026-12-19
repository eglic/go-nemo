// SPDX-License-Identifier: MIT

package web

import (
	"strings"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
)

// APIScopedFilter runs an inner filter only for /api/* requests. ReqID and
// Token are API contract headers; UI pages do not need them.
type APIScopedFilter struct {
	Inner httpd.Filter
}

func (f APIScopedFilter) Name() string { return "api_scoped_" + f.Inner.Name() }

func (f APIScopedFilter) Serve(c *httpd.Ctx, next httpd.Next) *result.Result {
	if c == nil || !strings.HasPrefix(c.Path, "/api") {
		return next(c)
	}
	return f.Inner.Serve(c, next)
}

// DocRootGuard keeps the DocRoot (the database directory) usable only as a
// file-listing source: static download of database files is denied, while the
// page/API prefixes and /assets assets are served normally.
type DocRootGuard struct{}

func (DocRootGuard) Name() string { return "docroot_guard" }

func (DocRootGuard) Serve(c *httpd.Ctx, next httpd.Next) *result.Result {
	p := c.Path
	if p == "/" || strings.HasPrefix(p, "/api") || strings.HasPrefix(p, "/ui") || strings.HasPrefix(p, "/assets") {
		return next(c)
	}
	return &result.Result{Code: result.LOST, Text: "页面不存在"}
}
