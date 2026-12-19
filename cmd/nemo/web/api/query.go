// SPDX-License-Identifier: MIT

package api

import (
	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// QueryHandler implements POST /api/query.
// Body: {"sql":"...", "schema":"main"}. Returns columns/rows/affected.
type QueryHandler struct{ Base }

func NewQuery(s *web.Server) *QueryHandler {
	return &QueryHandler{Base: Base{S: s}}
}

func (h *QueryHandler) POST(c *httpd.Ctx) *result.Result {
	m, bad := web.DecodeJSONBody(c)
	if bad != nil {
		return bad
	}
	sqlText, hasSQL := web.JSONString(m, "sql")
	if !hasSQL {
		return fail(result.PARAM, "sql 必填")
	}
	schema, hasSchema := web.JSONString(m, "schema")
	if !hasSchema {
		schema = "main"
	}
	res, err := h.S.Execute(sqlText, schema)
	if err != nil {
		return fail(result.ERROR, err.Error())
	}
	return ok(map[string]any{
		"columns":  res.Columns,
		"rows":     res.Rows,
		"affected": res.Affected,
	})
}
