// SPDX-License-Identifier: MIT

// Package ui implements the / and /ui/* page endpoints. Every endpoint is an
// httpd.Endpoint embedded on httpd.Base and returns a result.Result whose view
// is rendered by the Site HTML renderer.
package ui

import (
	"net/http"
	"strconv"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// Base is embedded by every UI endpoint.
type Base struct {
	httpd.Base
	S *web.Server
}

func renderPage(c *httpd.Ctx, name string, data any) *result.Result {
	c.View = name
	return result.NewWithData(web.PageDataMap(data))
}

func errorPage(_ *httpd.Ctx, code int, msg string) *result.Result {
	res := result.Errorf(result.ERROR, "%s", msg)
	res.SetMetaOf(result.ResultMeta{Http: result.ResultMetaOfHttp{Status: code}})
	return res
}

func notFound(c *httpd.Ctx) *result.Result {
	return errorPage(c, http.StatusNotFound, "页面不存在")
}

// queryInt reads a non-negative query parameter with a default.
func queryInt(c *httpd.Ctx, key string, def int) int {
	v := c.Query.Get(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return def
	}
	return n
}
