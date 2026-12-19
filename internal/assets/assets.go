// Package assets 内嵌前端构建产物。
//
// 前端由 web/ 目录下的 Vite 工程构建，产物输出到 web/dist，
// 再由构建脚本同步到 assets/dist 供 go:embed 打包进二进制。
package assets

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embedded embed.FS

// FS 返回前端静态资源文件系统。
//
// 构建产物不存在时返回 nil，调用方应据此降级为"只提供 API"模式。
func FS() fs.FS {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		return nil
	}
	// 检查是否有 index.html，缺失说明前端未构建。
	f, err := sub.Open("index.html")
	if err != nil {
		return nil
	}
	_ = f.Close()
	return sub
}
