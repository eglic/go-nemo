// SPDX-License-Identifier: MIT

package ui

import (
	"net/http"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// SpacePageHandler implements GET /ui/space (tablespace management).
type SpacePageHandler struct{ Base }

func NewSpacePage(s *web.Server) *SpacePageHandler {
	return &SpacePageHandler{Base: Base{S: s}}
}

func (h *SpacePageHandler) GET(c *httpd.Ctx) *result.Result {
	spaces, archives, err := h.S.Spaces()
	if err != nil {
		return errorPage(c, http.StatusInternalServerError, err.Error())
	}
	data := h.S.PageData("表空间", "space")
	data.Spaces = spaces
	data.Archives = archives
	return renderPage(c, "ui/space", data)
}
