// SPDX-License-Identifier: MIT

// Package api implements the /api/op/* mutation endpoints. Every endpoint is
// an httpd.Endpoint, accepts POST with Content-Type: application/json and
// returns a result.Result envelope rendered by the Site JSON renderer.
package api

import (
	"context"
	"strconv"
	"strings"

	httpd "git.ziima.cn/eglic/nss-core/httpd"
	"git.ziima.cn/eglic/nss-core/result"
	"git.ziima.cn/eglic/nss-nemo/cmd/nemo/web"
	"git.ziima.cn/eglic/nss-nemo/engine"
)

// Base is embedded by every API endpoint; it carries the shared Server.
type Base struct {
	httpd.Base
	S *web.Server
}

// Server returns the shared server (used by endpoint files via h.S).
func (b *Base) Server() *web.Server { return b.S }

// ok returns a success envelope.
func ok(data map[string]any) *result.Result { return web.JSONResult(data) }

// fail returns an error envelope.
func fail(code result.Code, text string) *result.Result { return web.JSONError(code, text) }

// denyWriteTarget applies the directory / schema / tablespace read-only gates
// to a table write. It must be called before execDDL for table mutations.
func (b *Base) denyWriteTarget(qualified string) *result.Result {
	allowed, reason := b.S.WritableTable(qualified)
	if !allowed {
		return fail(result.DENY, reason)
	}
	return nil
}

// execDDL runs a DDL/DML statement through the engine and returns an envelope.
func (b *Base) execDDL(sqlText string) *result.Result {
	if b.S.IsReadOnly() {
		return fail(result.DENY, "只读模式不允许写操作")
	}
	_, err := b.S.DB().Exec(engine.WithSource(context.Background(), "web-api"), sqlText, nil)
	if err != nil {
		return fail(result.ERROR, err.Error())
	}
	return ok(map[string]any{"sql": sqlText})
}

// ident validates a bare SQL identifier.
func ident(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i, r := range s {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

// qualified validates schema.name or name identifiers.
func qualified(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return false
	}
	for _, p := range parts {
		if !ident(p) {
			return false
		}
	}
	return true
}

// sqlString escapes a value for single-quoted SQL literal.
func sqlString(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// intString formats an int for SQL.
func intString(n int) string { return strconv.Itoa(n) }
