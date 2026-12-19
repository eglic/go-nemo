// SPDX-License-Identifier: MIT

package ui

import (
	"net/http"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// QueryPageHandler implements GET /ui/query (SQL query page).
// Execution is performed by POST /api/query through the JSON API.
type QueryPageHandler struct{ Base }

func NewQueryPage(s *web.Server) *QueryPageHandler {
	return &QueryPageHandler{Base: Base{S: s}}
}

func (h *QueryPageHandler) GET(c *httpd.Ctx) *result.Result {
	schemas, _, err := h.S.Schemas()
	if err != nil {
		return errorPage(c, http.StatusInternalServerError, err.Error())
	}
	data := h.S.PageData("查询", "query")
	data.Schemas = schemas
	data.QuerySchema = "main"
	if len(schemas) > 0 {
		data.QuerySchema = schemas[0].Name
	}
	data.QuerySQL = c.Query.Get("sql")
	data.History = h.S.History().List()
	return renderPage(c, "ui/query", data)
}
