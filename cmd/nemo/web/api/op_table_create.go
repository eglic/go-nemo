// SPDX-License-Identifier: MIT

package api

import (
	"strings"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// TableCreateHandler implements POST /api/op/table/create.
// Body:
//
//	{
//	  "name": "orders", "schema": "main", "engine": "nemo", "space": "...",
//	  "columns": [
//	    {"name":"id","type":"INTEGER","length":0,"primary_key":true,
//	     "nullable":false,"unique":false,"auto_increment":false,
//	     "default":"...","comment":"..."}
//	  ],
//	  "comment": "..."
//	}
//
// The engine does the authoritative type validation; this handler only builds
// the DDL from validated identifiers and passes it through.
type TableCreateHandler struct{ Base }

func NewTableCreate(s *web.Server) *TableCreateHandler {
	return &TableCreateHandler{Base: Base{S: s}}
}

func (h *TableCreateHandler) POST(c *httpd.Ctx) *result.Result {
	m, bad := web.DecodeJSONBody(c)
	if bad != nil {
		return bad
	}
	name, ok := web.JSONString(m, "name")
	if !ok || !ident(name) {
		return fail(result.PARAM, "name 必须是合法标识符")
	}
	schemaName := "main"
	fullName := name
	if schema, ok := web.JSONString(m, "schema"); ok {
		if !ident(schema) {
			return fail(result.PARAM, "schema 必须是合法标识符")
		}
		schemaName = schema
		if schema != "main" {
			fullName = schema + "." + name
		}
	}
	engineName, _ := web.JSONString(m, "engine")
	if engineName == "" {
		engineName = "nemo"
	}
	if engineName != "nemo" && engineName != "json" && engineName != "fifo" {
		return fail(result.PARAM, "engine 必须是 nemo/json/fifo（log/kv 表请用专用语法）")
	}
	spaceName, _ := web.JSONString(m, "space")
	if allowed, reason := h.S.WritableSchemaSpace(schemaName, engineName, spaceName); !allowed {
		return fail(result.DENY, reason)
	}
	colsRaw, ok := m["columns"].([]any)
	if !ok || len(colsRaw) == 0 {
		return fail(result.PARAM, "columns 至少需要一个列定义")
	}
	colDefs := make([]string, 0, len(colsRaw))
	for _, item := range colsRaw {
		col, ok := item.(map[string]any)
		if !ok {
			return fail(result.PARAM, "columns 项必须是对象")
		}
		colName, ok := web.JSONString(col, "name")
		if !ok || !ident(colName) {
			return fail(result.PARAM, "列名必须是合法标识符")
		}
		colType, ok := web.JSONString(col, "type")
		if !ok {
			return fail(result.PARAM, "列 "+colName+" 缺少 type")
		}
		typ := strings.ToUpper(colType)
		if n := web.JSONInt(col, "length", 0); n > 0 {
			typ = typ + "(" + intString(n) + ")"
		}
		def := web.QuoteSQLName(colName) + " " + typ
		if boolField(col, "primary_key") {
			def += " PRIMARY KEY"
		} else if boolField(col, "unique") {
			def += " UNIQUE"
		}
		if !boolField(col, "nullable") && !boolField(col, "primary_key") {
			def += " NOT NULL"
		}
		if boolField(col, "auto_increment") {
			def += " AUTOINCREMENT"
		}
		if v, ok := web.JSONString(col, "default"); ok {
			def += " DEFAULT " + sqlString(v)
		}
		if v, ok := web.JSONString(col, "comment"); ok {
			def += " COMMENT " + sqlString(v)
		}
		colDefs = append(colDefs, def)
	}
	prefix := "CREATE TABLE "
	if engineName == "json" {
		prefix = "CREATE JSON TABLE "
	} else if engineName == "fifo" {
		prefix = "CREATE FIFO TABLE "
	} else if engineName == "nemo" {
		prefix = "CREATE NEMO TABLE "
	}
	sqlText := prefix + fullName + " (\n  " + strings.Join(colDefs, ",\n  ") + "\n)"
	if comment, ok := web.JSONString(m, "comment"); ok {
		sqlText += " COMMENT=" + sqlString(comment)
	}
	if space, ok := web.JSONString(m, "space"); ok {
		if !ident(space) {
			return fail(result.PARAM, "space 必须是合法标识符")
		}
		sqlText += " IN " + upper(engineName) + " SPACE " + space
	}
	return h.execDDL(sqlText + ";")
}

func boolField(m map[string]any, key string) bool {
	v, ok := m[key].(bool)
	return ok && v
}
