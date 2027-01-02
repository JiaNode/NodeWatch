// Package version 保存程序版本。
package version

// Version 在构建时由 -ldflags 写入，来自 git 标签；直接 go build 时为 dev。
var Version = "dev"
