// SPDX-License-Identifier: MIT

package api

import (
	"strings"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// EnumCreateHandler implements POST /api/op/enum/create.
// Body: {"name":"...", "values":["a","b"], "case_mode":"UPPER|LOWER", "comment":"..."}
type EnumCreateHandler struct{ Base }

func NewEnumCreate(s *web.Server) *EnumCreateHandler {
	return &EnumCreateHandler{Base: Base{S: s}}
}

func (h *EnumCreateHandler) POST(c *httpd.Ctx) *result.Result {
	m, bad := web.DecodeJSONBody(c)
	if bad != nil {
		return bad
	}
	name, ok := web.JSONString(m, "name")
	if !ok || !ident(name) {
		return fail(result.PARAM, "name 必须是合法标识符")
	}
	values := web.JSONStringSlice(m, "values")
	if len(values) == 0 {
		return fail(result.PARAM, "values 至少需要一个取值")
	}
	quoted := make([]string, 0, len(values))
	for _, v := range values {
		quoted = append(quoted, sqlString(v))
	}
	sqlText := "CREATE TYPE " + name + " AS ENUM (" + strings.Join(quoted, ", ")
	if mode, ok := web.JSONString(m, "case_mode"); ok {
		switch upper(mode) {
		case "UPPER", "LOWER":
			sqlText += ") " + upper(mode)
		default:
			return fail(result.PARAM, "case_mode 必须是 UPPER 或 LOWER")
		}
	} else {
		sqlText += ")"
	}
	if comment, ok := web.JSONString(m, "comment"); ok {
		sqlText += " COMMENT " + sqlString(comment)
	}
	return h.execDDL(sqlText + ";")
}
