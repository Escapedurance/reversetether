//go:build !windows

package ui

// IsConsoleAttached 在非 Windows 平台上恒为 true（终端就是标准输出）。
func IsConsoleAttached() bool { return true }

// RedirectOutput 在非 Windows 平台上无需重定向。
func RedirectOutput() error { return nil }

// EnsureHiddenConsole 在非 Windows 平台上没有意义。
func EnsureHiddenConsole() {}

// HideVisibleConsole 在非 Windows 平台上没有意义。
func HideVisibleConsole() bool { return false }
