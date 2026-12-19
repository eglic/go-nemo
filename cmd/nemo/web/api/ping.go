// SPDX-License-Identifier: MIT

package api

import (
	"time"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// PingHandler implements GET /api/ping.
type PingHandler struct{ Base }

func NewPing(s *web.Server) *PingHandler {
	return &PingHandler{Base: Base{S: s}}
}

func (h *PingHandler) GET(_ *httpd.Ctx) *result.Result {
	return ok(map[string]any{"ok": true, "time": time.Now().Format(time.RFC3339)})
}
