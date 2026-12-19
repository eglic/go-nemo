// SPDX-License-Identifier: MIT

package web

import "embed"

// templateFS 只服务于 cmd/nemo；仓库根 web/assets 仅为发布镜像，
// 其它项目 import nss-nemo 的库包时不会打包模板与静态资源。
//
//go:embed *.html ui/*.html ui/help/*.html assets
var templateFS embed.FS
