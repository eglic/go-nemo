// SPDX-License-Identifier: MIT

package ui

import (
	"net/http"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// SchemasPageHandler implements GET /ui/schemas (schema list with create button).
type SchemasPageHandler struct{ Base }

func NewSchemasPage(s *web.Server) *SchemasPageHandler {
	return &SchemasPageHandler{Base: Base{S: s}}
}

func (h *SchemasPageHandler) GET(c *httpd.Ctx) *result.Result {
	schemas, count, err := h.S.Schemas()
	if err != nil {
		return errorPage(c, http.StatusInternalServerError, err.Error())
	}
	spaces, _, err := h.S.Spaces()
	if err != nil {
		return errorPage(c, http.StatusInternalServerError, err.Error())
	}
	data := h.S.PageData("模式", "schemas")
	data.Schemas = schemas
	data.TableCount = count
	// 创建模式时默认空间用下拉选择；只列可写的本地空间。
	writable := make([]web.SpaceView, 0, len(spaces))
	for _, sp := range spaces {
		if sp.External {
			continue
		}
		writable = append(writable, sp)
	}
	data.Spaces = writable
	return renderPage(c, "ui/schemas", data)
}

// SchemaDetailHandler implements GET /ui/schemas/{name}: table list, create
// table button and a left drawer listing all sequences.
type SchemaDetailHandler struct{ Base }

func NewSchemaDetail(s *web.Server) *SchemaDetailHandler {
	return &SchemaDetailHandler{Base: Base{S: s}}
}

func (h *SchemaDetailHandler) GET(c *httpd.Ctx) *result.Result {
	name := c.Params.Get("name")
	schemas, _, err := h.S.Schemas()
	if err != nil {
		return errorPage(c, http.StatusInternalServerError, err.Error())
	}
	var found *web.SchemaView
	for i := range schemas {
		if schemas[i].Name == name {
			found = &schemas[i]
			break
		}
	}
	if found == nil {
		return notFound(c)
	}
	seqs, err := h.S.Sequences()
	if err != nil {
		return errorPage(c, http.StatusInternalServerError, err.Error())
	}
	data := h.S.PageData("模式 "+name, "schemas")
	data.Schemas = schemas
	data.Schema = found
	data.Sequences = seqs
	// 创建表按钮同样受目录 / schema 只读约束。
	spaceName := ""
	engineName := "nemo"
	if len(found.Spaces) > 0 {
		for _, sp := range found.Spaces {
			if sp.Default {
				spaceName = sp.Space
				engineName = sp.Engine
				break
			}
		}
	}
	data.SchemaWritable, _ = h.S.WritableSchemaSpace(name, engineName, spaceName)
	return renderPage(c, "ui/schema_detail", data)
}
