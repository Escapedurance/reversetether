//go:build windows

package ui

import (
	"syscall"
	"unsafe"
)

var (
	user32            = syscall.NewLazyDLL("user32.dll")
	procFindWindowW   = user32.NewProc("FindWindowW")
	procShowWindow    = user32.NewProc("ShowWindow")
	procSetForeground = user32.NewProc("SetForegroundWindow")
)

// swRestore 对应 Win32 的 SW_RESTORE：还原被最小化的窗口并激活。
const swRestore = 9

// ActivateWindow 把标题匹配的已有窗口恢复到前台。
//
// 实现单实例时用：第二次启动发现端口被自己的老实例占着，
// 与其报错退出，不如把那个窗口叫到用户眼前。
func ActivateWindow(title string) bool {
	t, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return false
	}
	hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(t)))
	if hwnd == 0 {
		return false
	}
	procShowWindow.Call(hwnd, swRestore)
	procSetForeground.Call(hwnd)
	return true
}
