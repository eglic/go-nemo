// SPDX-License-Identifier: MIT

package api

import (
	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// SpaceCreateHandler implements POST /api/op/space/create.
// Body: {"engine":"nemo|json|fifo|log", "name":"...", "page":4096, "comment":"..."}
type SpaceCreateHandler struct{ Base }

func NewSpaceCreate(s *web.Server) *SpaceCreateHandler {
	return &SpaceCreateHandler{Base: Base{S: s}}
}

func (h *SpaceCreateHandler) POST(c *httpd.Ctx) *result.Result {
	m, bad := web.DecodeJSONBody(c)
	if bad != nil {
		return bad
	}
	name, ok := web.JSONString(m, "name")
	if !ok || !ident(name) {
		return fail(result.PARAM, "name 必须是合法标识符")
	}
	engineName, ok := web.JSONString(m, "engine")
	if !ok {
		return fail(result.PARAM, "engine 必填")
	}
	switch engineName {
	case "nemo", "json", "fifo", "log":
	default:
		return fail(result.PARAM, "engine 必须是 nemo/json/fifo/log")
	}
	sqlText := "CREATE " + upper(engineName) + " SPACE " + name
	if page := web.JSONInt(m, "page", 0); page > 0 {
		sqlText += " PAGE " + intString(page)
	}
	if comment, ok := web.JSONString(m, "comment"); ok {
		sqlText += " COMMENT " + sqlString(comment)
	}
	return h.execDDL(sqlText + ";")
}

func upper(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'a' && b[i] <= 'z' {
			b[i] -= 32
		}
	}
	return string(b)
}
