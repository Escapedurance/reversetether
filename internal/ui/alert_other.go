//go:build !windows

package ui

import (
	"fmt"
	"os"
)

// Alert 在非 Windows 平台上输出到标准错误。
func Alert(title, message string) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
}

// Alertf 是带格式化的 Alert。
func Alertf(title, format string, args ...any) {
	Alert(title, fmt.Sprintf(format, args...))
}

// Fatal 输出错误提示并退出进程。
func Fatal(title, message string) {
	Alert(title, message)
	os.Exit(1)
}

// Fatalf 是带格式化的 Fatal。
func Fatalf(title, format string, args ...any) {
	Fatal(title, fmt.Sprintf(format, args...))
}
