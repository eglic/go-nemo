// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
	"git.ziima.cn/eglic/nss-nemo/engine"
)

// TableDDLHandler implements POST /api/op/table/ddl (read-only metadata).
// Body: {"table":"schema.name|name"}; returns {"sql": "CREATE TABLE ...;"}.
type TableDDLHandler struct{ Base }

func NewTableDDL(s *web.Server) *TableDDLHandler {
	return &TableDDLHandler{Base: Base{S: s}}
}

func (h *TableDDLHandler) POST(c *httpd.Ctx) *result.Result {
	m, bad := web.DecodeJSONBody(c)
	if bad != nil {
		return bad
	}
	name, hasName := web.JSONString(m, "table")
	if !hasName || !qualified(name) {
		return fail(result.PARAM, "table 必须是合法表名")
	}
	sqlText, err := h.tableDDL(name)
	if err != nil {
		return fail(result.LOST, err.Error())
	}
	return ok(map[string]any{"table": name, "sql": sqlText})
}

func (h *TableDDLHandler) tableDDL(name string) (string, error) {
	cat, err := h.S.DB().Catalog(context.Background())
	if err != nil {
		return "", err
	}
	for i := range cat.Tables {
		t := cat.Tables[i]
		if !strings.EqualFold(t.Name, name) {
			continue
		}
		if t.External {
			return "-- external table: " + t.Name, nil
		}
		return nemoTableDDL(t), nil
	}
	for _, c := range cat.Views {
		if strings.EqualFold(name, c) {
			return "CREATE VIEW " + name + " AS " + strings.TrimSuffix(strings.TrimSpace(cat.Views[name]), ";") + ";", nil
		}
	}
	return "", fmt.Errorf("表不存在: %s", name)
}

func nemoTableDDL(t engine.TableInfo) string {
	cols := make([]string, 0, len(t.Columns))
	for _, c := range t.Columns {
		typ := c.Type
		if strings.EqualFold(typ, "ENUM") && c.EnumName != "" {
			typ = c.EnumName
		}
		if strings.EqualFold(typ, "ARRAY") {
			elem := c.ElemType
			if strings.EqualFold(elem, "ENUM") && c.EnumName != "" {
				elem = c.EnumName
			}
			typ = fmt.Sprintf("ARRAY(%s,%d)", elem, c.Length)
		} else if c.Length > 0 && (strings.EqualFold(typ, "VARCHAR") || strings.EqualFold(typ, "CHAR")) {
			typ = fmt.Sprintf("%s(%d)", typ, c.Length)
		}
		parts := []string{web.QuoteSQLName(c.Name), typ}
		if c.PrimaryKey {
			parts = append(parts, "PRIMARY KEY")
		} else if c.Unique {
			parts = append(parts, "UNIQUE")
		}
		if !c.Nullable && !c.PrimaryKey {
			parts = append(parts, "NOT NULL")
		}
		if c.AutoIncrement {
			parts = append(parts, "AUTOINCREMENT")
		}
		if c.HasDefault {
			parts = append(parts, "DEFAULT", ddlLiteral(c.Type, c.Default))
		}
		if c.CaseMode != "" {
			parts = append(parts, strings.ToUpper(c.CaseMode))
		}
		if c.Comment != "" {
			parts = append(parts, "COMMENT", sqlString(c.Comment))
		}
		cols = append(cols, strings.Join(parts, " "))
	}
	if len(t.PrimaryKey) > 0 {
		cols = append(cols, "PRIMARY KEY ("+strings.Join(t.PrimaryKey, ", ")+")")
	}
	for _, g := range t.UniqueGroups {
		cols = append(cols, "UNIQUE ("+strings.Join(g, ", ")+")")
	}
	comment := ""
	if t.Comment != "" {
		comment = " COMMENT=" + sqlString(t.Comment)
	}
	space := ""
	if !t.External && t.Space != "" && t.Space != "main" {
		space = " IN NEMO SPACE " + t.Space
	}
	return fmt.Sprintf("CREATE TABLE %s (\n  %s\n)%s%s;", t.Name, strings.Join(cols, ",\n  "), comment, space)
}

func ddlLiteral(typ, value string) string {
	if strings.EqualFold(value, "NULL") {
		return "NULL"
	}
	switch strings.ToUpper(typ) {
	case "BOOLEAN", "SMALLINT", "INTEGER", "BIGINT", "REAL", "DOUBLE", "NUMERIC",
		"DATE", "TIME", "TIMESTAMP", "TIMESTAMPTZ":
		if _, err := strconv.ParseFloat(value, 64); err == nil {
			return value
		}
	}
	return sqlString(value)
}
