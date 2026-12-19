// SPDX-License-Identifier: MIT

package api

import (
	"strings"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// ColumnAddHandler implements POST /api/op/column/add.
// Body: {"table":"...", "column":"...", "type":"INTEGER", "length":0,
//
//	"nullable":true, "default":"...", "comment":"..."}
type ColumnAddHandler struct{ Base }

func NewColumnAdd(s *web.Server) *ColumnAddHandler {
	return &ColumnAddHandler{Base: Base{S: s}}
}

func (h *ColumnAddHandler) POST(c *httpd.Ctx) *result.Result {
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
	colType, ok := web.JSONString(m, "type")
	if !ok {
		return fail(result.PARAM, "type 必填")
	}
	typ := strings.ToUpper(colType)
	if n := web.JSONInt(m, "length", 0); n > 0 {
		typ = typ + "(" + intString(n) + ")"
	}
	def := "ALTER TABLE " + web.QuoteSQLName(table) + " ADD COLUMN " + web.QuoteSQLName(colName) + " " + typ
	if !boolField(m, "nullable") {
		def += " NOT NULL"
	}
	if v, ok := web.JSONString(m, "default"); ok {
		def += " DEFAULT " + sqlString(v)
	}
	if v, ok := web.JSONString(m, "comment"); ok {
		def += " COMMENT " + sqlString(v)
	}
	return h.execDDL(def + ";")
}
