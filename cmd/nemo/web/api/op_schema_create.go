// SPDX-License-Identifier: MIT

package api

import (
	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// SchemaCreateHandler implements POST /api/op/schema/create.
// Body: {"name":"...", "engine":"nemo", "space":"..."}
type SchemaCreateHandler struct{ Base }

func NewSchemaCreate(s *web.Server) *SchemaCreateHandler {
	return &SchemaCreateHandler{Base: Base{S: s}}
}

func (h *SchemaCreateHandler) POST(c *httpd.Ctx) *result.Result {
	m, bad := web.DecodeJSONBody(c)
	if bad != nil {
		return bad
	}
	name, ok := web.JSONString(m, "name")
	if !ok || !ident(name) {
		return fail(result.PARAM, "name 必须是合法标识符")
	}
	sqlText := "CREATE SCHEMA " + name
	engineName, hasEngine := web.JSONString(m, "engine")
	space, hasSpace := web.JSONString(m, "space")
	if hasSpace {
		if !ident(space) {
			return fail(result.PARAM, "space 必须是合法标识符")
		}
		if hasEngine {
			if !validEngine(engineName) {
				return fail(result.PARAM, "engine 必须是 nemo/json/fifo/log")
			}
			sqlText += " INTO " + upper(engineName) + " SPACE " + space
		} else {
			sqlText += " INTO " + space
		}
	}
	return h.execDDL(sqlText + ";")
}

func validEngine(s string) bool {
	switch s {
	case "nemo", "json", "fifo", "log":
		return true
	}
	return false
}
