// SPDX-License-Identifier: MIT

package api

import (
	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// ColumnRenameHandler implements POST /api/op/column/rename.
// Body: {"table":"...", "column":"...", "new_name":"..."}
type ColumnRenameHandler struct{ Base }

func NewColumnRename(s *web.Server) *ColumnRenameHandler {
	return &ColumnRenameHandler{Base: Base{S: s}}
}

func (h *ColumnRenameHandler) POST(c *httpd.Ctx) *result.Result {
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
	newName, ok := web.JSONString(m, "new_name")
	if !ok || !ident(newName) {
		return fail(result.PARAM, "new_name 必须是合法标识符")
	}
	sqlText := "ALTER TABLE " + web.QuoteSQLName(table) + " RENAME COLUMN " + web.QuoteSQLName(colName) + " TO " + web.QuoteSQLName(newName) + ";"
	return h.execDDL(sqlText)
}
