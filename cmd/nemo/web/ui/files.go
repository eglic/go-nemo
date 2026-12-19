// SPDX-License-Identifier: MIT

package ui

import (
	"net/http"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// FilesPageHandler implements GET /ui/files?path= (database directory listing).
// The DocRoot is the database directory itself; this page is the only UI that
// consumes it. Static download of database files is blocked by DocRootGuard.
type FilesPageHandler struct{ Base }

func NewFilesPage(s *web.Server) *FilesPageHandler {
	return &FilesPageHandler{Base: Base{S: s}}
}

func (h *FilesPageHandler) GET(c *httpd.Ctx) *result.Result {
	rel, err := web.CleanFolderPath(c.Query.Get("path"))
	if err != nil {
		return errorPage(c, http.StatusBadRequest, err.Error())
	}
	entries, current, parent, err := h.S.FolderEntries(rel)
	if err != nil {
		return errorPage(c, http.StatusNotFound, "目录不存在")
	}
	data := h.S.PageData("文件", "files")
	data.Folder = entries
	data.FolderPath = current
	data.ParentPath = parent
	return renderPage(c, "ui/files", data)
}
