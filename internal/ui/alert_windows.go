//go:build windows

package ui

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// Alert 在 Windows 上弹出系统消息框。
//
// 应用以 GUI 子系统编译（不弹控制台窗口），因此启动失败这类错误
// 必须有图形化的出口，否则用户只会看到"双击没反应"。
func Alert(title, message string) {
	text, err := windows.UTF16PtrFromString(message)
	if err != nil {
		return
	}
	caption, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	_, _ = windows.MessageBox(0, text, caption, windows.MB_OK|windows.MB_ICONERROR)
}

// Alertf 是带格式化的 Alert。
func Alertf(title, format string, args ...any) {
	Alert(title, fmt.Sprintf(format, args...))
}

// Fatal 弹出错误提示并退出进程。
func Fatal(title, message string) {
	Alert(title, message)
	os.Exit(1)
}

// Fatalf 是带格式化的 Fatal。
func Fatalf(title, format string, args ...any) {
	Fatal(title, fmt.Sprintf(format, args...))
}
