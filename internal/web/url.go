// SPDX-License-Identifier: MIT

package web

import "net/url"

func urlQueryEscape(s string) string { return url.QueryEscape(s) }
