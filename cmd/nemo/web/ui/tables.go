// SPDX-License-Identifier: MIT

package ui

import (
	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// TableDetailHandler implements GET /ui/tables/{schema}/{table}: structure
// only, with column add/drop/rename controls and a right drawer showing the
// CREATE script. The schema is a path segment, not a query parameter.
type TableDetailHandler struct{ Base }

func NewTableDetail(s *web.Server) *TableDetailHandler {
	return &TableDetailHandler{Base: Base{S: s}}
}

func (h *TableDetailHandler) GET(c *httpd.Ctx) *result.Result {
	schemaName := c.Params.Get("schema")
	name := c.Params.Get("table")
	sv, table := h.S.FindTable(schemaName, name)
	if table == nil {
		return notFound(c)
	}
	data := h.S.PageData("表 "+table.FullName, "schemas")
	data.Schema = sv
	data.Table = web.NewTableView(*table)
	// 三级只读：目录、schema、表空间。前端据此隐藏写操作按钮。
	data.TableWritable, _ = h.S.WritableTarget(schemaName, name)
	return renderPage(c, "ui/table_detail", data)
}
