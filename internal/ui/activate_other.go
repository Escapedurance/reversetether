//go:build !windows

package ui

// ActivateWindow 在非 Windows 平台上不支持窗口激活，直接返回 false，
// 调用方会退回到「提示已在运行」的行为。
func ActivateWindow(string) bool { return false }
