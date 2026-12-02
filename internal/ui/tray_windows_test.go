//go:build windows && amd64

package ui

import (
	"testing"
	"unsafe"
)

// 这两个结构体是直接按 Win32 的布局造出来的，cbSize 填错的话
// Shell_NotifyIcon / RegisterClassEx 会静默失败（图标不出现、窗口建不出来），
// 排查起来非常费劲。用断言把 x64 下的尺寸钉死。
func TestTrayStructLayout(t *testing.T) {
	if got := unsafe.Sizeof(notifyIconData{}); got != 976 {
		t.Fatalf("NOTIFYICONDATAW 在 x64 上应为 976 字节，实际 %d", got)
	}
	if got := unsafe.Sizeof(wndClassEx{}); got != 80 {
		t.Fatalf("WNDCLASSEXW 在 x64 上应为 80 字节，实际 %d", got)
	}
}
