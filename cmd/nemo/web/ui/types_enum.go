// SPDX-License-Identifier: MIT

package ui

import (
	"net/http"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// EnumPageHandler implements GET /ui/types/enum (enum list with create button).
type EnumPageHandler struct{ Base }

func NewEnumPage(s *web.Server) *EnumPageHandler {
	return &EnumPageHandler{Base: Base{S: s}}
}

func (h *EnumPageHandler) GET(c *httpd.Ctx) *result.Result {
	enums, err := h.S.Enums()
	if err != nil {
		return errorPage(c, http.StatusInternalServerError, err.Error())
	}
	data := h.S.PageData("枚举类型", "types")
	data.Enums = enums
	return renderPage(c, "ui/types_enum", data)
}
