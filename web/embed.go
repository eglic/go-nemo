// SPDX-License-Identifier: MIT

// Package web contains the static control-panel templates and assets. They
// are embedded into the nss-nemo binary by default; --dev expands this tree
// to a directory for local editing.
package web

import "embed"

//go:embed *.html ui/*.html ui/help/*.html assets
var FS embed.FS
