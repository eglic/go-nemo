// SPDX-License-Identifier: MIT

package api

import (
	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// ColumnDropHandler implements POST /api/op/column/drop.
// Body: {"table":"...", "column":"..."}
type ColumnDropHandler struct{ Base }

func NewColumnDrop(s *web.Server) *ColumnDropHandler {
	return &ColumnDropHandler{Base: Base{S: s}}
}

func (h *ColumnDropHandler) POST(c *httpd.Ctx) *result.Result {
	m, bad := web.DecodeJSONBody(c)
	if bad != nil {
		return bad
	}
	table, ok := web.JSONString(m, "table")
	if !ok || !qualified(table) {
		return fail(result.PARAM, "table 必须是合法表名")
	}
	if denied := h.denyWriteTarget(table); denied != nil {
		return denied
	}
	colName, ok := web.JSONString(m, "column")
	if !ok || !ident(colName) {
		return fail(result.PARAM, "column 必须是合法标识符")
	}
	sqlText := "ALTER TABLE " + web.QuoteSQLName(table) + " DROP COLUMN " + web.QuoteSQLName(colName) + ";"
	return h.execDDL(sqlText)
}
