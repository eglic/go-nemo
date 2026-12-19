// SPDX-License-Identifier: MIT

package ui

import (
	"net/http"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// IndexHandler implements GET / (the unchanged home page).
type IndexHandler struct{ Base }

func NewIndex(s *web.Server) *IndexHandler {
	return &IndexHandler{Base: Base{S: s}}
}

func (h *IndexHandler) GET(c *httpd.Ctx) *result.Result {
	if c.Unwrap().URL.Path != "/" {
		return notFound(c)
	}
	schemas, count, err := h.S.Schemas()
	if err != nil {
		return errorPage(c, http.StatusInternalServerError, err.Error())
	}
	data := h.S.PageData("首页", "home")
	data.Schemas = schemas
	data.TableCount = count
	return renderPage(c, "index", data)
}
