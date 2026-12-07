// SPDX-License-Identifier: MIT

package engine

// Token types shared by the SQL lexer in sqlx.go. The original parser that
// lived in this file was replaced by the xparser in sqlx.go and has been
// removed; only the token representation remains here.

type tokenKind uint8

const (
	tokIdent tokenKind = iota
	tokNumber
	tokString
	tokSymbol
	tokEOF
)

type token struct {
	kind tokenKind
	text string
}
