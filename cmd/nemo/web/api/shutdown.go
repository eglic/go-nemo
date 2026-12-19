// SPDX-License-Identifier: MIT

package api

import (
	"time"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// ShutdownHandler implements POST /api/shutdown.
type ShutdownHandler struct{ Base }

func NewShutdown(s *web.Server) *ShutdownHandler {
	return &ShutdownHandler{Base: Base{S: s}}
}

func (h *ShutdownHandler) POST(_ *httpd.Ctx) *result.Result {
	res := ok(map[string]any{"ok": true})
	go func() {
		time.Sleep(50 * time.Millisecond)
		h.S.RequestShutdown()
	}()
	return res
}
