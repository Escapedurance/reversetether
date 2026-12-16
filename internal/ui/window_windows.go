//go:build windows

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
)

var (
	modDwmapi            = syscall.NewLazyDLL("dwmapi.dll")
	procDwmSetWindowAttr = modDwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	dwmwaUseImmersiveDarkMode = 20
	dwmwaWindowCornerPref     = 33
	dwmwaBorderColor          = 34
	dwmwaCaptionColor         = 35
	dwmwaTextColor            = 36
)

// applyWarmTitleBar 将 Windows 11 原生标题栏与边框着色为柔和浅暖米白 (#F6F3EC)，
// 与 WebView2 内的浅暖磨砂界面融为一体；旧版 Windows 不支持的属性会静默忽略。
func applyWarmTitleBar(hwnd uintptr) {
	if hwnd == 0 || procDwmSetWindowAttr.Find() != nil {
		return
	}
	setAttr := func(attr uint32, val uint32) {
		_, _, _ = procDwmSetWindowAttr.Call(
			hwnd,
			uintptr(attr),
			uintptr(unsafe.Pointer(&val)),
			unsafe.Sizeof(val),
		)
	}
	// COLORREF 格式为 0x00BBGGRR
	setAttr(dwmwaUseImmersiveDarkMode, 0)  // 浅色按钮/图标
	setAttr(dwmwaWindowCornerPref, 2)      // DWMWCP_ROUND
	setAttr(dwmwaCaptionColor, 0x00ECF3F6) // #F6F3EC 浅暖米白
	setAttr(dwmwaTextColor, 0x0017191C)    // #1C1917 深暖炭
	setAttr(dwmwaBorderColor, 0x00D3DFE5)  // #E5DFD3 柔和暖灰边框
}

// dataPath 返回 WebView2 的用户数据目录。
//
// 不能在用 go-webview2 的默认值：它取 %APPDATA%\<exe 文件名>，也就是
// ...\Roaming\rvt.exe —— 带扩展名的目录名不规范，而且一旦某个 WebView2
// 子进程被强杀后锁住这个目录，后续启动会卡在环境初始化，窗口永远不出现。
// 这里放到 %LOCALAPPDATA%\rvt\webview2，路径干净、专属于本程序。
func dataPath() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		// 极少见：本地账户环境变量缺失时退回临时目录，保证还能启动。
		base = os.TempDir()
	}
	p := filepath.Join(base, "rvt", "webview2")
	if err := os.MkdirAll(p, 0o755); err != nil {
		return "", err
	}
	return p, nil
}

// openWebView2 用 WebView2 打开独立窗口。
//
// go-webview2 内嵌了一份 WebView2Loader.dll，无需用户额外安装 SDK；
// Windows 10/11 自带 WebView2 Runtime，正常情况下开箱即用。
func openWebView2(opt Options) error {
	// 窗口、托盘图标、消息循环必须在同一个 OS 线程上：Go 的 goroutine
	// 默认会在线程间迁移，一旦 CreateWindow 的线程和 Run 里 GetMessage
	// 的线程不是同一个，窗口就收不到消息（白屏、托盘点了没反应）。
	runtime.LockOSThread()

	dp, err := dataPath()
	if err != nil {
		return fmt.Errorf("无法创建 WebView2 数据目录: %w", err)
	}

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     opt.Debug,
		AutoFocus: true,
		DataPath:  dp,
		WindowOptions: webview2.WindowOptions{
			Title:  opt.Title,
			Width:  uint(opt.Width),
			Height: uint(opt.Height),
			Center: true,
		},
	})
	if w == nil {
		return fmt.Errorf("创建 WebView2 窗口失败（请确认系统已安装 WebView2 Runtime）")
	}
	defer w.Destroy()

	w.SetSize(960, 640, webview2.HintMin)
	w.SetSize(opt.Width, opt.Height, webview2.HintNone)
	applyWarmTitleBar(uintptr(w.Window()))

	// 托盘图标：有了它，关闭按钮才敢改成「隐藏到托盘」。
	// 挂不上就什么都不改，关门即退出，不会出现「程序还在跑却找不到入口」。
	trayErr := startTray(uintptr(w.Window()), opt.StartHidden)
	trayReady := trayErr == nil
	if !trayReady {
		fmt.Fprintf(os.Stderr, "托盘图标不可用，关闭窗口将直接退出: %v\n", trayErr)
	}

	w.Navigate(opt.URL)

	// 启动即隐藏：窗口刚建出来是可见的，Chromium 初始化过程中还可能再
	// ShowWindow 一次，所以不能只调一次 SW_HIDE —— 这里盯两秒，
	// 第一次看到它可见就收进托盘，之后不再干预用户的操作。
	if opt.StartHidden && trayReady {
		go settleHidden(w.Window())
	}

	w.Run()
	// 走到这里说明窗口被真正关掉（托盘菜单「退出」），不是隐藏。
	// 留一行日志，方便排查「程序为什么没了」。
	fmt.Fprintln(os.Stderr, "窗口已关闭，程序退出")
	return nil
}

// settleHidden 在窗口刚建好的几秒内把主窗口收进托盘。
//
// 只在第一次「看到它可见」时动手，然后立刻返回：用户之后从托盘点开窗口，
// 这个循环早已退出，不会再把它藏回去。
func settleHidden(raw unsafe.Pointer) {
	hwnd := uintptr(raw)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(120 * time.Millisecond)
		if r, _, _ := procIsWindowVisible.Call(hwnd); r == 0 {
			continue
		}
		requestHideToTray()
		return
	}
	// 三秒都没见到窗口可见：可能是 WebView2 初始化格外慢，
	// 记一行日志说明「这次没能自动收起」，免得用户以为程序没反应。
	fmt.Fprintln(os.Stderr, "启动时未能自动收进托盘，窗口保持可见")
}
