// SPDX-License-Identifier: MIT

package api

import (
	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
)

// SequencesHandler implements POST /api/op/sequences (read-only metadata).
// Body: {} (empty JSON object); returns {"sequences": [...]}.
type SequencesHandler struct{ Base }

func NewSequences(s *web.Server) *SequencesHandler {
	return &SequencesHandler{Base: Base{S: s}}
}

func (h *SequencesHandler) POST(c *httpd.Ctx) *result.Result {
	if _, bad := web.DecodeJSONBody(c); bad != nil {
		return bad
	}
	seqs, err := h.S.Sequences()
	if err != nil {
		return fail(result.ERROR, err.Error())
	}
	return ok(map[string]any{"sequences": seqs})
}
