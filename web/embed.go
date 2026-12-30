// Package web 内嵌构建后的前端。编译服务端前需先运行 npm run build。
package web

import "embed"

//go:embed all:dist
var Dist embed.FS
