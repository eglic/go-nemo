// SPDX-License-Identifier: MIT

package ui

import (
	"net/http"
	"strings"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// TablesPageHandler implements GET /ui/tables?schema=&engine= (all tables).
type TablesPageHandler struct{ Base }

func NewTablesPage(s *web.Server) *TablesPageHandler {
	return &TablesPageHandler{Base: Base{S: s}}
}

func (h *TablesPageHandler) GET(c *httpd.Ctx) *result.Result {
	schemas, _, err := h.S.Schemas()
	if err != nil {
		return errorPage(c, http.StatusInternalServerError, err.Error())
	}
	schemaFilter := c.Query.Get("schema")
	engineFilter := strings.ToLower(c.Query.Get("engine"))
	all := make([]web.TableSummary, 0)
	for i := range schemas {
		sv := &schemas[i]
		if schemaFilter != "" && sv.Name != schemaFilter {
			continue
		}
		for j := range sv.Tables {
			t := sv.Tables[j]
			if engineFilter != "" && strings.ToLower(t.Engine) != engineFilter {
				continue
			}
			all = append(all, t)
		}
	}
	data := h.S.PageData("数据表", "tables")
	data.Tables = all
	data.Schemas = schemas
	data.SchemaFilter = schemaFilter
	data.EngineFilter = engineFilter
	return renderPage(c, "ui/tables", data)
}

// TableDetailHandler implements GET /ui/tables/{name}: structure only, with
// column add/drop/rename controls and a right drawer showing the CREATE script.
type TableDetailHandler struct{ Base }

func NewTableDetail(s *web.Server) *TableDetailHandler {
	return &TableDetailHandler{Base: Base{S: s}}
}

func (h *TableDetailHandler) GET(c *httpd.Ctx) *result.Result {
	name := c.Params.Get("name")
	schemaName := c.Query.Get("schema")
	sv, table := h.S.FindTable(schemaName, name)
	if table == nil {
		return notFound(c)
	}
	data := h.S.PageData("表 "+table.FullName, "tables")
	data.Schema = sv
	data.Table = web.NewTableView(*table)
	data.TableScript = "-- 点击\"查看建表脚本\"加载"
	return renderPage(c, "ui/table_detail", data)
}
