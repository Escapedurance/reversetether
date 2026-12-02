//go:build !windows

package ui

import "fmt"

// openWebView2 是 Windows 专用的内嵌窗口实现，在其他平台上不存在。
//
// ui.go 里的 Open 会按 runtime.GOOS 分支调用：Windows 走 WebView2，
// 其他平台走 OpenInBrowser。运行时永远不会走到这里，但 Go 的编译器
// 要求被引用的标识符在所有构建目标上都有定义，所以这里必须给出一个
// 签名一致的存根，否则在 Linux / macOS 上 `go build ./...` 会直接失败
// （undefined: openWebView2）。
//
// 保留这个文件而不是把调用改成运行时函数指针，是为了不改动 Windows
// 路径的既有结构。
func openWebView2(opt Options) error {
	return fmt.Errorf("当前平台不支持内嵌窗口（仅 Windows 可用 WebView2），请改用浏览器打开 %s", opt.URL)
}
