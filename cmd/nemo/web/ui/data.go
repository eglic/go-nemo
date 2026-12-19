// SPDX-License-Identifier: MIT

package ui

import (
	"context"
	"net/http"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// DataPageHandler implements GET /ui/data/{schema}/{table} (table data browser).
type DataPageHandler struct{ Base }

func NewDataPage(s *web.Server) *DataPageHandler {
	return &DataPageHandler{Base: Base{S: s}}
}

func (h *DataPageHandler) GET(c *httpd.Ctx) *result.Result {
	schemaName := c.Params.Get("schema")
	tableName := c.Params.Get("table")
	sv, table := h.S.FindTable(schemaName, tableName)
	if table == nil {
		return notFound(c)
	}
	const pageSize = 100
	offset := queryInt(c, "offset", 0)
	rows, total, err := h.S.TablePageRows(context.Background(), table, offset, pageSize)
	if err != nil {
		return errorPage(c, http.StatusInternalServerError, err.Error())
	}
	if offset > total {
		offset = total
	}
	end := offset + pageSize
	if end > total {
		end = total
	}
	tv := web.NewTableView(*table)
	tv.Rows = rows
	tv.Total = total
	tv.Offset = offset
	tv.HasPrev = offset > 0
	tv.Prev = offset - pageSize
	if tv.Prev < 0 {
		tv.Prev = 0
	}
	if end < total {
		tv.HasNext = true
		tv.Next = end
	}
	data := h.S.PageData(tableName+" 数据", "tables")
	data.Schema = sv
	data.Table = tv
	return renderPage(c, "ui/data", data)
}
