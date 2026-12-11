// Package ui 负责打开桌面窗口。
//
// Windows 下用 WebView2 嵌入独立窗口，观感接近原生应用；
// 其他平台回退到系统默认浏览器。
package ui

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

// Options 是窗口参数。
type Options struct {
	// URL 是要打开的界面地址。
	URL string
	// Title 是窗口标题。
	Title string
	// Width / Height 是初始尺寸。
	Width  int
	Height int
	// StartHidden 表示窗口建好后立刻收进托盘，不显示在桌面上。
	//
	// 界面是 WebView2，建窗口就必然拉起一整套 Chromium 子进程；
	// 但「建了」和「让用户看见」是两件事 —— 启动时用户只是想让它在后台待命，
	// 弹一个窗口出来只会碍事。托盘图标照样在，点它就能把窗口叫回来。
	StartHidden bool
	// Debug 允许在 WebView2 窗口中打开开发者工具（F12），仅开发态使用。
	Debug bool
}

// Open 打开界面窗口。
//
// Windows 返回 nil 表示窗口已打开（窗口关闭时进程随之退出）；
// 其他平台返回 nil 表示已交给浏览器接管。
func Open(opt Options) error {
	if opt.URL == "" {
		return fmt.Errorf("界面地址不能为空")
	}
	if opt.Title == "" {
		opt.Title = "反向网络共享"
	}
	if opt.Width <= 0 {
		opt.Width = 1080
	}
	if opt.Height <= 0 {
		opt.Height = 760
	}

	if runtime.GOOS == "windows" {
		return openWebView2(opt)
	}
	return OpenInBrowser(opt.URL)
}

// OpenInBrowser 在系统默认浏览器中打开地址。
//
// 窗口打开失败时作为回退手段使用。
func OpenInBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	default:
		cmd = exec.Command("explorer", url)
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开浏览器失败: %w", err)
	}
	// 浏览器进程与主进程无关，这里不等待它退出。
	go func() { _ = cmd.Wait() }()
	return nil
}
