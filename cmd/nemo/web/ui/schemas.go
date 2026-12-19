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
	data := h.S.PageData("模式", "schemas")
	data.Schemas = schemas
	data.TableCount = count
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
	return renderPage(c, "ui/schema_detail", data)
}
