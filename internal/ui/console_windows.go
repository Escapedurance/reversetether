//go:build windows

package ui

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// kernel32 的 GetConsoleMode，用于判断标准输出是否连着真正的控制台。
var (
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode        = kernel32.NewProc("GetConsoleMode")
	procAllocConsole          = kernel32.NewProc("AllocConsole")
	procGetConsoleWindow      = kernel32.NewProc("GetConsoleWindow")
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
)

// swHide 对应 Win32 的 SW_HIDE。
const swHide = 0

// EnsureHiddenConsole 给当前进程分配一个隐藏的控制台。
//
// GUI 子系统进程默认没有控制台。Windows 上 adb 这类控制台程序在没有控制台
// 的父进程里运行时会拿到一个「隐藏的控制台」（CREATE_NO_WINDOW）或完全没有
// 控制台，两种方式下 adb server 都可能让 USB 通道变得不稳定——实测设备会在
// 十几秒后从 adb 列表里消失，而手动在终端里执行同样的命令则完全正常。
//
// 这里主动分配一个真实控制台再把窗口隐藏，让子进程继承的控制台和手动执行时
// 一致，同时不影响用户看到任何窗口。
func EnsureHiddenConsole() {
	// 已经有控制台就什么都不做（比如从终端启动时）。
	if r, _, _ := procGetConsoleWindow.Call(); r != 0 {
		return
	}
	if r, _, _ := procAllocConsole.Call(); r == 0 {
		return
	}
	if hwnd, _, _ := procGetConsoleWindow.Call(); hwnd != 0 {
		procShowWindow.Call(hwnd, swHide)
	}
}

// HideVisibleConsole 把「本进程独占的」控制台窗口藏起来。
//
// 正常发布的 rvt.exe 是 GUI 子系统（链接参数 -H=windowsgui），双击不会分配控制台。
// 但只要有人用 `go build` 手工编译而漏掉那个参数，Windows 就会给这个控制台子系统的
// 进程配一个可见黑窗口 —— 用户看到的就是「启动时又冒出一个 cmd」。
// 子系统标记在运行期改不了，但窗口可以补藏。
//
// 只藏「生来就属于自己」的控制台：从 cmd / PowerShell 里启动时，进程会继承
// 调用方的控制台窗口，HideWindow 会把用户自己的终端一起藏掉。
// 靠 GetConsoleProcessList 分辨：只有本进程在用，说明是双击 exe 时新开的。
// 返回 true 表示确实藏了一个属于本进程的控制台窗口。
func HideVisibleConsole() bool {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		return false
	}
	if r, _, _ := procIsWindowVisible.Call(hwnd); r == 0 {
		return false
	}
	if !ownsConsole() {
		return false
	}
	procShowWindow.Call(hwnd, swHide)
	return true
}

// ownsConsole 判断当前控制台是不是只有本进程（即不是从终端继承来的）。
func ownsConsole() bool {
	var pids [8]uint32
	n, _, _ := procGetConsoleProcessList.Call(
		uintptr(unsafe.Pointer(&pids[0])),
		uintptr(len(pids)),
	)
	// 返回 0 表示拿不到；返回超过数组长度说明还有别的进程在用。
	return n == 1 && pids[0] == uint32(os.Getpid())
}

// IsConsoleAttached 判断标准输出是否连着控制台。
//
// GUI 子系统（-H=windowsgui）的进程没有控制台，
// 此时 os.Stdout 不可写，需要把输出重定向到文件。
func IsConsoleAttached() bool {
	var mode uint32
	// GetConsoleMode 失败说明句柄不是控制台。
	r, _, _ := procGetConsoleMode.Call(
		uintptr(syscall.Stdout),
		uintptr(unsafe.Pointer(&mode)),
	)
	return r != 0
}

// RedirectOutput 把 stdout/stderr 重定向到可执行文件同目录下的日志文件。
//
// GUI 子系统下标准输出无处可去，错误信息只能靠消息框，
// 但排查问题时需要完整日志，因此落一份到磁盘。
func RedirectOutput() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path := filepath.Join(filepath.Dir(exe), "rvt.log")

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	os.Stdout = f
	os.Stderr = f
	return nil
}
